// Package journald implements the systemd journald producer, parsing journalctl JSON output
// into canonical UTC JSONL events.
package journald

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/logio"
)

var (
	// ErrMalformedJSON indicates a journald line is not a valid JSON object.
	ErrMalformedJSON = errors.New("malformed journald JSON")
	// ErrMissingTimestamp indicates __REALTIME_TIMESTAMP is absent or empty.
	ErrMissingTimestamp = errors.New("missing __REALTIME_TIMESTAMP")
	// ErrInvalidTimestamp indicates __REALTIME_TIMESTAMP is not a non-negative integer microsecond value.
	ErrInvalidTimestamp = errors.New("invalid __REALTIME_TIMESTAMP")
	// ErrInvalidPriority indicates PRIORITY is present but not a recognized syslog severity.
	ErrInvalidPriority = errors.New("invalid PRIORITY")
	// ErrInvalidMessage indicates MESSAGE is neither a string, byte array (0..255), nor null.
	ErrInvalidMessage = errors.New("invalid MESSAGE")
)

type rawRecord struct {
	RealtimeTimestamp string         `json:"__REALTIME_TIMESTAMP"`
	Cursor            string         `json:"__CURSOR"`
	Hostname          string         `json:"_HOSTNAME"`
	Unit              string         `json:"UNIT"`
	UserUnit          string         `json:"USER_UNIT"`
	SystemdUnit       string         `json:"_SYSTEMD_UNIT"`
	SyslogIdentifier  string         `json:"SYSLOG_IDENTIFIER"`
	Comm              string         `json:"_COMM"`
	Priority          string         `json:"PRIORITY"`
	Message           journalMessage `json:"MESSAGE"`
}

// ParseLine parses a single `journalctl -o json` line into a canonical UTC Event.
func ParseLine(line []byte) (event.Event, error) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return event.Event{}, ErrMalformedJSON
	}

	var raw rawRecord
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		if errors.Is(err, ErrInvalidMessage) {
			return event.Event{}, err
		}
		return event.Event{}, fmt.Errorf("%w: %w", ErrMalformedJSON, err)
	}

	ts, err := parseTimestamp(raw.RealtimeTimestamp)
	if err != nil {
		return event.Event{}, err
	}

	prio, err := parsePriority(raw.Priority)
	if err != nil {
		return event.Event{}, err
	}

	return event.Event{
		Time:     ts,
		Source:   event.SourceJournald,
		Host:     raw.Hostname,
		Unit:     cmp.Or(raw.Unit, raw.UserUnit, raw.SystemdUnit, raw.SyslogIdentifier, raw.Comm),
		Priority: prio,
		Msg:      string(raw.Message),
		Cursor:   raw.Cursor,
	}, nil
}

// ParseStream reads newline-delimited `journalctl -o json` records from r, emitting normalized
// events to emit. Malformed records are reported to onErr (when non-nil) without aborting the stream.
func ParseStream(ctx context.Context, r io.Reader, emit func(event.Event) error, onErr logio.ParseErrorFunc) error {
	return logio.ScanLines(ctx, r, func(lineNum int, line []byte) error {
		if len(bytes.TrimSpace(line)) == 0 {
			return nil
		}

		ev, err := ParseLine(line)
		if err != nil {
			if onErr != nil {
				onErr(lineNum, logio.SanitizeUTF8(line), err)
			}
			return nil
		}
		return emit(ev)
	})
}

func parseTimestamp(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, ErrMissingTimestamp
	}
	us, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || raw[0] < '0' || raw[0] > '9' {
		return time.Time{}, fmt.Errorf("%w: %q", ErrInvalidTimestamp, raw)
	}
	return time.UnixMicro(us).UTC(), nil
}

func parsePriority(raw string) (event.PriorityLevel, error) {
	if raw == "" {
		return event.PrioridadeAusente, nil
	}
	prio, err := event.ParsePriorityLevel(raw)
	if err != nil {
		return event.PrioridadeAusente, fmt.Errorf("%w %q: %w", ErrInvalidPriority, raw, err)
	}
	return prio, nil
}

type journalMessage string

func (m *journalMessage) UnmarshalJSON(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*m = ""
		return nil
	}

	switch trimmed[0] {
	case '"':
		return json.Unmarshal(trimmed, (*string)(m))
	case '[':
		s, err := decodeByteArray(trimmed)
		if err != nil {
			return err
		}
		*m = journalMessage(s)
		return nil
	default:
		return ErrInvalidMessage
	}
}

func decodeByteArray(raw []byte) (string, error) {
	if bytes.Contains(raw, []byte("null")) {
		return "", fmt.Errorf("%w: null element in byte array", ErrInvalidMessage)
	}
	var nums []int
	if err := json.Unmarshal(raw, &nums); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	buf := make([]byte, len(nums))
	for i, n := range nums {
		if n < 0 || n > 255 {
			return "", fmt.Errorf("%w: byte out of range %d", ErrInvalidMessage, n)
		}
		buf[i] = byte(n)
	}
	return logio.SanitizeUTF8(buf), nil
}
