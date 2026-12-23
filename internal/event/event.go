package event

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// Source identifies the Linux log producer that originated an event.
type Source string

// Supported canonical event sources.
const (
	SourceJournald Source = "journald"
	SourceDpkg     Source = "dpkg"
	SourceApt      Source = "apt"
)

// Valid reports whether s is a supported canonical source.
func (s Source) Valid() bool {
	switch s {
	case SourceJournald, SourceDpkg, SourceApt:
		return true
	default:
		return false
	}
}

// Event represents a single normalized log record in the canonical JSONL contract.
type Event struct {
	Time     time.Time
	Source   Source
	Host     string
	Unit     string
	Priority PriorityLevel
	Msg      string
	Cursor   string
}

type wireEvent struct {
	Time     string `json:"time"`
	Source   Source `json:"source"`
	Host     string `json:"host"`
	Unit     string `json:"unit"`
	Priority *int   `json:"priority,omitempty"`
	Level    string `json:"level,omitempty"`
	Msg      string `json:"msg"`
	Cursor   string `json:"cursor,omitempty"`
}

// Level returns the canonical lowercase level name derived from Priority, or empty when absent.
func (e Event) Level() string {
	if !e.Priority.IsSet() {
		return ""
	}
	return e.Priority.String()
}

// Validate checks that e satisfies the canonical contract invariants.
func (e Event) Validate() error {
	if e.Time.IsZero() {
		return ErrMissingTime
	}
	if !e.Source.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidSource, e.Source)
	}
	if !e.Priority.Valid() {
		return fmt.Errorf("%w: %d", ErrInvalidPriority, e.Priority)
	}
	return nil
}

func encodeLine(e Event) ([]byte, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}

	w := wireEvent{
		Time:   e.Time.UTC().Format(time.RFC3339Nano),
		Source: e.Source,
		Host:   e.Host,
		Unit:   e.Unit,
		Msg:    e.Msg,
		Cursor: e.Cursor,
	}
	if code, ok := e.Priority.SyslogCode(); ok {
		w.Priority = &code
		w.Level = e.Level()
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(w); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// MarshalJSON encodes e into the canonical JSONL wire schema with time always in RFC 3339 UTC.
func (e Event) MarshalJSON() ([]byte, error) {
	line, err := encodeLine(e)
	if err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(line, []byte("\n")), nil
}

// UnmarshalJSON decodes the canonical JSONL wire schema into e with Time normalized to UTC.
func (e *Event) UnmarshalJSON(data []byte) error {
	var w wireEvent
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}

	ts, err := parseWireTime(w.Time)
	if err != nil {
		return err
	}

	prio, err := resolveWirePriority(w.Priority, w.Level)
	if err != nil {
		return err
	}

	decoded := Event{
		Time:     ts,
		Source:   w.Source,
		Host:     w.Host,
		Unit:     w.Unit,
		Priority: prio,
		Msg:      w.Msg,
		Cursor:   w.Cursor,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}

	*e = decoded
	return nil
}

func parseWireTime(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, ErrMissingTime
	}
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w %q: %w", ErrInvalidTime, raw, err)
	}
	return ts.UTC(), nil
}

func resolveWirePriority(code *int, level string) (PriorityLevel, error) {
	var fromCode, fromLevel PriorityLevel
	var err error

	if code != nil {
		fromCode, err = FromSyslogCode(*code)
		if err != nil {
			return PrioridadeAusente, fmt.Errorf("%w: %d", ErrInvalidPriority, *code)
		}
	}
	if level != "" {
		fromLevel, err = ParsePriorityLevel(level)
		if err != nil {
			return PrioridadeAusente, fmt.Errorf("%w: %q", ErrInvalidPriority, level)
		}
	}

	if code != nil && level != "" && fromCode != fromLevel {
		return PrioridadeAusente, fmt.Errorf("%w: priority=%d level=%q", ErrInconsistentPriority, *code, level)
	}
	if code != nil {
		return fromCode, nil
	}
	return fromLevel, nil
}

// WriteJSONL encodes ev as a single compact JSONL line (without HTML escaping) into w.
func WriteJSONL(w io.Writer, ev Event) error {
	line, err := encodeLine(ev)
	if err != nil {
		return err
	}
	_, err = w.Write(line)
	return err
}
