package journald_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/journald"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func discardEmit(event.Event) error { return nil }

func collectEvents(ctx context.Context, p *journald.Producer) ([]event.Event, error) {
	var events []event.Event
	err := p.Produce(ctx, func(ev event.Event) error {
		events = append(events, ev)
		return nil
	})
	return events, err
}

func writeFakeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-journalctl")
	script := "#!/bin/sh\nset -eu\n" + body + "\n"
	// #nosec G306 -- test helper script must be executable by the current user.
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	return path
}

func TestOptionsArgs(t *testing.T) {
	t.Run("default options build --no-pager -o json", func(t *testing.T) {
		assert.Equal(t, []string{"--no-pager", "-o", "json"}, (journald.Options{}).Args())
	})

	t.Run("includes optional flags in deterministic order without aliasing ExtraArgs", func(t *testing.T) {
		opts := journald.Options{
			Since:       "2026-10-09 00:00:00",
			Until:       "2026-10-10 00:00:00",
			AfterCursor: "s=abc;i=1",
			Follow:      true,
			ExtraArgs:   []string{"--user", "-u", "app.service"},
		}

		got := opts.Args()
		assert.Equal(t, []string{
			"--no-pager", "-o", "json",
			"--since", "2026-10-09 00:00:00",
			"--until", "2026-10-10 00:00:00",
			"--after-cursor", "s=abc;i=1",
			"-f",
			"--user", "-u", "app.service",
		}, got)

		got[len(got)-1] = "mutated"
		assert.Equal(t, "app.service", opts.ExtraArgs[2])
	})
}

func TestProducerProduce(t *testing.T) {
	t.Run("streams normalized events and forwards configured flags without aliasing ExtraArgs", func(t *testing.T) {
		argsFile := filepath.Join(t.TempDir(), "args.txt")
		bin := writeFakeScript(t, `
printf '%s\n' "$@" > "`+argsFile+`"
printf '%s\n' '{"__REALTIME_TIMESTAMP":"1791635998858499","_HOSTNAME":"host","_SYSTEMD_UNIT":"snapd.service","PRIORITY":"6","MESSAGE":"ready","__CURSOR":"c1"}'
printf '%s\n' '{"__REALTIME_TIMESTAMP":"1791635999000000","_HOSTNAME":"host","SYSLOG_IDENTIFIER":"kernel","PRIORITY":"4","MESSAGE":[65,66],"__CURSOR":"c2"}'
`)

		extra := []string{"--user"}
		p := journald.NewProducer(journald.Options{
			Binary:      bin,
			Since:       "yesterday",
			Until:       "today",
			AfterCursor: "c0",
			ExtraArgs:   extra,
		})
		extra[0] = "--mutated-after-construction"

		events, err := collectEvents(context.Background(), p)
		require.NoError(t, err)
		require.Len(t, events, 2)
		assert.Equal(t, "ready", events[0].Msg)
		assert.Equal(t, "c1", events[0].Cursor)
		assert.Equal(t, "AB", events[1].Msg)
		assert.Equal(t, "kernel", events[1].Unit)

		// #nosec G304 -- reading temp file created by this test.
		rawArgs, err := os.ReadFile(argsFile)
		require.NoError(t, err)
		assert.Equal(t,
			"--no-pager\n-o\njson\n--since\nyesterday\n--until\ntoday\n--after-cursor\nc0\n--user\n",
			string(rawArgs),
		)
	})

	t.Run("handles empty stdout with zero exit code cleanly", func(t *testing.T) {
		p := journald.NewProducer(journald.Options{Binary: writeFakeScript(t, `exit 0`)})
		events, err := collectEvents(context.Background(), p)
		require.NoError(t, err)
		assert.Empty(t, events)
	})

	t.Run("streams all 500 real anonymized records from testdata/journald.jsonl through subprocess", func(t *testing.T) {
		samplePath, err := filepath.Abs(filepath.Join("..", "..", "testdata", "journald.jsonl"))
		require.NoError(t, err)

		p := journald.NewProducer(journald.Options{Binary: writeFakeScript(t, `cat "`+samplePath+`"`)})

		count := 0
		err = p.Produce(context.Background(), func(ev event.Event) error {
			count++
			return ev.Validate()
		})
		require.NoError(t, err)
		assert.Equal(t, 500, count)
	})

	t.Run("reports malformed lines via OnParseErr without failing stream", func(t *testing.T) {
		bin := writeFakeScript(t, `
printf '%s\n' '{broken'
printf '%s\n' '{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"valid"}'
`)

		var parseErrs int
		p := journald.NewProducer(journald.Options{
			Binary: bin,
			OnParseErr: func(lineNum int, _ string, err error) {
				parseErrs++
				assert.Equal(t, 1, lineNum)
				assert.ErrorIs(t, err, journald.ErrMalformedJSON)
			},
		})

		got, err := collectEvents(context.Background(), p)
		require.NoError(t, err)
		assert.Equal(t, 1, parseErrs)
		require.Len(t, got, 1)
		assert.Equal(t, "valid", got[0].Msg)
	})

	t.Run("tolerates large stderr without deadlock and caps retained stderr on failure", func(t *testing.T) {
		bigStderr := `awk 'BEGIN { for (i=0; i<2048; i++) print "warning-padding-line-0123456789abcdef0123456789abcdef0123456789" }' >&2`

		okP := journald.NewProducer(journald.Options{
			Binary: writeFakeScript(t, bigStderr+"\n"+`printf '%s\n' '{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"after-big-stderr"}'`),
		})
		got, err := collectEvents(context.Background(), okP)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "after-big-stderr", got[0].Msg)

		failP := journald.NewProducer(journald.Options{Binary: writeFakeScript(t, bigStderr+"\nexit 1")})
		err = failP.Produce(context.Background(), discardEmit)
		require.ErrorIs(t, err, journald.ErrCommandFailed)
		assert.LessOrEqual(t, len(err.Error()), 70*1024)
	})

	t.Run("rejects invalid preconditions and unstartable binaries", func(t *testing.T) {
		nonExec := filepath.Join(t.TempDir(), "not-exec")
		require.NoError(t, os.WriteFile(nonExec, []byte("#!/bin/sh\nexit 0\n"), 0o600))

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		cases := []struct {
			name    string
			ctx     context.Context
			binary  string
			emit    func(event.Event) error
			wantErr error
		}{
			{
				name:    "nil emit",
				ctx:     context.Background(),
				binary:  "/does/not/exist",
				emit:    nil,
				wantErr: journald.ErrNilEmit,
			},
			{
				name:    "already canceled context",
				ctx:     canceledCtx,
				binary:  "/does/not/exist",
				emit:    discardEmit,
				wantErr: context.Canceled,
			},
			{
				name:    "nonexistent binary",
				ctx:     context.Background(),
				binary:  filepath.Join(t.TempDir(), "nonexistent-journalctl"),
				emit:    discardEmit,
				wantErr: os.ErrNotExist,
			},
			{
				name:    "non-executable binary",
				ctx:     context.Background(),
				binary:  nonExec,
				emit:    discardEmit,
				wantErr: os.ErrPermission,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := journald.NewProducer(journald.Options{Binary: tc.binary}).Produce(tc.ctx, tc.emit)
				assert.ErrorIs(t, err, tc.wantErr)
			})
		}
	})

	t.Run("formats ErrCommandFailed from exit status and sanitized stderr", func(t *testing.T) {
		cases := []struct {
			name        string
			script      string
			wantExact   string
			wantContain string
			wantEvents  int
		}{
			{
				name:        "stderr message included",
				script:      `echo "Failed to seek to cursor: Invalid argument" >&2; exit 1`,
				wantContain: "Failed to seek to cursor",
			},
			{
				name:      "empty stderr",
				script:    `exit 2`,
				wantExact: "journalctl command failed: exit status 2",
			},
			{
				name:      "whitespace-only stderr ignored",
				script:    `printf '   \n\t\n' >&2; exit 2`,
				wantExact: "journalctl command failed: exit status 2",
			},
			{
				name:        "non-UTF-8 stderr sanitized",
				script:      `printf 'err \377\376 detail\n' >&2; exit 1`,
				wantContain: "\uFFFD",
			},
			{
				name: "valid events emitted before crash",
				script: `
printf '%s\n' '{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"before-crash"}'
echo "journal corrupted" >&2
exit 1`,
				wantContain: "journal corrupted",
				wantEvents:  1,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := journald.NewProducer(journald.Options{Binary: writeFakeScript(t, tc.script)})
				got, err := collectEvents(context.Background(), p)
				require.ErrorIs(t, err, journald.ErrCommandFailed)
				assert.True(t, utf8.ValidString(err.Error()))
				assert.Len(t, got, tc.wantEvents)
				if tc.wantExact != "" {
					assert.Equal(t, tc.wantExact, err.Error())
				}
				if tc.wantContain != "" {
					assert.Contains(t, err.Error(), tc.wantContain)
				}
			})
		}
	})

	t.Run("stops and reaps child process cleanly on emit error or context cancellation", func(t *testing.T) {
		t.Run("emit error mid-stream", func(t *testing.T) {
			bin := writeFakeScript(t, `printf '%s\n' '{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"first"}'; sleep 30`)
			sentinel := errors.New("consumer stopped")

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			err := journald.NewProducer(journald.Options{Binary: bin, Follow: true}).Produce(ctx, func(event.Event) error {
				return sentinel
			})
			assert.ErrorIs(t, err, sentinel)
		})

		t.Run("context cancel mid-stream", func(t *testing.T) {
			bin := writeFakeScript(t, `printf '%s\n' '{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"first"}'; sleep 30`)
			ctx, cancel := context.WithCancel(context.Background())

			seen := 0
			err := journald.NewProducer(journald.Options{Binary: bin, Follow: true}).Produce(ctx, func(event.Event) error {
				seen++
				cancel()
				return nil
			})
			assert.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, 1, seen)
		})

		t.Run("timeout while blocked before first line", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()

			p := journald.NewProducer(journald.Options{Binary: writeFakeScript(t, `sleep 30`), Follow: true})
			err := p.Produce(ctx, discardEmit)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("subprocess ignoring SIGTERM exits via WaitDelay without hanging", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()

			p := journald.NewProducer(journald.Options{Binary: writeFakeScript(t, `trap '' TERM; sleep 30`), Follow: true})
			start := time.Now()
			err := p.Produce(ctx, discardEmit)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Less(t, time.Since(start), 3*time.Second)
		})
	})

	t.Run("supports concurrent reusable Produce calls without data races", func(t *testing.T) {
		p := journald.NewProducer(journald.Options{
			Binary: writeFakeScript(t, `printf '%s\n' '{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"ok"}'`),
		})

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
