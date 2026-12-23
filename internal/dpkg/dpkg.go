// Package dpkg implements the Debian/Ubuntu dpkg.log producer, parsing lines with explicit
// local-to-UTC timestamp conversion and rotated/gzip file support.
package dpkg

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
	// DefaultPath is the standard Debian/Ubuntu dpkg log path.
	DefaultPath = "/var/log/dpkg.log"
	timeLayout  = "2006-01-02 15:04:05"
	defaultUnit = "dpkg"
)

var (
	// ErrMalformedLine indicates a dpkg.log line lacks the expected timestamp + message layout.
	ErrMalformedLine = errors.New("malformed dpkg line")
	// ErrInvalidTimestamp indicates the leading dpkg.log timestamp cannot be parsed.
	ErrInvalidTimestamp = errors.New("invalid dpkg timestamp")
	// ErrNilEmit indicates a nil emit callback was supplied.
	ErrNilEmit = errors.New("emit callback is required")
)

// ParseLine parses a single dpkg.log line, converting its local timestamp in loc to UTC.
func ParseLine(line []byte, host string, loc *time.Location) (event.Event, error) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) <= len(timeLayout) || trimmed[len(timeLayout)] != ' ' {
		return event.Event{}, ErrMalformedLine
	}

	ts, err := logio.ParseLocalTime(timeLayout, string(trimmed[:len(timeLayout)]), loc)
	if err != nil {
		return event.Event{}, fmt.Errorf("%w: %w", ErrInvalidTimestamp, err)
	}

	return event.Event{
		Time:     ts,
		Source:   event.SourceDpkg,
		Host:     host,
		Unit:     defaultUnit,
		Priority: event.Info,
		Msg:      strings.TrimSpace(logio.SanitizeUTF8(trimmed[len(timeLayout)+1:])),
	}, nil
}

// ParseStream parses dpkg.log lines from r, emitting canonical UTC events to emit.
// Blank lines are ignored and malformed lines are reported to onErr (when non-nil) without aborting.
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

	return logio.ScanLines(ctx, r, func(lineNum int, line []byte) error {
		if len(bytes.TrimSpace(line)) == 0 {
			return nil
		}

		ev, err := ParseLine(line, host, loc)
		if err != nil {
			if onErr != nil {
				onErr(lineNum, logio.SanitizeUTF8(line), err)
			}
			return nil
		}
		return emit(ev)
	})
}

// Options configures the dpkg.log Producer.
type Options struct {
	Path       string
	Host       string
	Location   *time.Location
	OnParseErr logio.ParseErrorFunc
}

// Producer reads dpkg.log and its rotated (.1, .gz) siblings in chronological order.
type Producer struct {
	opts Options
}

// NewProducer constructs a dpkg Producer with the given options.
func NewProducer(opts Options) *Producer {
	return &Producer{opts: opts}
}

// Produce streams canonical UTC events from all resolved rotated dpkg.log files.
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
