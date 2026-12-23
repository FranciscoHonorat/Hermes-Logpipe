// Package apt implements the Debian/Ubuntu apt/history.log producer, parsing multi-line
// transaction blocks (Start-Date..End-Date) into individual canonical UTC JSONL events.
package apt

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/logio"
)

const (
	// DefaultPath is the standard Debian/Ubuntu apt history log path.
	DefaultPath = "/var/log/apt/history.log"
	timeLayout  = "2006-01-02 15:04:05"
	fallbackMsg = "apt transaction"
)

var (
	startDatePrefix = []byte("Start-Date:")
	endDatePrefix   = []byte("End-Date:")
)

var (
	// ErrMalformedBlock indicates an apt history block is empty or contains non key-value lines.
	ErrMalformedBlock = errors.New("malformed apt history block")
	// ErrMissingStartDate indicates an apt history block does not contain a Start-Date field.
	ErrMissingStartDate = errors.New("missing apt Start-Date")
	// ErrInvalidTimestamp indicates a Start-Date or End-Date timestamp cannot be parsed.
	ErrInvalidTimestamp = errors.New("invalid apt timestamp")
	// ErrNilEmit indicates a nil emit callback was supplied.
	ErrNilEmit = errors.New("emit callback is required")
)

type fieldIndex int

const (
	fieldCmd fieldIndex = iota
	fieldRequestedBy
	fieldInstall
	fieldUpgrade
	fieldDowngrade
	fieldReinstall
	fieldRemove
	fieldPurge
	fieldError
	fieldCount
)

var fieldSpecs = [fieldCount]struct {
	header string
	label  string
}{
	fieldCmd:         {header: "Commandline", label: "cmd"},
	fieldRequestedBy: {header: "Requested-By", label: "requested_by"},
	fieldInstall:     {header: "Install", label: "install"},
	fieldUpgrade:     {header: "Upgrade", label: "upgrade"},
	fieldDowngrade:   {header: "Downgrade", label: "downgrade"},
	fieldReinstall:   {header: "Reinstall", label: "reinstall"},
	fieldRemove:      {header: "Remove", label: "remove"},
	fieldPurge:       {header: "Purge", label: "purge"},
	fieldError:       {header: "Error", label: "error"},
}

type parsedBlock struct {
	startTime time.Time
	fields    [fieldCount]string
}

func (b *parsedBlock) formatMessage() string {
	var sb strings.Builder
	for i, val := range b.fields {
		if val == "" {
			continue
		}
		if sb.Len() > 0 {
			sb.WriteString("; ")
		}
		sb.WriteString(fieldSpecs[i].label)
		sb.WriteByte('=')
		sb.WriteString(val)
	}
	if sb.Len() == 0 {
		return fallbackMsg
	}
	return sb.String()
}

// ParseBlock parses a single multi-line apt/history.log transaction block into a canonical UTC Event.
func ParseBlock(lines [][]byte, host string, loc *time.Location) (event.Event, error) {
	var b parsedBlock
	nonEmpty := 0

	for _, rawLine := range lines {
		trimmed := bytes.TrimSpace(rawLine)
		if len(trimmed) == 0 {
			continue
		}
		nonEmpty++

		if err := applyBlockLine(&b, trimmed, loc); err != nil {
			return event.Event{}, err
		}
	}

	if nonEmpty == 0 {
		return event.Event{}, ErrMalformedBlock
	}
	if b.startTime.IsZero() {
		return event.Event{}, ErrMissingStartDate
	}

	prio := event.Info
	if b.fields[fieldError] != "" {
		prio = event.Err
	}

	return event.Event{
		Time:     b.startTime,
		Source:   event.SourceApt,
		Host:     host,
		Unit:     string(event.SourceApt),
		Priority: prio,
		Msg:      b.formatMessage(),
	}, nil
}

func applyBlockLine(b *parsedBlock, trimmed []byte, loc *time.Location) error {
	key, val, ok := strings.Cut(logio.SanitizeUTF8(trimmed), ":")
	if !ok {
		return ErrMalformedBlock
	}
	key = strings.TrimSpace(key)
	val = strings.TrimSpace(val)

	switch key {
	case "Start-Date":
		if val == "" {
			return ErrMissingStartDate
		}
		ts, err := parseAptTime(val, loc)
		if err != nil {
			return err
		}
		b.startTime = ts
	case "End-Date":
		if val != "" {
			if _, err := parseAptTime(val, loc); err != nil {
				return err
			}
		}
	default:
		for i, spec := range fieldSpecs {
			if spec.header == key {
				b.fields[i] = val
				break
			}
		}
	}
	return nil
}

func parseAptTime(raw string, loc *time.Location) (time.Time, error) {
	normalized := raw
	if date, rest, ok := strings.Cut(raw, " "); ok {
		normalized = date + " " + strings.TrimSpace(rest)
	}
	ts, err := logio.ParseLocalTime(timeLayout, normalized, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %w", ErrInvalidTimestamp, err)
	}
	return ts, nil
}

// ParseStream parses multi-line apt/history.log blocks from r, emitting one canonical UTC Event
// per transaction block. Malformed or orphan blocks are reported to onErr without aborting.
func ParseStream(
	ctx context.Context,
	r io.Reader,
	host string,
	loc *time.Location,
	emit func(event.Event) error,
	onErr logio.ParseErrorFunc,
) error {
	if emit == nil {
		return ErrNilEmit
	}

	var block [][]byte
	blockStartLine := 0

	flush := func() error {
		if len(block) == 0 {
			return nil
		}
		lines := block
		start := blockStartLine
		block = block[:0]
		blockStartLine = 0

		ev, err := ParseBlock(lines, host, loc)
		if err != nil {
			if onErr != nil {
				onErr(start, logio.SanitizeUTF8(bytes.Join(lines, []byte("\n"))), err)
			}
			return nil
		}
		return emit(ev)
	}

	err := logio.ScanLines(ctx, r, func(lineNum int, line []byte) error {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			return flush()
		}
		if bytes.HasPrefix(trimmed, startDatePrefix) && len(block) > 0 {
			if err := flush(); err != nil {
				return err
			}
		}
		if len(block) == 0 {
			blockStartLine = lineNum
		}
		block = append(block, trimmed)
		if bytes.HasPrefix(trimmed, endDatePrefix) {
			return flush()
		}
		return nil
	})
	if err != nil {
		return err
	}
	return flush()
}

// Options configures the apt/history.log Producer.
type Options struct {
	Path       string
	Host       string
	Location   *time.Location
	OnParseErr logio.ParseErrorFunc
}

// Producer reads apt/history.log and its rotated (.1, .gz) siblings in chronological order.
type Producer struct {
	opts Options
}

// NewProducer constructs an apt Producer with the given options.
func NewProducer(opts Options) *Producer {
	return &Producer{opts: opts}
}

// Produce streams canonical UTC events from all resolved rotated apt/history.log files.
func (p *Producer) Produce(ctx context.Context, emit func(event.Event) error) error {
	if emit == nil {
		return ErrNilEmit
	}

	path := cmp.Or(p.opts.Path, DefaultPath)
	host := logio.DefaultHost(p.opts.Host)

	return logio.ForEachRotated(ctx, path, func(_ string, r io.Reader) error {
		return ParseStream(ctx, r, host, p.opts.Location, emit, p.opts.OnParseErr)
	})
}
