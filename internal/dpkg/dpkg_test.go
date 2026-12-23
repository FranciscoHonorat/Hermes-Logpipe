package dpkg_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/FranciscoHonorat/logpipe/internal/dpkg"
	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/logio"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type errReader struct{ err error }

func (r errReader) Read(_ []byte) (int, error) { return 0, r.err }

func discardEmit(event.Event) error { return nil }

func mustLoadLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	require.NoError(t, err)
	return loc
}

func writePlainFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func writeGzipFile(t *testing.T, path, content string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, err := gz.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
}

func collectStream(
	ctx context.Context,
	r io.Reader,
	host string,
	loc *time.Location,
	onErr logio.ParseErrorFunc,
) ([]event.Event, error) {
	var events []event.Event
	err := dpkg.ParseStream(ctx, r, host, loc, func(ev event.Event) error {
		events = append(events, ev)
		return nil
	}, onErr)
	return events, err
}

func collectEvents(ctx context.Context, p *dpkg.Producer) ([]event.Event, error) {
	var events []event.Event
	err := p.Produce(ctx, func(ev event.Event) error {
		events = append(events, ev)
		return nil
	})
	return events, err
}

func TestParseLine(t *testing.T) {
	sp := mustLoadLocation(t, "America/Sao_Paulo")
	ny := mustLoadLocation(t, "America/New_York")

	t.Run("parses dpkg actions and converts local timezones to UTC", func(t *testing.T) {
		tests := []struct {
			name     string
			line     string
			loc      *time.Location
			wantTime time.Time
			wantMsg  string
		}{
			{
				name:     "configure in America/Sao_Paulo (UTC-3)",
				line:     "2026-10-08 09:05:42 configure poppler-utils:amd64 26.01.0-2ubuntu0.2 <none>",
				loc:      sp,
				wantTime: time.Date(2026, 10, 8, 12, 5, 42, 0, time.UTC),
				wantMsg:  "configure poppler-utils:amd64 26.01.0-2ubuntu0.2 <none>",
			},
			{
				name:     "upgrade in Asia/Tokyo (UTC+9) crosses UTC date boundary",
				line:     "2026-10-08 02:05:48 upgrade sudo:amd64 1.9.17p2-1ubuntu3.1 1.9.17p2-1ubuntu3.2",
				loc:      mustLoadLocation(t, "Asia/Tokyo"),
				wantTime: time.Date(2026, 10, 7, 17, 5, 48, 0, time.UTC),
				wantMsg:  "upgrade sudo:amd64 1.9.17p2-1ubuntu3.1 1.9.17p2-1ubuntu3.2",
			},
			{
				name:     "startup in America/New_York summer DST (EDT UTC-4)",
				line:     "2026-07-15 10:00:00 startup archives unpack",
				loc:      ny,
				wantTime: time.Date(2026, 7, 15, 14, 0, 0, 0, time.UTC),
				wantMsg:  "startup archives unpack",
			},
			{
				name:     "status in America/New_York winter standard (EST UTC-5)",
				line:     "2026-01-15 10:00:00 status installed libc-bin:amd64 2.43-2ubuntu2.4",
				loc:      ny,
				wantTime: time.Date(2026, 1, 15, 15, 0, 0, 0, time.UTC),
				wantMsg:  "status installed libc-bin:amd64 2.43-2ubuntu2.4",
			},
			{
				name:     "trigproc in Asia/Kolkata (UTC+05:30) with trailing whitespace trimmed",
				line:     "2026-10-08 06:00:00 trigproc man-db:amd64 2.13.1-1build1 <none>   ",
				loc:      mustLoadLocation(t, "Asia/Kolkata"),
				wantTime: time.Date(2026, 10, 8, 0, 30, 0, 0, time.UTC),
				wantMsg:  "trigproc man-db:amd64 2.13.1-1build1 <none>",
			},
			{
				name:     "leap day and month rollover to UTC",
				line:     "2028-02-29 23:30:00 install leap-pkg:amd64 <none> 1.0",
				loc:      sp,
				wantTime: time.Date(2028, 3, 1, 2, 30, 0, 0, time.UTC),
				wantMsg:  "install leap-pkg:amd64 <none> 1.0",
			},
			{
				name:     "year rollover to UTC",
				line:     "2026-12-31 23:30:00 upgrade tzdata:all 2026a 2026b",
				loc:      sp,
				wantTime: time.Date(2027, 1, 1, 2, 30, 0, 0, time.UTC),
				wantMsg:  "upgrade tzdata:all 2026a 2026b",
			},
			{
				name:     "leading spaces, multiple spaces before action, and valid multi-byte UTF-8",
				line:     "  2026-10-08 09:05:42   configure ação-pkg:amd64 1.0 <none>",
				loc:      time.UTC,
				wantTime: time.Date(2026, 10, 8, 9, 5, 42, 0, time.UTC),
				wantMsg:  "configure ação-pkg:amd64 1.0 <none>",
			},
			{
				name:     "minimum valid 1-char message",
				line:     "2026-10-08 09:05:42 x",
				loc:      time.UTC,
				wantTime: time.Date(2026, 10, 8, 9, 5, 42, 0, time.UTC),
				wantMsg:  "x",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				ev, err := dpkg.ParseLine([]byte(tt.line), "host", tt.loc)
				require.NoError(t, err)
				assert.Equal(t, time.UTC, ev.Time.Location())
				assert.Equal(t, event.Event{
					Time:     tt.wantTime,
					Source:   event.SourceDpkg,
					Host:     "host",
					Unit:     "dpkg",
					Priority: event.Info,
					Msg:      tt.wantMsg,
				}, ev)
				assert.NoError(t, ev.Validate())
			})
		}
	})

	t.Run("nil location falls back to time.Local and converts to UTC", func(t *testing.T) {
		ev, err := dpkg.ParseLine([]byte("2026-10-08 09:05:42 startup packages configure"), "host", nil)
		require.NoError(t, err)
		assert.Equal(t, time.UTC, ev.Time.Location())

		want, err := time.ParseInLocation("2006-01-02 15:04:05", "2026-10-08 09:05:42", time.Local)
		require.NoError(t, err)
		assert.Equal(t, want.UTC(), ev.Time)
	})

	t.Run("sanitizes non-UTF-8 bytes in message payload", func(t *testing.T) {
		raw := append([]byte("2026-10-08 09:05:42 status installed pkg-"), 0xff, 0xfe)
		ev, err := dpkg.ParseLine(raw, "host", time.UTC)
		require.NoError(t, err)
		assert.True(t, utf8.ValidString(ev.Msg))
		assert.Equal(t, "status installed pkg-\uFFFD", ev.Msg)
	})

	t.Run("rejects malformed lines and invalid timestamps", func(t *testing.T) {
		cases := []struct {
			name    string
			line    string
			wantErr error
		}{
			{name: "empty line", line: "", wantErr: dpkg.ErrMalformedLine},
			{name: "whitespace-only line", line: "   \t  ", wantErr: dpkg.ErrMalformedLine},
			{name: "too short", line: "2026-10-08", wantErr: dpkg.ErrMalformedLine},
			{name: "timestamp only without message", line: "2026-10-08 09:05:42", wantErr: dpkg.ErrMalformedLine},
			{name: "timestamp with only trailing spaces", line: "2026-10-08 09:05:42    ", wantErr: dpkg.ErrMalformedLine},
			{name: "non-space separator after timestamp", line: "2026-10-08 09:05:42\tupgrade foo", wantErr: dpkg.ErrMalformedLine},
			{name: "missing space after timestamp", line: "2026-10-08 09:05:42upgrade foo", wantErr: dpkg.ErrMalformedLine},
			{name: "invalid calendar date", line: "2026-13-45 09:05:42 upgrade foo", wantErr: dpkg.ErrInvalidTimestamp},
			{name: "non-leap year Feb 29", line: "2026-02-29 10:00:00 upgrade foo", wantErr: dpkg.ErrInvalidTimestamp},
			{name: "non-numeric timestamp", line: "abcd-ef-gh ij:kl:mn upgrade foo", wantErr: dpkg.ErrInvalidTimestamp},
			{name: "non-UTF-8 byte inside timestamp", line: "2026-10-\xff8 09:05:42 upgrade foo", wantErr: dpkg.ErrInvalidTimestamp},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := dpkg.ParseLine([]byte(tc.line), "host", time.UTC)
				assert.ErrorIs(t, err, tc.wantErr)
			})
		}
	})
}

func TestParseStream(t *testing.T) {
	t.Run("handles empty and blank streams cleanly", func(t *testing.T) {
		for _, input := range []string{"", "\n  \n\r\n"} {
			got, err := collectStream(context.Background(), strings.NewReader(input), "host", time.UTC, nil)
			require.NoError(t, err)
			assert.Empty(t, got)
		}
	})

	t.Run("skips blank and malformed lines, reports sanitized errors, and emits valid lines", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteString("2026-10-08 09:05:42 startup archives unpack\r\n\n")
		buf.Write([]byte("corrupt "))
		buf.Write([]byte{0xff, 0xfe})
		buf.WriteString("\n2026-99-99 09:05:42 bad date\n")
		buf.WriteString("2026-10-08 09:05:48 status installed sudo:amd64 1.9.17p2-1ubuntu3.2")

		type badLine struct {
			num int
			raw string
			err error
		}
		var bad []badLine

		got, err := collectStream(
			context.Background(),
			&buf,
			"host",
			mustLoadLocation(t, "America/Sao_Paulo"),
			func(lineNum int, raw string, err error) {
				bad = append(bad, badLine{num: lineNum, raw: raw, err: err})
			},
		)
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, time.Date(2026, 10, 8, 12, 5, 42, 0, time.UTC), got[0].Time)
		assert.Equal(t, "status installed sudo:amd64 1.9.17p2-1ubuntu3.2", got[1].Msg)

		require.Len(t, bad, 2)
		assert.Equal(t, 3, bad[0].num)
		assert.True(t, utf8.ValidString(bad[0].raw))
		assert.ErrorIs(t, bad[0].err, dpkg.ErrMalformedLine)
		assert.Equal(t, 4, bad[1].num)
		assert.ErrorIs(t, bad[1].err, dpkg.ErrInvalidTimestamp)
	})

	t.Run("handles lines larger than 64KB, all-malformed streams, and nil onErr", func(t *testing.T) {
		bigPayload := "configure " + strings.Repeat("a", 100*1024)
		got, err := collectStream(context.Background(), strings.NewReader("2026-10-08 09:05:42 "+bigPayload+"\n"), "host", time.UTC, nil)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, bigPayload, got[0].Msg)

		badCount := 0
		got, err = collectStream(context.Background(), strings.NewReader("bad1\nbad2\n"), "host", time.UTC, func(int, string, error) { badCount++ })
		require.NoError(t, err)
		assert.Empty(t, got)
		assert.Equal(t, 2, badCount)

		got, err = collectStream(context.Background(), strings.NewReader("bad\n2026-10-08 09:05:42 startup archives unpack\n"), "host", time.UTC, nil)
		require.NoError(t, err)
		assert.Len(t, got, 1)
	})

	t.Run("returns ErrNilEmit, propagates emit/reader errors, and respects context cancellation", func(t *testing.T) {
		lines := "2026-10-08 09:05:42 startup archives unpack\n2026-10-08 09:05:43 startup packages configure\n"

		assert.ErrorIs(t, dpkg.ParseStream(context.Background(), strings.NewReader(""), "host", time.UTC, nil, nil), dpkg.ErrNilEmit)

		ioErr := errors.New("read failed")
		assert.ErrorIs(t, dpkg.ParseStream(context.Background(), errReader{err: ioErr}, "host", time.UTC, discardEmit, nil), ioErr)

		preCanceled, preCancel := context.WithCancel(context.Background())
		preCancel()
		got, err := collectStream(preCanceled, strings.NewReader(lines), "host", time.UTC, nil)
		assert.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, got)

		sentinel := errors.New("downstream error")
		seen := 0
		err = dpkg.ParseStream(context.Background(), strings.NewReader(lines), "host", time.UTC, func(event.Event) error {
			seen++
			return sentinel
		}, nil)
		assert.ErrorIs(t, err, sentinel)
		assert.Equal(t, 1, seen)

		ctx, cancel := context.WithCancel(context.Background())
		seen = 0
		err = dpkg.ParseStream(ctx, strings.NewReader(lines), "host", time.UTC, func(event.Event) error {
			seen++
			cancel()
			return nil
		}, nil)
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, seen)
	})

	t.Run("parses all 200 real lines from testdata/dpkg.log into valid canonical JSONL", func(t *testing.T) {
		f, err := os.Open(filepath.Join("..", "..", "testdata", "dpkg.log"))
		require.NoError(t, err)
		defer func() { _ = f.Close() }()

		var out bytes.Buffer
		var count, parseErrs int
		err = dpkg.ParseStream(
			context.Background(),
			f,
			"host",
			mustLoadLocation(t, "America/Sao_Paulo"),
			func(ev event.Event) error {
				count++
				assert.Equal(t, event.SourceDpkg, ev.Source)
				assert.Equal(t, time.UTC, ev.Time.Location())
				assert.Empty(t, ev.Cursor)
				return event.WriteJSONL(&out, ev)
			},
			func(int, string, error) { parseErrs++ },
		)
		require.NoError(t, err)
		assert.Equal(t, 200, count)
		assert.Equal(t, 0, parseErrs)
		assert.Equal(t, 200, bytes.Count(out.Bytes(), []byte("\n")))
		assert.Contains(t, out.String(), "<none>")
	})
}

func TestProducerProduce(t *testing.T) {
	t.Run("reads rotated .log.2.gz, .log.1, and .log chronologically across month rollover", func(t *testing.T) {
		base := filepath.Join(t.TempDir(), "dpkg.log")
		writeGzipFile(t, base+".2.gz", "2026-08-31 23:30:00 install oldpkg:amd64 <none> 1.0\n")
		writePlainFile(t, base+".1", "2026-09-30 23:45:00 upgrade midpkg:amd64 1.0 1.1\nmalformed-line\n")
		writePlainFile(t, base, "2026-10-01 00:15:00 status installed newpkg:amd64 2.0\n")

		var parseErrs int
		p := dpkg.NewProducer(dpkg.Options{
			Path:     base,
			Host:     "ubuntu-host",
			Location: mustLoadLocation(t, "America/Sao_Paulo"),
			OnParseErr: func(lineNum int, _ string, err error) {
				parseErrs++
				assert.Equal(t, 2, lineNum)
				assert.ErrorIs(t, err, dpkg.ErrMalformedLine)
			},
		})

		got, err := collectEvents(context.Background(), p)
		require.NoError(t, err)
		assert.Equal(t, 1, parseErrs)
		require.Len(t, got, 3)

		assert.Equal(t, time.Date(2026, 9, 1, 2, 30, 0, 0, time.UTC), got[0].Time)
		assert.Equal(t, "install oldpkg:amd64 <none> 1.0", got[0].Msg)
		assert.Equal(t, time.Date(2026, 10, 1, 2, 45, 0, 0, time.UTC), got[1].Time)
		assert.Equal(t, "upgrade midpkg:amd64 1.0 1.1", got[1].Msg)
		assert.Equal(t, time.Date(2026, 10, 1, 3, 15, 0, 0, time.UTC), got[2].Time)
		assert.Equal(t, "status installed newpkg:amd64 2.0", got[2].Msg)
		assert.Equal(t, "ubuntu-host", got[0].Host)
	})

	t.Run("defaults Host to OS hostname when omitted", func(t *testing.T) {
		base := filepath.Join(t.TempDir(), "dpkg.log")
		writePlainFile(t, base, "2026-10-08 09:05:42 startup archives unpack\n")

		got, err := collectEvents(context.Background(), dpkg.NewProducer(dpkg.Options{Path: base, Location: time.UTC}))
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.NotEmpty(t, got[0].Host)
	})

	t.Run("supports explicit .gz path and empty files mixed in rotation", func(t *testing.T) {
		dir := t.TempDir()
		gzOnly := filepath.Join(dir, "single.log.1.gz")
		writeGzipFile(t, gzOnly, "2026-10-08 09:05:42 startup archives unpack\n")

		got, err := collectEvents(context.Background(), dpkg.NewProducer(dpkg.Options{Path: gzOnly, Host: "host", Location: time.UTC}))
		require.NoError(t, err)
		require.Len(t, got, 1)

		mixed := filepath.Join(dir, "mixed.log")
		writeGzipFile(t, mixed+".2.gz", "")
		writePlainFile(t, mixed+".1", "2026-10-08 09:05:42 startup packages configure\n")
		writePlainFile(t, mixed, "")

		got, err = collectEvents(context.Background(), dpkg.NewProducer(dpkg.Options{Path: mixed, Host: "host", Location: time.UTC}))
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "startup packages configure", got[0].Msg)
	})

	t.Run("rejects invalid preconditions and corrupt files", func(t *testing.T) {
		dir := t.TempDir()
		corruptBase := filepath.Join(dir, "corrupt.log")
		writePlainFile(t, corruptBase+".1.gz", "not-gzip")

		preCanceled, preCancel := context.WithCancel(context.Background())
		preCancel()

		cases := []struct {
			name    string
			ctx     context.Context
			path    string
			emit    func(event.Event) error
			wantErr error
		}{
			{name: "nil emit", ctx: context.Background(), path: filepath.Join(dir, "dpkg.log"), emit: nil, wantErr: dpkg.ErrNilEmit},
			{name: "whitespace path", ctx: context.Background(), path: "   ", emit: discardEmit, wantErr: os.ErrInvalid},
			{name: "missing file", ctx: context.Background(), path: filepath.Join(dir, "missing.log"), emit: discardEmit, wantErr: os.ErrNotExist},
			{name: "already canceled context", ctx: preCanceled, path: corruptBase, emit: discardEmit, wantErr: context.Canceled},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := dpkg.NewProducer(dpkg.Options{Path: tc.path}).Produce(tc.ctx, tc.emit)
				assert.ErrorIs(t, err, tc.wantErr)
			})
		}

		assert.Error(t, dpkg.NewProducer(dpkg.Options{Path: corruptBase}).Produce(context.Background(), discardEmit))
	})

	t.Run("stops across rotated files on emit error or mid-stream context cancellation", func(t *testing.T) {
		rotBase := filepath.Join(t.TempDir(), "rot.log")
		writePlainFile(t, rotBase+".1", "2026-10-07 10:00:00 startup archives unpack\n")
		writePlainFile(t, rotBase, "2026-10-08 10:00:00 startup packages configure\n")

		sentinel := errors.New("stop")
		seen := 0
		err := dpkg.NewProducer(dpkg.Options{Path: rotBase, Location: time.UTC}).Produce(context.Background(), func(event.Event) error {
			seen++
			return sentinel
		})
		assert.ErrorIs(t, err, sentinel)
		assert.Equal(t, 1, seen)

		midCtx, midCancel := context.WithCancel(context.Background())
		seen = 0
		err = dpkg.NewProducer(dpkg.Options{Path: rotBase, Location: time.UTC}).Produce(midCtx, func(event.Event) error {
			seen++
			midCancel()
			return nil
		})
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, seen)
	})

	t.Run("supports concurrent reusable Produce calls without data races", func(t *testing.T) {
		base := filepath.Join(t.TempDir(), "dpkg.log")
		writePlainFile(t, base, "2026-10-08 09:05:42 startup archives unpack\n")
		p := dpkg.NewProducer(dpkg.Options{Path: base, Host: "host", Location: time.UTC})

		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got, err := collectEvents(context.Background(), p)
				assert.NoError(t, err)
				assert.Len(t, got, 1)
			}()
		}
		wg.Wait()
	})
}

func BenchmarkParseLine(b *testing.B) {
	line := []byte("2026-10-08 09:05:48 upgrade sudo:amd64 1.9.17p2-1ubuntu3.1 1.9.17p2-1ubuntu3.2")
	loc := time.FixedZone("BRT", -3*60*60)

	b.ReportAllocs()
	for b.Loop() {
		if _, err := dpkg.ParseLine(line, "host", loc); err != nil {
			b.Fatal(err)
		}
	}
}
