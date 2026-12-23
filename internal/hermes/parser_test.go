package hermes_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/FranciscoHonorat/logpipe/internal/hermes"
)

func TestStderrCollectorParsesSummaryStatsRejectedAndLogs(t *testing.T) {
	c := hermes.NewStderrCollector(hermes.StderrOptions{
		MaxRejected: 2,
		MaxLogs:     2,
	})

	lines := []string{
		"",
		`{"line":18,"stage":"parse","error":"JSON inválido: invalid character 'i'","raw":"isto não é json"}`,
		`{"line":42,"stage":"filter","error":"missing field","event":{"source":"journald","msg":"hi"}}`,
		`{"line":99,"stage":"triage","error":"third rejected should be counted but capped","raw":"x"}`,
		`{"time":"2026-10-08T12:00:00Z","level":"WARN","msg":"cardinality approaching max_keys"}`,
		`plain stderr diagnostic line`,
		`third log line should be counted but capped`,
		`{"summary":{"read":21,"emitted":5,"dropped":18,"errored":1,"generated":3,"elapsed_ms":1.301,"events_per_sec":16133.393974407827,"buffer":64,"workers":1,"gomaxprocs":8}}`,
	}

	for _, line := range lines {
		require.NoError(t, c.AddLine([]byte(line)))
	}

	require.True(t, c.HasSummary())
	sum := c.Summary()
	assert.Equal(t, int64(21), sum.Read)
	assert.Equal(t, int64(5), sum.Emitted)
	assert.Equal(t, int64(18), sum.Dropped)
	assert.Equal(t, int64(1), sum.Errored)
	assert.Equal(t, int64(3), sum.Generated)
	assert.True(t, sum.Conserved())
	assert.True(t, sum.HasStats())
	assert.InDelta(t, 1.301, sum.ElapsedMS, 1e-9)
	assert.InDelta(t, 16133.393974407827, sum.EventsPerSec, 1e-6)
	assert.Equal(t, 64, sum.Buffer)
	assert.Equal(t, 1, sum.Workers)
	assert.Equal(t, 8, sum.GOMAXPROCS)

	assert.Equal(t, int64(3), c.RejectedTotal())
	rejected := c.Rejected()
	require.Len(t, rejected, 2)
	assert.Equal(t, int64(18), rejected[0].Line)
	assert.Equal(t, "parse", rejected[0].Stage)
	assert.Equal(t, "isto não é json", rejected[0].Raw)
	assert.Empty(t, rejected[0].Event)

	assert.Equal(t, int64(42), rejected[1].Line)
	assert.Equal(t, "filter", rejected[1].Stage)
	assert.Empty(t, rejected[1].Raw)
	assert.JSONEq(t, `{"source":"journald","msg":"hi"}`, string(rejected[1].Event))

	assert.Equal(t, int64(3), c.LogsTotal())
	assert.Equal(t, []string{
		`{"time":"2026-10-08T12:00:00Z","level":"WARN","msg":"cardinality approaching max_keys"}`,
		`plain stderr diagnostic line`,
	}, c.Logs())
}

func TestStderrCollectorEdgeCases(t *testing.T) {
	t.Run("parses summary without --stats and with stopped/error", func(t *testing.T) {
		c := hermes.NewStderrCollector(hermes.StderrOptions{})
		err := c.AddLine([]byte(`{"summary":{"read":10,"emitted":8,"dropped":2,"errored":0,"generated":0,"stopped":"sigint","error":"interrupted"}}`))
		require.NoError(t, err)
		require.True(t, c.HasSummary())

		sum := c.Summary()
		assert.True(t, sum.Conserved())
		assert.False(t, sum.HasStats())
		assert.Equal(t, "sigint", sum.Stopped)
		assert.Equal(t, "interrupted", sum.Error)
	})

	t.Run("sanitizes invalid UTF-8 in plain stderr log lines", func(t *testing.T) {
		c := hermes.NewStderrCollector(hermes.StderrOptions{})
		require.NoError(t, c.AddLine([]byte("bad \xff bytes")))
		assert.Equal(t, []string{"bad \uFFFD bytes"}, c.Logs())
	})

	t.Run("does not misclassify slog JSON log with stage and error attributes as rejected record", func(t *testing.T) {
		c := hermes.NewStderrCollector(hermes.StderrOptions{})
		line := `{"time":"2026-10-08T12:00:00Z","level":"WARN","msg":"stage warning","stage":"dedup","error":"max_keys reached"}`
		require.NoError(t, c.AddLine([]byte(line)))
		assert.Zero(t, c.RejectedTotal())
		assert.Equal(t, int64(1), c.LogsTotal())
		assert.Equal(t, []string{line}, c.Logs())
	})

	malformed := []struct {
		name string
		line string
	}{
		{"string summary", `{"summary":"not-an-object"}`},
		{"null summary", `{"summary":null}`},
		{"wrong field type in summary", `{"summary":{"read":"twenty"}}`},
	}
	for _, tc := range malformed {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			c := hermes.NewStderrCollector(hermes.StderrOptions{})
			err := c.AddLine([]byte(tc.line))
			require.ErrorIs(t, err, hermes.ErrInvalidSummary)
			assert.False(t, c.HasSummary())
		})
	}
}

func TestParseStdoutLineAggregatedRecord(t *testing.T) {
	line := `{"avg_cpu":12.5,"count":12,"evicted":true,"host":"ubuntu","max_cpu":40,"min_cpu":1,"p95_latency_ms":285.5,"p9a_fake":1,"p_short":1,"p95_":1,"ratio_energy_wh_units_ok":null,"ratio_energy_wh_units_ok_status":"undefined_denominator","source":"journald","sum_energy_wh":420,"time":"2026-10-08T14:30:00.123Z","triage.decision":"quarantine","triage.reason":"oom detected","triage.requires_ack":true,"triage.rule":"oom_or_segfault","unit":"kernel"}`

	rec, err := hermes.ParseStdoutLine([]byte(line))
	require.NoError(t, err)

	assert.Equal(t, time.Date(2026, 10, 8, 14, 30, 0, 123000000, time.UTC), rec.Time)
	assert.Equal(t, "journald", rec.Source)
	assert.Equal(t, "ubuntu", rec.Host)
	assert.Equal(t, "kernel", rec.Unit)
	assert.Equal(t, "quarantine", rec.TriageDecision)
	assert.Equal(t, "oom_or_segfault", rec.TriageRule)
	assert.Equal(t, "oom detected", rec.TriageReason)
	assert.True(t, rec.RequiresAck)
	assert.True(t, rec.HasCount)
	assert.Equal(t, int64(12), rec.Count)
	assert.True(t, rec.Evicted)

	assert.Equal(t, map[string]any{
		"avg_cpu":                         12.5,
		"max_cpu":                         int64(40),
		"min_cpu":                         int64(1),
		"p95_latency_ms":                  285.5,
		"ratio_energy_wh_units_ok":        nil,
		"ratio_energy_wh_units_ok_status": "undefined_denominator",
		"sum_energy_wh":                   int64(420),
	}, rec.Metrics)
}

func TestParseStdoutLineTriagedEvents(t *testing.T) {
	t.Run("matched triage rule with nested triage object", func(t *testing.T) {
		line := `{"host":"host","level":"err","msg":"Out of memory","priority":3,"source":"journald","time":"2026-10-08T12:00:00-03:00","triage":{"decision":"human_review","reason":"erro com n alto","requires_ack":true,"rule":"erro_lento"},"unit":"kernel"}`

		rec, err := hermes.ParseStdoutLine([]byte(line))
		require.NoError(t, err)

		assert.Equal(t, time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC), rec.Time)
		assert.Equal(t, "journald", rec.Source)
		assert.Equal(t, "host", rec.Host)
		assert.Equal(t, "kernel", rec.Unit)
		assert.Equal(t, "err", rec.Level)
		assert.Equal(t, "Out of memory", rec.Msg)
		assert.Equal(t, "human_review", rec.TriageDecision)
		assert.Equal(t, "erro_lento", rec.TriageRule)
		assert.Equal(t, "erro com n alto", rec.TriageReason)
		assert.True(t, rec.RequiresAck)
		assert.False(t, rec.HasCount)
		assert.Nil(t, rec.Metrics)
	})

	t.Run("default auto_ok triage with null rule and reason", func(t *testing.T) {
		line := `{"level":"info","time":"2026-01-01T00:00:00Z","triage":{"decision":"auto_ok","reason":null,"requires_ack":false,"rule":null}}`

		rec, err := hermes.ParseStdoutLine([]byte(line))
		require.NoError(t, err)

		assert.Equal(t, "auto_ok", rec.TriageDecision)
		assert.Empty(t, rec.TriageRule)
		assert.Empty(t, rec.TriageReason)
		assert.False(t, rec.RequiresAck)
	})
}

func TestParseStdoutLineErrors(t *testing.T) {
	tests := []struct {
		name string
		line string
	}{
		{"empty line", "   "},
		{"invalid json", "{bad"},
		{"trailing json object", `{"count":1}{"count":2}`},
		{"non-object array", "[1,2,3]"},
		{"non-object scalar", `"hello"`},
		{"non-string timestamp", `{"time":12345}`},
		{"invalid timestamp", `{"time":"not-a-timestamp"}`},
		{"non-numeric count", `{"count":"twelve"}`},
		{"fractional count", `{"count":1.5}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := hermes.ParseStdoutLine([]byte(tc.line))
			require.ErrorIs(t, err, hermes.ErrInvalidRecord)
		})
	}
}

func BenchmarkParseStdoutLine(b *testing.B) {
	line := []byte(`{"count":12,"host":"ubuntu","source":"journald","time":"2026-10-08T14:30:00Z","triage.decision":"human_review","triage.rule":"service_failure","unit":"snapd.service"}`)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := hermes.ParseStdoutLine(line); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStderrCollectorAddLine(b *testing.B) {
	summary := []byte(`{"summary":{"read":21,"emitted":5,"dropped":18,"errored":1,"generated":3,"elapsed_ms":1.301,"events_per_sec":16133.393974407827,"buffer":64,"workers":1,"gomaxprocs":8}}`)
	c := hermes.NewStderrCollector(hermes.StderrOptions{})
	b.ReportAllocs()
	for b.Loop() {
		if err := c.AddLine(summary); err != nil {
			b.Fatal(err)
		}
	}
}
