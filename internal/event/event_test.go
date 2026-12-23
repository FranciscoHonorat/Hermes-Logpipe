package event_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failingWriter struct {
	err error
}

func (w failingWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

func marshalToMap(t *testing.T, ev event.Event) map[string]any {
	t.Helper()
	data, err := json.Marshal(ev)
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	return raw
}

func TestSourceValid(t *testing.T) {
	tests := []struct {
		name   string
		source event.Source
		valid  bool
	}{
		{name: "journald", source: event.SourceJournald, valid: true},
		{name: "dpkg", source: event.SourceDpkg, valid: true},
		{name: "apt", source: event.SourceApt, valid: true},
		{name: "empty", source: "", valid: false},
		{name: "unknown", source: "syslog", valid: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.valid, tt.source.Valid())
		})
	}
}

func TestEventLevel(t *testing.T) {
	tests := []struct {
		name     string
		priority event.PriorityLevel
		want     string
	}{
		{name: "absent priority returns empty level", priority: event.PrioridadeAusente, want: ""},
		{name: "emerg", priority: event.Emerg, want: "emerg"},
		{name: "err", priority: event.Err, want: "err"},
		{name: "info", priority: event.Info, want: "info"},
		{name: "debug", priority: event.Debug, want: "debug"},
		{name: "invalid negative priority returns empty level", priority: event.PriorityLevel(-1), want: ""},
		{name: "invalid out-of-range priority returns empty level", priority: event.PriorityLevel(99), want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, (event.Event{Priority: tt.priority}).Level())
		})
	}
}

func TestEventValidate(t *testing.T) {
	ts := time.Date(2026, 10, 10, 12, 39, 58, 0, time.UTC)

	tests := []struct {
		name    string
		ev      event.Event
		wantErr error
	}{
		{name: "valid journald event", ev: event.Event{Time: ts, Source: event.SourceJournald, Host: "host", Unit: "snapd.service", Priority: event.Info, Msg: "started", Cursor: "s=abc"}},
		{name: "valid event with missing priority", ev: event.Event{Time: ts, Source: event.SourceDpkg, Host: "host", Unit: "dpkg", Msg: "status installed foo"}},
		{name: "valid apt event", ev: event.Event{Time: ts, Source: event.SourceApt, Host: "host", Unit: "apt", Priority: event.Info, Msg: "apt install curl"}},
		{name: "missing time", ev: event.Event{Source: event.SourceJournald}, wantErr: event.ErrMissingTime},
		{name: "invalid source", ev: event.Event{Time: ts, Source: "unknown"}, wantErr: event.ErrInvalidSource},
		{name: "invalid priority negative", ev: event.Event{Time: ts, Source: event.SourceJournald, Priority: event.PriorityLevel(-1)}, wantErr: event.ErrInvalidPriority},
		{name: "invalid priority out of range", ev: event.Event{Time: ts, Source: event.SourceJournald, Priority: event.PriorityLevel(99)}, wantErr: event.ErrInvalidPriority},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ErrorIs(t, tt.ev.Validate(), tt.wantErr)
		})
	}
}

func TestEventJSONContract(t *testing.T) {
	brt := time.FixedZone("BRT", -3*60*60)

	t.Run("marshals canonical fields in UTC with cursor for journald", func(t *testing.T) {
		raw := marshalToMap(t, event.Event{
			Time:     time.Date(2026, 10, 10, 9, 39, 58, 858499000, brt),
			Source:   event.SourceJournald,
			Host:     "host",
			Unit:     "snapd.service",
			Priority: event.Info,
			Msg:      "daemon ready",
			Cursor:   "s=c1c905;i=1",
		})

		assert.Equal(t, map[string]any{
			"time":     "2026-10-10T12:39:58.858499Z",
			"source":   "journald",
			"host":     "host",
			"unit":     "snapd.service",
			"priority": float64(6),
			"level":    "info",
			"msg":      "daemon ready",
			"cursor":   "s=c1c905;i=1",
		}, raw)
	})

	t.Run("marshals Emerg as priority 0 and level emerg", func(t *testing.T) {
		raw := marshalToMap(t, event.Event{
			Time:     time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC),
			Source:   event.SourceJournald,
			Host:     "host",
			Unit:     "kernel",
			Priority: event.Emerg,
			Msg:      "kernel panic",
			Cursor:   "s=1",
		})

		assert.Contains(t, raw, "priority")
		assert.Equal(t, float64(0), raw["priority"])
		assert.Equal(t, "emerg", raw["level"])
	})

	t.Run("omits priority and level when PrioridadeAusente and omits empty cursor", func(t *testing.T) {
		raw := marshalToMap(t, event.Event{
			Time:   time.Date(2026, 10, 8, 12, 5, 42, 0, time.UTC),
			Source: event.SourceDpkg,
			Host:   "host",
			Unit:   "dpkg",
			Msg:    "configure foo <none>",
		})

		assert.Equal(t, "2026-10-08T12:05:42Z", raw["time"])
		assert.NotContains(t, raw, "priority")
		assert.NotContains(t, raw, "level")
		assert.NotContains(t, raw, "cursor")
	})

	t.Run("fails to marshal invalid event", func(t *testing.T) {
		_, err := json.Marshal(event.Event{Source: event.SourceJournald})
		assert.ErrorIs(t, err, event.ErrMissingTime)
	})

	t.Run("round-trips through JSON preserving UTC time and priority across sources", func(t *testing.T) {
		originals := []event.Event{
			{
				Time:     time.Date(2026, 10, 10, 9, 39, 58, 123456000, brt),
				Source:   event.SourceJournald,
				Host:     "host",
				Unit:     "fwupd.service",
				Priority: event.Warning,
				Msg:      "firmware check warning",
				Cursor:   "s=abc",
			},
			{
				Time:     time.Date(2026, 10, 7, 6, 13, 0, 0, brt),
				Source:   event.SourceApt,
				Host:     "host",
				Unit:     "apt",
				Priority: event.Info,
				Msg:      `cmd="apt-get install -y tofu" install=1`,
			},
		}

		for _, original := range originals {
			t.Run(string(original.Source), func(t *testing.T) {
				data, err := json.Marshal(original)
				require.NoError(t, err)

				var decoded event.Event
				require.NoError(t, json.Unmarshal(data, &decoded))

				want := original
				want.Time = original.Time.UTC()
				assert.Equal(t, time.UTC, decoded.Time.Location())
				assert.Equal(t, want, decoded)
				assert.Equal(t, original.Level(), decoded.Level())
			})
		}
	})

	t.Run("unmarshal edge cases for priority, level, and non-UTC offset", func(t *testing.T) {
		cases := []struct {
			name     string
			raw      string
			wantTime time.Time
			wantPrio event.PriorityLevel
		}{
			{
				name:     "level only resolves priority",
				raw:      `{"time":"2026-10-10T12:00:00Z","source":"dpkg","level":"warn"}`,
				wantTime: time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC),
				wantPrio: event.Warning,
			},
			{
				name:     "priority zero only resolves Emerg",
				raw:      `{"time":"2026-10-10T12:00:00Z","source":"journald","priority":0}`,
				wantTime: time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC),
				wantPrio: event.Emerg,
			},
			{
				name:     "neither priority nor level resolves PrioridadeAusente",
				raw:      `{"time":"2026-10-10T12:00:00Z","source":"apt"}`,
				wantTime: time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC),
				wantPrio: event.PrioridadeAusente,
			},
			{
				name:     "non-UTC RFC3339 offset normalizes to UTC",
				raw:      `{"time":"2026-10-10T09:39:58-03:00","source":"journald","priority":6}`,
				wantTime: time.Date(2026, 10, 10, 12, 39, 58, 0, time.UTC),
				wantPrio: event.Info,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var ev event.Event
				require.NoError(t, json.Unmarshal([]byte(tc.raw), &ev))
				assert.Equal(t, tc.wantTime, ev.Time)
				assert.Equal(t, time.UTC, ev.Time.Location())
				assert.Equal(t, tc.wantPrio, ev.Priority)
			})
		}
	})

	t.Run("unmarshal rejects invalid or inconsistent JSON without mutating receiver", func(t *testing.T) {
		cases := []struct {
			name    string
			raw     string
			wantErr error
		}{
			{name: "malformed JSON syntax", raw: `{invalid`},
			{name: "missing time", raw: `{"source":"journald","msg":"hi"}`, wantErr: event.ErrMissingTime},
			{name: "non-RFC3339 time", raw: `{"time":"2026-10-10 12:00:00","source":"journald"}`, wantErr: event.ErrInvalidTime},
			{name: "zero RFC3339 time", raw: `{"time":"0001-01-01T00:00:00Z","source":"journald"}`, wantErr: event.ErrMissingTime},
			{name: "invalid source", raw: `{"time":"2026-10-10T12:00:00Z","source":"other"}`, wantErr: event.ErrInvalidSource},
			{name: "negative priority", raw: `{"time":"2026-10-10T12:00:00Z","source":"journald","priority":-1}`, wantErr: event.ErrInvalidPriority},
			{name: "out of range priority", raw: `{"time":"2026-10-10T12:00:00Z","source":"journald","priority":9}`, wantErr: event.ErrInvalidPriority},
			{name: "unknown level", raw: `{"time":"2026-10-10T12:00:00Z","source":"journald","level":"fatal"}`, wantErr: event.ErrInvalidPriority},
			{name: "conflicting priority and level", raw: `{"time":"2026-10-10T12:00:00Z","source":"journald","priority":3,"level":"info"}`, wantErr: event.ErrInconsistentPriority},
		}

		before := event.Event{
			Time:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			Source:   event.SourceDpkg,
			Host:     "existing",
			Unit:     "dpkg",
			Priority: event.Notice,
			Msg:      "untouched",
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ev := before
				err := ev.UnmarshalJSON([]byte(tc.raw))
				require.Error(t, err)
				if tc.wantErr != nil {
					assert.ErrorIs(t, err, tc.wantErr)
				}
				assert.Equal(t, before, ev)
			})
		}
	})
}

func TestWriteJSONL(t *testing.T) {
	t.Run("writes compact single-line JSONL without HTML escaping and escapes control chars", func(t *testing.T) {
		ev := event.Event{
			Time:     time.Date(2026, 10, 8, 12, 5, 42, 0, time.UTC),
			Source:   event.SourceDpkg,
			Host:     "host",
			Unit:     "dpkg",
			Priority: event.Info,
			Msg:      "line1\nline2\t\"quoted\" & <none> ação",
		}

		var buf bytes.Buffer
		require.NoError(t, event.WriteJSONL(&buf, ev))

		line := buf.String()
		assert.True(t, bytes.HasSuffix(buf.Bytes(), []byte("\n")))
		assert.Equal(t, 1, bytes.Count(buf.Bytes(), []byte("\n")))
		assert.Contains(t, line, "<none>")
		assert.NotContains(t, line, `\u003cnone\u003e`)
		assert.NotContains(t, line, `\u0026`)

		var decoded event.Event
		require.NoError(t, json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &decoded))
		assert.Equal(t, ev.Msg, decoded.Msg)
	})

	t.Run("returns validation error without writing partial line", func(t *testing.T) {
		var buf bytes.Buffer
		err := event.WriteJSONL(&buf, event.Event{Source: event.SourceApt})
		assert.ErrorIs(t, err, event.ErrMissingTime)
		assert.Empty(t, buf.Bytes())
	})

	t.Run("propagates underlying writer error", func(t *testing.T) {
		writeErr := errors.New("disk full")
		ev := event.Event{
			Time:   time.Date(2026, 10, 8, 12, 5, 42, 0, time.UTC),
			Source: event.SourceDpkg,
			Msg:    "ok",
		}

		assert.ErrorIs(t, event.WriteJSONL(failingWriter{err: writeErr}, ev), writeErr)
	})
}

func BenchmarkWriteJSONL(b *testing.B) {
	ev := event.Event{
		Time:     time.Date(2026, 10, 10, 12, 39, 58, 858499000, time.UTC),
		Source:   event.SourceJournald,
		Host:     "host",
		Unit:     "snapd.service",
		Priority: event.Info,
		Msg:      "storehelpers.go:919: cannot refresh: snap has no updates available",
		Cursor:   "s=c1c905cba31247189c4c57d2605ee69d;i=4d5ee1",
	}

	b.ReportAllocs()
	for b.Loop() {
		if err := event.WriteJSONL(io.Discard, ev); err != nil {
			b.Fatal(err)
		}
	}
}
