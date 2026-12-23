// Package hermes executes hermes-pipe as a JSONL subprocess and parses its stdout
// records and stderr summary/stats/rejection streams.
package hermes

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FranciscoHonorat/logpipe/internal/logio"
)

const defaultMaxStderrSamples = 100

var metricPrefixes = [...]string{"sum_", "min_", "max_", "avg_", "ratio_"}

var (
	// ErrInvalidSummary indicates a stderr {"summary":...} line could not be decoded as a Summary object.
	ErrInvalidSummary = errors.New("invalid hermes-pipe summary")
	// ErrInvalidRecord indicates a stdout JSONL line is not a valid emitted record.
	ErrInvalidRecord = errors.New("invalid hermes-pipe stdout record")
)

// Summary holds the pipeline accounting and optional --stats telemetry emitted on hermes-pipe stderr.
type Summary struct {
	Read         int64   `json:"read"`
	Emitted      int64   `json:"emitted"`
	Dropped      int64   `json:"dropped"`
	Errored      int64   `json:"errored"`
	Generated    int64   `json:"generated"`
	Stopped      string  `json:"stopped,omitempty"`
	Error        string  `json:"error,omitempty"`
	ElapsedMS    float64 `json:"elapsed_ms,omitempty"`
	EventsPerSec float64 `json:"events_per_sec,omitempty"`
	Buffer       int     `json:"buffer,omitempty"`
	Workers      int     `json:"workers,omitempty"`
	GOMAXPROCS   int     `json:"gomaxprocs,omitempty"`
}

// Conserved reports whether the hermes-pipe conservation equation holds:
// read + generated == emitted + dropped + errored.
func (s Summary) Conserved() bool {
	return s.Read+s.Generated == s.Emitted+s.Dropped+s.Errored
}

// HasStats reports whether --stats runtime telemetry fields are populated.
func (s Summary) HasStats() bool {
	return s.ElapsedMS > 0 || s.EventsPerSec > 0 || s.Buffer > 0 || s.Workers > 0 || s.GOMAXPROCS > 0
}

// RejectedRecord captures a single rejected-event entry emitted on hermes-pipe stderr.
type RejectedRecord struct {
	Line  int64           `json:"line"`
	Stage string          `json:"stage"`
	Error string          `json:"error"`
	Raw   string          `json:"raw,omitempty"`
	Event json.RawMessage `json:"event,omitempty"`
}

// StderrOptions bounds the number of rejected records and diagnostic logs retained in memory.
type StderrOptions struct {
	MaxRejected int
	MaxLogs     int
}

func capOrDefault(n int) int {
	if n > 0 {
		return n
	}
	return defaultMaxStderrSamples
}

// StderrCollector classifies and retains bounded hermes-pipe stderr output:
// summary/stats, rejected event records, and operational slog/plain logs.
type StderrCollector struct {
	maxRejected   int
	maxLogs       int
	summary       Summary
	hasSummary    bool
	rejectedTotal int64
	rejected      []RejectedRecord
	logsTotal     int64
	logs          []string
}

// NewStderrCollector creates a StderrCollector with bounded retention limits.
func NewStderrCollector(opts StderrOptions) *StderrCollector {
	return &StderrCollector{
		maxRejected: capOrDefault(opts.MaxRejected),
		maxLogs:     capOrDefault(opts.MaxLogs),
	}
}

type stderrEnvelope struct {
	Summary json.RawMessage `json:"summary"`
	Msg     string          `json:"msg"`
	Line    int64           `json:"line"`
	Stage   string          `json:"stage"`
	Error   string          `json:"error"`
	Raw     string          `json:"raw"`
	Event   json.RawMessage `json:"event"`
}

// AddLine parses and classifies a single stderr line emitted by hermes-pipe.
func (c *StderrCollector) AddLine(line []byte) error {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil
	}

	if trimmed[0] == '{' {
		var env stderrEnvelope
		if err := json.Unmarshal(trimmed, &env); err == nil {
			if len(env.Summary) > 0 {
				return c.parseSummary(env.Summary)
			}
			// Rejected records never carry slog's "msg" field; checking Msg == "" prevents
			// operational slog logs with stage/error attributes from being misclassified.
			if env.Msg == "" && env.Stage != "" && env.Error != "" {
				c.recordRejected(env)
				return nil
			}
		}
	}

	c.recordLog(trimmed)
	return nil
}

func (c *StderrCollector) parseSummary(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("%w: expected JSON object", ErrInvalidSummary)
	}
	var sum Summary
	if err := json.Unmarshal(trimmed, &sum); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSummary, err)
	}
	c.summary = sum
	c.hasSummary = true
	return nil
}

func (c *StderrCollector) recordRejected(env stderrEnvelope) {
	c.rejectedTotal++
	if len(c.rejected) < c.maxRejected {
		c.rejected = append(c.rejected, RejectedRecord{
			Line:  env.Line,
			Stage: env.Stage,
			Error: env.Error,
			Raw:   env.Raw,
			Event: env.Event,
		})
	}
}

func (c *StderrCollector) recordLog(trimmed []byte) {
	c.logsTotal++
	if len(c.logs) < c.maxLogs {
		c.logs = append(c.logs, logio.SanitizeUTF8(trimmed))
	}
}

// HasSummary reports whether a {"summary":{...}} line was observed on stderr.
func (c *StderrCollector) HasSummary() bool { return c.hasSummary }

// Summary returns the parsed Summary object (zero value if HasSummary is false).
func (c *StderrCollector) Summary() Summary { return c.summary }

// RejectedTotal returns the total number of rejected event records observed on stderr.
func (c *StderrCollector) RejectedTotal() int64 { return c.rejectedTotal }

// Rejected returns a copy of the retained sample of rejected records.
func (c *StderrCollector) Rejected() []RejectedRecord { return slices.Clone(c.rejected) }

// LogsTotal returns the total number of operational/diagnostic stderr lines observed.
func (c *StderrCollector) LogsTotal() int64 { return c.logsTotal }

// Logs returns a copy of the retained sample of operational/diagnostic stderr lines.
func (c *StderrCollector) Logs() []string { return slices.Clone(c.logs) }

// Record represents a single JSON object emitted by hermes-pipe on stdout, supporting
// both aggregated group records (with dotted keys and metrics) and triaged/raw events.
type Record struct {
	Time           time.Time
	Source         string
	Host           string
	Unit           string
	Level          string
	Msg            string
	TriageDecision string
	TriageRule     string
	TriageReason   string
	RequiresAck    bool
	Count          int64
	HasCount       bool
	Evicted        bool
	Metrics        map[string]any
	Fields         map[string]any
}

// ParseStdoutLine parses a single JSONL object emitted on hermes-pipe stdout.
func ParseStdoutLine(line []byte) (Record, error) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Record{}, fmt.Errorf("%w: expected JSON object", ErrInvalidRecord)
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()

	var fields map[string]any
	if err := dec.Decode(&fields); err != nil {
		return Record{}, fmt.Errorf("%w: %w", ErrInvalidRecord, err)
	}
	if len(bytes.TrimSpace(trimmed[dec.InputOffset():])) > 0 {
		return Record{}, fmt.Errorf("%w: unexpected trailing data", ErrInvalidRecord)
	}

	rec := Record{
		Source:  stringField(fields, "source"),
		Host:    stringField(fields, "host"),
		Unit:    stringField(fields, "unit"),
		Level:   stringField(fields, "level"),
		Msg:     stringField(fields, "msg"),
		Evicted: boolField(fields, "evicted"),
		Fields:  fields,
	}

	if err := parseRecordTime(fields, &rec); err != nil {
		return Record{}, err
	}
	if err := parseRecordCount(fields, &rec); err != nil {
		return Record{}, err
	}

	extractTriage(fields, &rec)
	extractMetrics(fields, &rec)

	return rec, nil
}

func parseRecordTime(fields map[string]any, rec *Record) error {
	raw, exists := fields["time"]
	if !exists || raw == nil {
		return nil
	}
	s, ok := raw.(string)
	if !ok {
		return fmt.Errorf("%w: time must be a string", ErrInvalidRecord)
	}
	ts, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return fmt.Errorf("%w: invalid time %q: %w", ErrInvalidRecord, s, err)
	}
	rec.Time = ts.UTC()
	return nil
}

func parseRecordCount(fields map[string]any, rec *Record) error {
	raw, exists := fields["count"]
	if !exists || raw == nil {
		return nil
	}
	num, ok := raw.(json.Number)
	if !ok {
		return fmt.Errorf("%w: count must be an integer", ErrInvalidRecord)
	}
	n, err := num.Int64()
	if err != nil {
		return fmt.Errorf("%w: count %q is not an integer: %w", ErrInvalidRecord, num, err)
	}
	rec.Count = n
	rec.HasCount = true
	return nil
}

func extractTriage(fields map[string]any, rec *Record) {
	nested, _ := fields["triage"].(map[string]any)
	rec.TriageDecision = cmp.Or(stringField(fields, "triage.decision"), stringField(nested, "decision"))
	rec.TriageRule = cmp.Or(stringField(fields, "triage.rule"), stringField(nested, "rule"))
	rec.TriageReason = cmp.Or(stringField(fields, "triage.reason"), stringField(nested, "reason"))

	if ack, ok := fields["triage.requires_ack"].(bool); ok {
		rec.RequiresAck = ack
	} else {
		rec.RequiresAck = boolField(nested, "requires_ack")
	}
}

func extractMetrics(fields map[string]any, rec *Record) {
	for k, v := range fields {
		if !isMetricKey(k) {
			continue
		}
		if rec.Metrics == nil {
			rec.Metrics = make(map[string]any)
		}
		rec.Metrics[k] = normalizeMetricValue(v)
	}
}

func isMetricKey(k string) bool {
	if len(k) > len("_status") && strings.HasSuffix(k, "_status") {
		return true
	}
	for _, prefix := range metricPrefixes {
		if len(k) > len(prefix) && strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return isPercentileMetric(k)
}

func isPercentileMetric(k string) bool {
	if len(k) < 4 || k[0] != 'p' {
		return false
	}
	idx := strings.IndexByte(k, '_')
	if idx <= 1 || idx == len(k)-1 {
		return false
	}
	for i := 1; i < idx; i++ {
		if k[i] < '0' || k[i] > '9' {
			return false
		}
	}
	return true
}

func normalizeMetricValue(v any) any {
	num, ok := v.(json.Number)
	if !ok {
		return v
	}
	if n, err := num.Int64(); err == nil {
		return n
	}
	f, _ := num.Float64()
	return f
}

func stringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func boolField(m map[string]any, key string) bool {
	b, _ := m[key].(bool)
	return b
}
