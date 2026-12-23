package journald_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/journald"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseLine(t *testing.T) {
	t.Run("parses standard journald JSON record into canonical UTC event", func(t *testing.T) {
		raw := []byte(`{"__REALTIME_TIMESTAMP":"1791635998858499","_HOSTNAME":"host","_SYSTEMD_UNIT":"snapd.service","PRIORITY":"6","MESSAGE":"daemon ready","__CURSOR":"s=c1c905;i=4d5ee1"}`)

		ev, err := journald.ParseLine(raw)
		require.NoError(t, err)

		assert.Equal(t, time.UnixMicro(1791635998858499).UTC(), ev.Time)
		assert.Equal(t, time.UTC, ev.Time.Location())
		assert.Equal(t, event.SourceJournald, ev.Source)
		assert.Equal(t, "host", ev.Host)
		assert.Equal(t, "snapd.service", ev.Unit)
		assert.Equal(t, event.Info, ev.Priority)
		assert.Equal(t, "daemon ready", ev.Msg)
		assert.Equal(t, "s=c1c905;i=4d5ee1", ev.Cursor)
		assert.NoError(t, ev.Validate())
	})

	t.Run("decodes binary byte-array MESSAGE including ANSI escapes and invalid UTF-8", func(t *testing.T) {
		tests := []struct {
			name string
			raw  string
			want string
		}{
			{
				name: "ANSI escape byte array",
				raw:  `{"__REALTIME_TIMESTAMP":"1791635998858499","MESSAGE":[27,91,51,51,109,87,65,82,78,27,91,48,109]}`,
				want: "\x1b[33mWARN\x1b[0m",
			},
			{
				name: "invalid UTF-8 bytes sanitized to U+FFFD",
				raw:  `{"__REALTIME_TIMESTAMP":"1791635998858499","MESSAGE":[111,107,32,255,254,32,101,110,100]}`,
				want: "ok \uFFFD end",
			},
			{
				name: "empty byte array",
				raw:  `{"__REALTIME_TIMESTAMP":"1791635998858499","MESSAGE":[]}`,
				want: "",
			},
			{
				name: "null MESSAGE",
				raw:  `{"__REALTIME_TIMESTAMP":"1791635998858499","MESSAGE":null}`,
				want: "",
			},
			{
				name: "omitted MESSAGE",
				raw:  `{"__REALTIME_TIMESTAMP":"1791635998858499"}`,
				want: "",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				ev, err := journald.ParseLine([]byte(tt.raw))
				require.NoError(t, err)
				assert.True(t, utf8.ValidString(ev.Msg))
				assert.Equal(t, tt.want, ev.Msg)
			})
		}
	})

	t.Run("resolves unit with precedence UNIT > USER_UNIT > _SYSTEMD_UNIT > SYSLOG_IDENTIFIER > _COMM", func(t *testing.T) {
		tests := []struct {
			name string
			raw  string
			want string
		}{
			{
				name: "UNIT beats _SYSTEMD_UNIT init.scope",
				raw:  `{"__REALTIME_TIMESTAMP":"1000","UNIT":"fwupd.service","_SYSTEMD_UNIT":"init.scope","SYSLOG_IDENTIFIER":"systemd","_COMM":"systemd"}`,
				want: "fwupd.service",
			},
			{
				name: "USER_UNIT beats _SYSTEMD_UNIT user@1000.service",
				raw:  `{"__REALTIME_TIMESTAMP":"1000","USER_UNIT":"backup.service","_SYSTEMD_UNIT":"user@1000.service","SYSLOG_IDENTIFIER":"systemd"}`,
				want: "backup.service",
			},
			{
				name: "_SYSTEMD_UNIT beats SYSLOG_IDENTIFIER and _COMM",
				raw:  `{"__REALTIME_TIMESTAMP":"1000","_SYSTEMD_UNIT":"dbus.service","SYSLOG_IDENTIFIER":"dbus-daemon","_COMM":"dbus-daemon"}`,
				want: "dbus.service",
			},
			{
				name: "SYSLOG_IDENTIFIER for kernel without _SYSTEMD_UNIT",
				raw:  `{"__REALTIME_TIMESTAMP":"1000","SYSLOG_IDENTIFIER":"kernel","_COMM":"kworker"}`,
				want: "kernel",
			},
			{
				name: "_COMM as final fallback",
				raw:  `{"__REALTIME_TIMESTAMP":"1000","_COMM":"cron"}`,
				want: "cron",
			},
			{
				name: "empty unit when all identifiers absent",
				raw:  `{"__REALTIME_TIMESTAMP":"1000"}`,
				want: "",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				ev, err := journald.ParseLine([]byte(tt.raw))
				require.NoError(t, err)
				assert.Equal(t, tt.want, ev.Unit)
			})
		}
	})

	t.Run("handles PRIORITY absent vs Emerg 0 and Unix epoch timestamp 0", func(t *testing.T) {
		evAbsent, err := journald.ParseLine([]byte(`{"__REALTIME_TIMESTAMP":"0"}`))
		require.NoError(t, err)
		assert.Equal(t, time.UnixMicro(0).UTC(), evAbsent.Time)
		assert.Equal(t, event.PrioridadeAusente, evAbsent.Priority)

		evEmerg, err := journald.ParseLine([]byte(`{"__REALTIME_TIMESTAMP":"1000","PRIORITY":"0"}`))
		require.NoError(t, err)
		assert.Equal(t, event.Emerg, evEmerg.Priority)
	})

	t.Run("sanitizes raw non-UTF-8 bytes inside JSON string MESSAGE", func(t *testing.T) {
		raw := append([]byte(`{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"bad `), 0xff, 0xfe, '"', '}')
		ev, err := journald.ParseLine(raw)
		require.NoError(t, err)
		assert.True(t, utf8.ValidString(ev.Msg))
		assert.Contains(t, ev.Msg, "\uFFFD")
	})

	t.Run("rejects malformed lines and invalid fields", func(t *testing.T) {
		cases := []struct {
			name    string
			raw     string
			wantErr error
		}{
			{name: "empty line", raw: "", wantErr: journald.ErrMalformedJSON},
			{name: "corrupt JSON", raw: "{not-json", wantErr: journald.ErrMalformedJSON},
			{name: "JSON array instead of object", raw: "[]", wantErr: journald.ErrMalformedJSON},
			{name: "JSON null", raw: "null", wantErr: journald.ErrMalformedJSON},
			{name: "PRIORITY wrong JSON type", raw: `{"__REALTIME_TIMESTAMP":"1000","PRIORITY":6}`, wantErr: journald.ErrMalformedJSON},
			{name: "missing timestamp", raw: `{"MESSAGE":"hi"}`, wantErr: journald.ErrMissingTimestamp},
			{name: "empty timestamp", raw: `{"__REALTIME_TIMESTAMP":""}`, wantErr: journald.ErrMissingTimestamp},
			{name: "non-numeric timestamp", raw: `{"__REALTIME_TIMESTAMP":"abc"}`, wantErr: journald.ErrInvalidTimestamp},
			{name: "negative timestamp", raw: `{"__REALTIME_TIMESTAMP":"-100"}`, wantErr: journald.ErrInvalidTimestamp},
			{name: "invalid priority value", raw: `{"__REALTIME_TIMESTAMP":"1000","PRIORITY":"9"}`, wantErr: journald.ErrInvalidPriority},
			{name: "MESSAGE is number", raw: `{"__REALTIME_TIMESTAMP":"1000","MESSAGE":123}`, wantErr: journald.ErrInvalidMessage},
			{name: "MESSAGE is object", raw: `{"__REALTIME_TIMESTAMP":"1000","MESSAGE":{"a":1}}`, wantErr: journald.ErrInvalidMessage},
			{name: "MESSAGE is bool", raw: `{"__REALTIME_TIMESTAMP":"1000","MESSAGE":true}`, wantErr: journald.ErrInvalidMessage},
			{name: "MESSAGE byte > 255", raw: `{"__REALTIME_TIMESTAMP":"1000","MESSAGE":[65,256]}`, wantErr: journald.ErrInvalidMessage},
			{name: "MESSAGE byte < 0", raw: `{"__REALTIME_TIMESTAMP":"1000","MESSAGE":[-1]}`, wantErr: journald.ErrInvalidMessage},
			{name: "MESSAGE array with string", raw: `{"__REALTIME_TIMESTAMP":"1000","MESSAGE":["a"]}`, wantErr: journald.ErrInvalidMessage},
			{name: "MESSAGE array with float", raw: `{"__REALTIME_TIMESTAMP":"1000","MESSAGE":[1.5]}`, wantErr: journald.ErrInvalidMessage},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := journald.ParseLine([]byte(tc.raw))
				require.Error(t, err)
				assert.ErrorIs(t, err, tc.wantErr)
			})
		}
	})
}

func TestParseStream(t *testing.T) {
	t.Run("skips blank and malformed lines, reports errors, and emits valid events", func(t *testing.T) {
		input := strings.Join([]string{
			`{"__REALTIME_TIMESTAMP":"1000","PRIORITY":"6","MESSAGE":"first","__CURSOR":"c1"}`,
			``,
			`   `,
			`{corrupt json`,
			`{"__REALTIME_TIMESTAMP":"2000","PRIORITY":"4","MESSAGE":[65,66],"__CURSOR":"c2"}`,
			`{"MESSAGE":"no timestamp"}`,
		}, "\n")

		var events []event.Event
		type badLine struct {
			num int
			raw string
			err error
		}
		var bad []badLine

		err := journald.ParseStream(
			context.Background(),
			strings.NewReader(input),
			func(ev event.Event) error {
				events = append(events, ev)
				return nil
			},
			func(lineNum int, raw string, err error) {
				bad = append(bad, badLine{num: lineNum, raw: raw, err: err})
			},
		)
		require.NoError(t, err)

		require.Len(t, events, 2)
		assert.Equal(t, "first", events[0].Msg)
		assert.Equal(t, "AB", events[1].Msg)

		require.Len(t, bad, 2)
		assert.Equal(t, 4, bad[0].num)
		assert.ErrorIs(t, bad[0].err, journald.ErrMalformedJSON)
		assert.Equal(t, 6, bad[1].num)
		assert.ErrorIs(t, bad[1].err, journald.ErrMissingTimestamp)
	})

	t.Run("allows nil onErr callback without panicking", func(t *testing.T) {
		input := "{bad\n" + `{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"ok"}` + "\n"
		var count int

		err := journald.ParseStream(context.Background(), strings.NewReader(input), func(event.Event) error {
			count++
			return nil
		}, nil)
		require.NoError(t, err)
		assert.Equal(t, 1, count)
	})

	t.Run("propagates emit error immediately", func(t *testing.T) {
		sentinel := errors.New("downstream closed")
		input := `{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"one"}` + "\n" +
			`{"__REALTIME_TIMESTAMP":"2000","MESSAGE":"two"}` + "\n"

		seen := 0
		err := journald.ParseStream(context.Background(), strings.NewReader(input), func(event.Event) error {
			seen++
			return sentinel
		}, nil)
		assert.ErrorIs(t, err, sentinel)
		assert.Equal(t, 1, seen)
	})

	t.Run("respects context cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		input := `{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"one"}` + "\n" +
			`{"__REALTIME_TIMESTAMP":"2000","MESSAGE":"two"}` + "\n"

		seen := 0
		err := journald.ParseStream(ctx, strings.NewReader(input), func(event.Event) error {
			seen++
			cancel()
			return nil
		}, nil)
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, seen)
	})

	t.Run("parses all 500 real anonymized records from testdata/journald.jsonl into valid JSONL", func(t *testing.T) {
		f, err := os.Open(filepath.Join("..", "..", "testdata", "journald.jsonl"))
		require.NoError(t, err)
		defer func() { _ = f.Close() }()

		var out bytes.Buffer
		var count, parseErrs int

		err = journald.ParseStream(
			context.Background(),
			f,
			func(ev event.Event) error {
				count++
				assert.Equal(t, event.SourceJournald, ev.Source)
				assert.Equal(t, time.UTC, ev.Time.Location())
				assert.NotEmpty(t, ev.Cursor)
				assert.NotEmpty(t, ev.Unit)
				assert.True(t, utf8.ValidString(ev.Msg))
				return event.WriteJSONL(&out, ev)
			},
			func(_ int, _ string, _ error) {
				parseErrs++
			},
		)
		require.NoError(t, err)
		assert.Equal(t, 500, count)
		assert.Equal(t, 0, parseErrs)
		assert.Equal(t, 500, bytes.Count(out.Bytes(), []byte("\n")))
	})
}

func BenchmarkParseLine(b *testing.B) {
	strLine := []byte(`{"__REALTIME_TIMESTAMP":"1791635998858499","_HOSTNAME":"host","_SYSTEMD_UNIT":"snapd.service","PRIORITY":"6","MESSAGE":"storehelpers.go:919: cannot refresh","__CURSOR":"s=c1c905cba31247189c4c57d2605ee69d;i=4d5ee1"}`)
	binLine := []byte(`{"__REALTIME_TIMESTAMP":"1791635998858499","_HOSTNAME":"host","_SYSTEMD_UNIT":"app.service","PRIORITY":"4","MESSAGE":[27,91,51,51,109,87,65,82,78,27,91,48,109],"__CURSOR":"s=c1c905;i=2"}`)

	b.Run("string_message", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := journald.ParseLine(strLine); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("binary_message", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := journald.ParseLine(binLine); err != nil {
				b.Fatal(err)
			}
		}
	})
}
