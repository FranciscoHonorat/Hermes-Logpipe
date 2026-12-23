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

type actionIndex int

const (
	actionInstall actionIndex = iota
	actionUpgrade
	actionDowngrade
	actionReinstall
	actionRemove
	actionPurge
	actionCount
)

var actionLabels = [actionCount]string{
	actionInstall:   "install",
	actionUpgrade:   "upgrade",
	actionDowngrade: "downgrade",
	actionReinstall: "reinstall",
	actionRemove:    "remove",
	actionPurge:     "purge",
}

type parsedBlock struct {
	startTime   time.Time
	hasStart    bool
	cmd         string
	requestedBy string
	actions     [actionCount]string
	errMsg      string
}

func (b *parsedBlock) formatMessage() string {
	var parts []string
	if b.cmd != "" {
		parts = append(parts, "cmd="+b.cmd)
	}
	if b.requestedBy != "" {
		parts = append(parts, "requested_by="+b.requestedBy)
	}
	for i, val := range b.actions {
		if val != "" {
			parts = append(parts, actionLabels[i]+"="+val)
		}
	}
	if b.errMsg != "" {
		parts = append(parts, "error="+b.errMsg)
	}
	if len(parts) == 0 {
		return fallbackMsg
	}
	return strings.Join(parts, "; ")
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
	if !b.hasStart {
		return event.Event{}, ErrMissingStartDate
	}

	prio := event.Info
	if b.errMsg != "" {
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
		b.hasStart = true
	case "End-Date":
		if val != "" {
			if _, err := parseAptTime(val, loc); err != nil {
				return err
			}
		}
	case "Commandline":
		b.cmd = val
	case "Requested-By":
		b.requestedBy = val
	case "Install":
		b.actions[actionInstall] = val
	case "Upgrade":
		b.actions[actionUpgrade] = val
	case "Downgrade":
		b.actions[actionDowngrade] = val
	case "Reinstall":
		b.actions[actionReinstall] = val
	case "Remove":
		b.actions[actionRemove] = val
	case "Purge":
		b.actions[actionPurge] = val
	case "Error":
		b.errMsg = val
	}
	return nil
}

func parseAptTime(raw string, loc *time.Location) (time.Time, error) {
	normalized := strings.Join(strings.Fields(raw), " ")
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
