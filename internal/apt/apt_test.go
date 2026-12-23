package apt_test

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

	"github.com/FranciscoHonorat/logpipe/internal/apt"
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
	err := apt.ParseStream(ctx, r, host, loc, func(ev event.Event) error {
		events = append(events, ev)
		return nil
	}, onErr)
	return events, err
}

func collectEvents(ctx context.Context, p *apt.Producer) ([]event.Event, error) {
	var events []event.Event
	err := p.Produce(ctx, func(ev event.Event) error {
		events = append(events, ev)
		return nil
	})
	return events, err
}

func toByteLines(lines ...string) [][]byte {
	out := make([][]byte, len(lines))
	for i, l := range lines {
		out[i] = []byte(l)
	}
	return out
}

func TestParseBlock(t *testing.T) {
	sp := mustLoadLocation(t, "America/Sao_Paulo")
	ny := mustLoadLocation(t, "America/New_York")

	t.Run("parses complete apt transaction blocks and converts local timestamps to UTC", func(t *testing.T) {
		tests := []struct {
			name     string
			lines    []string
			loc      *time.Location
			wantTime time.Time
			wantPrio event.PriorityLevel
			wantMsg  string
		}{
			{
				name: "double-space Start-Date in America/Sao_Paulo with install and requested-by",
				lines: []string{
					"Start-Date: 2026-10-06  19:25:45",
					"Commandline: apt-get install -y tofu",
					"Requested-By: user (1000)",
					"Install: tofu:amd64 (1.13.1)",
					"End-Date: 2026-10-06  19:25:46",
				},
				loc:      sp,
				wantTime: time.Date(2026, 10, 6, 22, 25, 45, 0, time.UTC),
				wantPrio: event.Info,
				wantMsg:  "cmd=apt-get install -y tofu; requested_by=user (1000); install=tofu:amd64 (1.13.1)",
			},
			{
				name: "single-space Start-Date in Asia/Tokyo crossing UTC day boundary",
				lines: []string{
					"Start-Date: 2026-10-08 02:15:00",
					"Commandline: /usr/bin/unattended-upgrade",
					"Upgrade: sudo:amd64 (1.9.17p2-1ubuntu3.1, 1.9.17p2-1ubuntu3.2)",
					"End-Date: 2026-10-08 02:15:03",
				},
				loc:      mustLoadLocation(t, "Asia/Tokyo"),
				wantTime: time.Date(2026, 10, 7, 17, 15, 0, 0, time.UTC),
				wantPrio: event.Info,
				wantMsg:  "cmd=/usr/bin/unattended-upgrade; upgrade=sudo:amd64 (1.9.17p2-1ubuntu3.1, 1.9.17p2-1ubuntu3.2)",
			},
			{
				name: "all package actions ordered deterministically in EDT summer DST",
				lines: []string{
					"Start-Date: 2026-07-15  10:00:00",
					"Purge: old:amd64 (1.0)",
					"Remove: rem:amd64 (1.0)",
					"Reinstall: re:amd64 (2.0)",
					"Downgrade: down:amd64 (2.0, 1.0)",
					"Upgrade: up:amd64 (1.0, 2.0)",
					"Install: inst:amd64 (1.0)",
					"Unknown-Key: ignored",
					"End-Date: 2026-07-15  10:00:10",
				},
				loc:      ny,
				wantTime: time.Date(2026, 7, 15, 14, 0, 0, 0, time.UTC),
				wantPrio: event.Info,
				wantMsg:  "install=inst:amd64 (1.0); upgrade=up:amd64 (1.0, 2.0); downgrade=down:amd64 (2.0, 1.0); reinstall=re:amd64 (2.0); remove=rem:amd64 (1.0); purge=old:amd64 (1.0)",
			},
			{
				name: "Error field escalates priority to Err in EST winter",
				lines: []string{
					"Start-Date: 2026-01-15  10:00:00",
					"Commandline: apt upgrade -y",
					"Error: Sub-process /usr/bin/dpkg returned an error code (1)",
					"End-Date: 2026-01-15  10:00:05",
				},
				loc:      ny,
				wantTime: time.Date(2026, 1, 15, 15, 0, 0, 0, time.UTC),
				wantPrio: event.Err,
				wantMsg:  "cmd=apt upgrade -y; error=Sub-process /usr/bin/dpkg returned an error code (1)",
			},
			{
				name: "minimal block with only Start-Date uses fallback message",
				lines: []string{
					"Start-Date: 2026-10-08  06:00:00",
				},
				loc:      mustLoadLocation(t, "Asia/Kolkata"),
				wantTime: time.Date(2026, 10, 8, 0, 30, 0, 0, time.UTC),
				wantPrio: event.Info,
				wantMsg:  "apt transaction",
			},
			{
				name: "leap day and year rollover to UTC",
				lines: []string{
					"Start-Date: 2026-12-31  23:30:00",
					"Commandline: apt install tzdata",
					"End-Date: 2026-12-31  23:30:02",
				},
				loc:      sp,
				wantTime: time.Date(2027, 1, 1, 2, 30, 0, 0, time.UTC),
				wantPrio: event.Info,
				wantMsg:  "cmd=apt install tzdata",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				ev, err := apt.ParseBlock(toByteLines(tt.lines...), "host", tt.loc)
				require.NoError(t, err)
				assert.Equal(t, time.UTC, ev.Time.Location())
				assert.Equal(t, event.Event{
					Time:     tt.wantTime,
					Source:   event.SourceApt,
					Host:     "host",
					Unit:     "apt",
					Priority: tt.wantPrio,
					Msg:      tt.wantMsg,
				}, ev)
				assert.NoError(t, ev.Validate())
			})
		}
	})

	t.Run("nil location falls back to time.Local and sanitizes non-UTF-8 bytes", func(t *testing.T) {
		lines := [][]byte{
			[]byte("Start-Date: 2026-10-06  19:25:45"),
			append([]byte("Commandline: apt install pkg-"), 0xff, 0xfe),
		}

		ev, err := apt.ParseBlock(lines, "host", nil)
		require.NoError(t, err)
		assert.Equal(t, time.UTC, ev.Time.Location())
		assert.True(t, utf8.ValidString(ev.Msg))
		assert.Equal(t, "cmd=apt install pkg-\uFFFD", ev.Msg)

		want, err := time.ParseInLocation("2006-01-02 15:04:05", "2026-10-06 19:25:45", time.Local)
		require.NoError(t, err)
		assert.Equal(t, want.UTC(), ev.Time)
	})

	t.Run("rejects malformed blocks and invalid timestamps", func(t *testing.T) {
		cases := []struct {
			name    string
			lines   []string
			wantErr error
		}{
			{name: "empty block", lines: nil, wantErr: apt.ErrMalformedBlock},
			{name: "blank lines only", lines: []string{"", "   "}, wantErr: apt.ErrMalformedBlock},
			{name: "line missing colon separator", lines: []string{"Start-Date: 2026-10-06  19:25:45", "not-a-key-value-line"}, wantErr: apt.ErrMalformedBlock},
			{name: "missing Start-Date orphan block", lines: []string{"Upgrade: foo:amd64 (1.0, 2.0)", "End-Date: 2026-10-04  08:21:02"}, wantErr: apt.ErrMissingStartDate},
			{name: "empty Start-Date value", lines: []string{"Start-Date:   "}, wantErr: apt.ErrMissingStartDate},
			{name: "invalid Start-Date format", lines: []string{"Start-Date: not-a-date"}, wantErr: apt.ErrInvalidTimestamp},
			{name: "non-leap year Start-Date", lines: []string{"Start-Date: 2026-02-29  10:00:00"}, wantErr: apt.ErrInvalidTimestamp},
			{name: "invalid End-Date format", lines: []string{"Start-Date: 2026-10-06  19:25:45", "End-Date: bogus"}, wantErr: apt.ErrInvalidTimestamp},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := apt.ParseBlock(toByteLines(tc.lines...), "host", time.UTC)
				assert.ErrorIs(t, err, tc.wantErr)
			})
		}
	})
}

func TestParseStream(t *testing.T) {
	t.Run("handles empty and whitespace-only streams cleanly", func(t *testing.T) {
		for _, input := range []string{"", "\n  \n\r\n"} {
			got, err := collectStream(context.Background(), strings.NewReader(input), "host", time.UTC, nil)
			require.NoError(t, err)
			assert.Empty(t, got)
		}
	})

	t.Run("splits blocks on blank lines, End-Date, consecutive Start-Date without blank line, and EOF", func(t *testing.T) {
		input := strings.Join([]string{
			"Start-Date: 2026-10-06  10:00:00",
			"Commandline: apt install a",
			"End-Date: 2026-10-06  10:00:01",
			"Start-Date: 2026-10-06  10:01:00",
			"Commandline: apt install b",
			"Start-Date: 2026-10-06  10:02:00",
			"Commandline: apt install c",
		}, "\r\n")

		got, err := collectStream(context.Background(), strings.NewReader(input), "host", time.UTC, nil)
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Equal(t, "cmd=apt install a", got[0].Msg)
		assert.Equal(t, "cmd=apt install b", got[1].Msg)
		assert.Equal(t, "cmd=apt install c", got[2].Msg)
	})

	t.Run("reports orphan/malformed blocks with start line number and sanitized raw bytes without aborting", func(t *testing.T) {
		var buf bytes.Buffer
		buf.Write([]byte("Upgrade: orphan-"))
		buf.Write([]byte{0xff, 0xfe})
		buf.WriteString("\nEnd-Date: 2026-10-04  08:21:02\n\n")
		buf.WriteString("Start-Date: 2026-10-06  19:25:45\nCommandline: apt install curl\nEnd-Date: 2026-10-06  19:25:46\n\n")
		buf.WriteString("Start-Date: invalid\nEnd-Date: 2026-10-06  19:26:00\n")

		type badBlock struct {
			line int
			raw  string
			err  error
		}
		var bad []badBlock

		got, err := collectStream(context.Background(), &buf, "host", time.UTC, func(lineNum int, raw string, err error) {
			bad = append(bad, badBlock{line: lineNum, raw: raw, err: err})
		})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "cmd=apt install curl", got[0].Msg)

		require.Len(t, bad, 2)
		assert.Equal(t, 1, bad[0].line)
		assert.True(t, utf8.ValidString(bad[0].raw))
		assert.ErrorIs(t, bad[0].err, apt.ErrMissingStartDate)
		assert.Equal(t, 8, bad[1].line)
		assert.ErrorIs(t, bad[1].err, apt.ErrInvalidTimestamp)
	})

	t.Run("handles blocks with >64KB package lists and nil onErr", func(t *testing.T) {
		hugeInstall := "Install: " + strings.Repeat("pkg:amd64 (1.0), ", 5000) + "last:amd64 (1.0)"
		input := "bad orphan\n\nStart-Date: 2026-10-06  19:25:45\n" + hugeInstall + "\nEnd-Date: 2026-10-06  19:25:50\n"

		got, err := collectStream(context.Background(), strings.NewReader(input), "host", time.UTC, nil)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Greater(t, len(got[0].Msg), 64*1024)
	})

	t.Run("returns ErrNilEmit, propagates emit/reader errors, and respects context cancellation", func(t *testing.T) {
		twoBlocks := "Start-Date: 2026-10-06  10:00:00\nCommandline: a\nEnd-Date: 2026-10-06  10:00:01\n\n" +
			"Start-Date: 2026-10-06  10:01:00\nCommandline: b\nEnd-Date: 2026-10-06  10:01:01\n"

		assert.ErrorIs(t, apt.ParseStream(context.Background(), strings.NewReader(""), "host", time.UTC, nil, nil), apt.ErrNilEmit)

		ioErr := errors.New("read failed")
		assert.ErrorIs(t, apt.ParseStream(context.Background(), errReader{err: ioErr}, "host", time.UTC, discardEmit, nil), ioErr)

		preCanceled, preCancel := context.WithCancel(context.Background())
		preCancel()
		got, err := collectStream(preCanceled, strings.NewReader(twoBlocks), "host", time.UTC, nil)
		assert.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, got)

		sentinel := errors.New("downstream error")
		seen := 0
		err = apt.ParseStream(context.Background(), strings.NewReader(twoBlocks), "host", time.UTC, func(event.Event) error {
			seen++
			return sentinel
		}, nil)
		assert.ErrorIs(t, err, sentinel)
		assert.Equal(t, 1, seen)

		// Verify emit error when flushing consecutive Start-Date blocks without End-Date.
		consecutive := "Start-Date: 2026-10-06  10:00:00\nCommandline: first\nStart-Date: 2026-10-06  10:01:00\nCommandline: second\n"
		err = apt.ParseStream(context.Background(), strings.NewReader(consecutive), "host", time.UTC, func(event.Event) error {
			return sentinel
		}, nil)
		assert.ErrorIs(t, err, sentinel)

		// Also verify emit error on trailing block flushed at EOF.
		eofBlock := "Start-Date: 2026-10-06  10:00:00\nCommandline: eof-only"
		err = apt.ParseStream(context.Background(), strings.NewReader(eofBlock), "host", time.UTC, func(event.Event) error {
			return sentinel
		}, nil)
		assert.ErrorIs(t, err, sentinel)

		ctx, cancel := context.WithCancel(context.Background())
		seen = 0
		err = apt.ParseStream(ctx, strings.NewReader(twoBlocks), "host", time.UTC, func(event.Event) error {
			seen++
			cancel()
			return nil
		}, nil)
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, seen)
	})

	t.Run("parses real testdata/apt-history.log skipping orphan line 1 and emitting 19 canonical JSONL events", func(t *testing.T) {
		f, err := os.Open(filepath.Join("..", "..", "testdata", "apt-history.log"))
		require.NoError(t, err)
		defer func() { _ = f.Close() }()

		var out bytes.Buffer
		var count, parseErrs int
		err = apt.ParseStream(
			context.Background(),
			f,
			"host",
			mustLoadLocation(t, "America/Sao_Paulo"),
			func(ev event.Event) error {
				count++
				assert.Equal(t, event.SourceApt, ev.Source)
				assert.Equal(t, time.UTC, ev.Time.Location())
				assert.Empty(t, ev.Cursor)
				return event.WriteJSONL(&out, ev)
			},
			func(lineNum int, _ string, err error) {
				parseErrs++
				assert.Equal(t, 1, lineNum)
				assert.ErrorIs(t, err, apt.ErrMissingStartDate)
			},
		)
		require.NoError(t, err)
		assert.Equal(t, 1, parseErrs)
		assert.Equal(t, 19, count)
		assert.Equal(t, 19, bytes.Count(out.Bytes(), []byte("\n")))
	})
}

func TestProducerProduce(t *testing.T) {
	t.Run("reads rotated history.log.2.gz, .1, and current chronologically across month rollover", func(t *testing.T) {
		base := filepath.Join(t.TempDir(), "history.log")
		writeGzipFile(t, base+".2.gz", "Start-Date: 2026-08-31  23:30:00\nCommandline: apt install old\nEnd-Date: 2026-08-31  23:30:05\n")
		writePlainFile(t, base+".1", "Upgrade: orphan\nEnd-Date: 2026-09-01  00:00:01\n\nStart-Date: 2026-09-30  23:45:00\nCommandline: apt upgrade\nEnd-Date: 2026-09-30  23:45:10\n")
		writePlainFile(t, base, "Start-Date: 2026-10-01  00:15:00\nCommandline: apt remove stale\nEnd-Date: 2026-10-01  00:15:02\n")

		parseErrs := 0
		p := apt.NewProducer(apt.Options{
			Path:     base,
			Host:     "ubuntu-host",
			Location: mustLoadLocation(t, "America/Sao_Paulo"),
			OnParseErr: func(lineNum int, _ string, err error) {
				parseErrs++
				assert.Equal(t, 1, lineNum)
				assert.ErrorIs(t, err, apt.ErrMissingStartDate)
			},
		})

		got, err := collectEvents(context.Background(), p)
		require.NoError(t, err)
		assert.Equal(t, 1, parseErrs)
		require.Len(t, got, 3)

		assert.Equal(t, time.Date(2026, 9, 1, 2, 30, 0, 0, time.UTC), got[0].Time)
		assert.Equal(t, "cmd=apt install old", got[0].Msg)
		assert.Equal(t, time.Date(2026, 10, 1, 2, 45, 0, 0, time.UTC), got[1].Time)
		assert.Equal(t, "cmd=apt upgrade", got[1].Msg)
		assert.Equal(t, time.Date(2026, 10, 1, 3, 15, 0, 0, time.UTC), got[2].Time)
		assert.Equal(t, "cmd=apt remove stale", got[2].Msg)
		assert.Equal(t, "ubuntu-host", got[0].Host)
	})

	t.Run("defaults Host to OS hostname and supports explicit .gz path", func(t *testing.T) {
		gzOnly := filepath.Join(t.TempDir(), "history.log.1.gz")
		writeGzipFile(t, gzOnly, "Start-Date: 2026-10-08  09:00:00\nCommandline: apt install curl\nEnd-Date: 2026-10-08  09:00:01\n")

		got, err := collectEvents(context.Background(), apt.NewProducer(apt.Options{Path: gzOnly, Location: time.UTC}))
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.NotEmpty(t, got[0].Host)
	})

	t.Run("rejects invalid preconditions and corrupt files", func(t *testing.T) {
		dir := t.TempDir()
		corruptBase := filepath.Join(dir, "history.log")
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
			{name: "nil emit", ctx: context.Background(), path: filepath.Join(dir, "history.log"), emit: nil, wantErr: apt.ErrNilEmit},
			{name: "whitespace path", ctx: context.Background(), path: "   ", emit: discardEmit, wantErr: os.ErrInvalid},
			{name: "missing file", ctx: context.Background(), path: filepath.Join(dir, "missing.log"), emit: discardEmit, wantErr: os.ErrNotExist},
			{name: "already canceled context", ctx: preCanceled, path: corruptBase, emit: discardEmit, wantErr: context.Canceled},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assert.ErrorIs(t, apt.NewProducer(apt.Options{Path: tc.path}).Produce(tc.ctx, tc.emit), tc.wantErr)
			})
		}

		assert.Error(t, apt.NewProducer(apt.Options{Path: corruptBase}).Produce(context.Background(), discardEmit))
	})

	t.Run("stops across rotated files on emit error or mid-stream cancellation and supports concurrent calls", func(t *testing.T) {
		base := filepath.Join(t.TempDir(), "history.log")
		writePlainFile(t, base+".1", "Start-Date: 2026-10-07  10:00:00\nCommandline: one\nEnd-Date: 2026-10-07  10:00:01\n")
		writePlainFile(t, base, "Start-Date: 2026-10-08  10:00:00\nCommandline: two\nEnd-Date: 2026-10-08  10:00:01\n")

		p := apt.NewProducer(apt.Options{Path: base, Host: "host", Location: time.UTC})

		sentinel := errors.New("stop")
		seen := 0
		err := p.Produce(context.Background(), func(event.Event) error {
			seen++
			return sentinel
		})
		assert.ErrorIs(t, err, sentinel)
		assert.Equal(t, 1, seen)

		midCtx, midCancel := context.WithCancel(context.Background())
		seen = 0
		err = p.Produce(midCtx, func(event.Event) error {
			seen++
			midCancel()
			return nil
		})
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, seen)

		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got, err := collectEvents(context.Background(), p)
				assert.NoError(t, err)
				assert.Len(t, got, 2)
			}()
		}
		wg.Wait()
	})
}

func BenchmarkParseBlock(b *testing.B) {
	block := toByteLines(
		"Start-Date: 2026-10-06  19:25:45",
		"Commandline: apt-get install -y tofu",
		"Requested-By: user (1000)",
		"Install: tofu:amd64 (1.13.1)",
		"End-Date: 2026-10-06  19:25:46",
	)
	loc := time.FixedZone("BRT", -3*60*60)

	b.ReportAllocs()
	for b.Loop() {
		if _, err := apt.ParseBlock(block, "host", loc); err != nil {
			b.Fatal(err)
		}
	}
}
