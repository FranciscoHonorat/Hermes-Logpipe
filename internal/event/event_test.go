package event_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

func TestEventValidate(t *testing.T) {
	validTime := time.Date(2026, 10, 10, 12, 39, 58, 0, time.UTC)

	tests := []struct {
		name    string
		ev      event.Event
		wantErr error
	}{
		{
			name: "valid journald event",
			ev: event.Event{
				Time:     validTime,
				Source:   event.SourceJournald,
				Host:     "host",
				Unit:     "snapd.service",
				Priority: event.Info,
				Msg:      "started",
				Cursor:   "s=abc",
			},
			wantErr: nil,
		},
		{
			name: "valid event with missing priority",
			ev: event.Event{
				Time:   validTime,
				Source: event.SourceDpkg,
				Host:   "host",
				Unit:   "dpkg",
				Msg:    "status installed foo",
			},
			wantErr: nil,
		},
		{
			name: "missing time",
			ev: event.Event{
				Source: event.SourceJournald,
			},
			wantErr: event.ErrMissingTime,
		},
		{
			name: "invalid source",
			ev: event.Event{
				Time:   validTime,
				Source: "unknown",
			},
			wantErr: event.ErrInvalidSource,
		},
		{
			name: "invalid priority negative",
			ev: event.Event{
				Time:     validTime,
				Source:   event.SourceJournald,
				Priority: event.PriorityLevel(-1),
			},
			wantErr: event.ErrInvalidPriority,
		},
		{
			name: "invalid priority out of range",
			ev: event.Event{
				Time:     validTime,
				Source:   event.SourceJournald,
				Priority: event.PriorityLevel(99),
			},
			wantErr: event.ErrInvalidPriority,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.ev.Validate()
			if tt.wantErr == nil {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestEventJSONContract(t *testing.T) {
	t.Run("marshals canonical fields in UTC with cursor for journald", func(t *testing.T) {
		brt := time.FixedZone("BRT", -3*60*60)
		localTime := time.Date(2026, 10, 10, 9, 39, 58, 858499000, brt)

		ev := event.Event{
			Time:     localTime,
			Source:   event.SourceJournald,
			Host:     "host",
			Unit:     "snapd.service",
			Priority: event.Info,
			Msg:      "daemon ready",
			Cursor:   "s=c1c905;i=1",
		}

		data, err := json.Marshal(ev)
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal(data, &raw))

		assert.Equal(t, "2026-10-10T12:39:58.858499Z", raw["time"])
		assert.Equal(t, "journald", raw["source"])
		assert.Equal(t, "host", raw["host"])
		assert.Equal(t, "snapd.service", raw["unit"])
		assert.Equal(t, float64(6), raw["priority"])
		assert.Equal(t, "info", raw["level"])
		assert.Equal(t, "daemon ready", raw["msg"])
		assert.Equal(t, "s=c1c905;i=1", raw["cursor"])
	})

	t.Run("marshals Emerg as priority 0 and level emerg", func(t *testing.T) {
		ev := event.Event{
			Time:     time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC),
			Source:   event.SourceJournald,
			Host:     "host",
			Unit:     "kernel",
			Priority: event.Emerg,
			Msg:      "kernel panic",
			Cursor:   "s=1",
		}

		data, err := json.Marshal(ev)
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal(data, &raw))

		prio, hasPrio := raw["priority"]
		require.True(t, hasPrio, "priority 0 must not be omitted")
		assert.Equal(t, float64(0), prio)
		assert.Equal(t, "emerg", raw["level"])
	})

	t.Run("omits priority and level when PrioridadeAusente and omits empty cursor", func(t *testing.T) {
		ev := event.Event{
			Time:   time.Date(2026, 10, 8, 12, 5, 42, 0, time.UTC),
			Source: event.SourceDpkg,
			Host:   "host",
			Unit:   "dpkg",
			Msg:    "configure foo <none>",
		}

		data, err := json.Marshal(ev)
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal(data, &raw))

		assert.Equal(t, "2026-10-08T12:05:42Z", raw["time"])
		_, hasPrio := raw["priority"]
		_, hasLevel := raw["level"]
		_, hasCursor := raw["cursor"]
		assert.False(t, hasPrio)
		assert.False(t, hasLevel)
		assert.False(t, hasCursor)
	})

	t.Run("fails to marshal invalid event", func(t *testing.T) {
		_, err := json.Marshal(event.Event{Source: event.SourceJournald})
		assert.ErrorIs(t, err, event.ErrMissingTime)
	})

	t.Run("round-trips through JSON preserving UTC time and priority", func(t *testing.T) {
		brt := time.FixedZone("BRT", -3*60*60)
		original := event.Event{
			Time:     time.Date(2026, 10, 10, 9, 39, 58, 123456000, brt),
			Source:   event.SourceJournald,
			Host:     "host",
			Unit:     "fwupd.service",
			Priority: event.Warning,
			Msg:      "firmware check warning",
			Cursor:   "s=abc",
		}

		data, err := json.Marshal(original)
		require.NoError(t, err)

		var decoded event.Event
		require.NoError(t, json.Unmarshal(data, &decoded))

		assert.Equal(t, original.Time.UTC(), decoded.Time)
		assert.Equal(t, time.UTC, decoded.Time.Location())
		assert.Equal(t, original.Source, decoded.Source)
		assert.Equal(t, original.Host, decoded.Host)
		assert.Equal(t, original.Unit, decoded.Unit)
		assert.Equal(t, original.Priority, decoded.Priority)
		assert.Equal(t, "warning", decoded.Level())
		assert.Equal(t, original.Msg, decoded.Msg)
		assert.Equal(t, original.Cursor, decoded.Cursor)
	})

	t.Run("unmarshal rejects invalid or inconsistent JSON", func(t *testing.T) {
		cases := []struct {
			name string
			raw  string
		}{
			{
				name: "missing time",
				raw:  `{"source":"journald","msg":"hi"}`,
			},
			{
				name: "non-RFC3339 time",
				raw:  `{"time":"2026-10-10 12:00:00","source":"journald"}`,
			},
			{
				name: "invalid source",
				raw:  `{"time":"2026-10-10T12:00:00Z","source":"other"}`,
			},
			{
				name: "out of range priority",
				raw:  `{"time":"2026-10-10T12:00:00Z","source":"journald","priority":9}`,
			},
			{
				name: "conflicting priority and level",
				raw:  `{"time":"2026-10-10T12:00:00Z","source":"journald","priority":3,"level":"info"}`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var ev event.Event
				assert.Error(t, json.Unmarshal([]byte(tc.raw), &ev))
			})
		}
	})
}

func TestWriteJSONL(t *testing.T) {
	t.Run("writes compact single-line JSONL without HTML escaping", func(t *testing.T) {
		ev := event.Event{
			Time:     time.Date(2026, 10, 8, 12, 5, 42, 0, time.UTC),
			Source:   event.SourceDpkg,
			Host:     "host",
			Unit:     "dpkg",
			Priority: event.Info,
			Msg:      "configure poppler-utils:amd64 26.01.0-2ubuntu0.2 <none>",
		}

		var buf bytes.Buffer
		require.NoError(t, event.WriteJSONL(&buf, ev))

		line := buf.String()
		assert.True(t, bytes.HasSuffix(buf.Bytes(), []byte("\n")))
		assert.Equal(t, 1, bytes.Count(buf.Bytes(), []byte("\n")))
		assert.Contains(t, line, "<none>")
		assert.NotContains(t, line, `\u003cnone\u003e`)
	})

	t.Run("returns validation error without writing partial line", func(t *testing.T) {
		var buf bytes.Buffer
		err := event.WriteJSONL(&buf, event.Event{Source: event.SourceApt})
		assert.ErrorIs(t, err, event.ErrMissingTime)
		assert.Empty(t, buf.Bytes())
	})
}
