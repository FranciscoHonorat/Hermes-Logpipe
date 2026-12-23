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
		opts := journald.Options{}
		assert.Equal(t, []string{"--no-pager", "-o", "json"}, opts.Args())
	})

	t.Run("includes optional time window, cursor, follow, and extra args in deterministic order", func(t *testing.T) {
		opts := journald.Options{
			Since:       "2026-10-09 00:00:00",
			Until:       "2026-10-10 00:00:00",
			AfterCursor: "s=abc;i=1",
			Follow:      true,
			ExtraArgs:   []string{"--user", "-u", "app.service"},
		}

		assert.Equal(t, []string{
			"--no-pager", "-o", "json",
			"--since", "2026-10-09 00:00:00",
			"--until", "2026-10-10 00:00:00",
			"--after-cursor", "s=abc;i=1",
			"-f",
			"--user", "-u", "app.service",
		}, opts.Args())

		got := opts.Args()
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

		var events []event.Event
		err := p.Produce(context.Background(), func(ev event.Event) error {
			events = append(events, ev)
			return nil
		})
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
		bin := writeFakeScript(t, `exit 0`)
		p := journald.NewProducer(journald.Options{Binary: bin})

		called := false
		err := p.Produce(context.Background(), func(event.Event) error {
			called = true
			return nil
		})
		require.NoError(t, err)
		assert.False(t, called)
	})

	t.Run("streams all 500 real anonymized records from testdata/journald.jsonl through subprocess", func(t *testing.T) {
		samplePath, err := filepath.Abs(filepath.Join("..", "..", "testdata", "journald.jsonl"))
		require.NoError(t, err)

		bin := writeFakeScript(t, `cat "`+samplePath+`"`)
		p := journald.NewProducer(journald.Options{Binary: bin})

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

		var got []event.Event
		err := p.Produce(context.Background(), func(ev event.Event) error {
			got = append(got, ev)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, 1, parseErrs)
		require.Len(t, got, 1)
		assert.Equal(t, "valid", got[0].Msg)
	})

	t.Run("tolerates non-fatal large stderr without deadlock and caps stderr on failure", func(t *testing.T) {
		bigStderr := `awk 'BEGIN { for (i=0; i<2048; i++) print "warning-padding-line-0123456789abcdef0123456789abcdef0123456789" }' >&2`

		okBin := writeFakeScript(t, bigStderr+"\n"+`printf '%s\n' '{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"after-big-stderr"}'`)
		var got []event.Event
		err := journald.NewProducer(journald.Options{Binary: okBin}).Produce(context.Background(), func(ev event.Event) error {
			got = append(got, ev)
			return nil
		})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "after-big-stderr", got[0].Msg)

		failBin := writeFakeScript(t, bigStderr+"\nexit 1")
		err = journald.NewProducer(journald.Options{Binary: failBin}).Produce(context.Background(), func(event.Event) error {
			return nil
		})
		require.ErrorIs(t, err, journald.ErrCommandFailed)
		assert.LessOrEqual(t, len(err.Error()), 70*1024)
	})

	t.Run("returns ErrNilEmit when emit callback is nil", func(t *testing.T) {
		p := journald.NewProducer(journald.Options{Binary: "/does/not/exist"})
		err := p.Produce(context.Background(), nil)
		assert.ErrorIs(t, err, journald.ErrNilEmit)
	})

	t.Run("returns context error immediately when context is already canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		p := journald.NewProducer(journald.Options{Binary: "/does/not/exist"})
		err := p.Produce(ctx, func(event.Event) error { return nil })
		assert.ErrorIs(t, err, context.Canceled)
	})

	t.Run("returns error when binary cannot be started", func(t *testing.T) {
		p := journald.NewProducer(journald.Options{
			Binary: filepath.Join(t.TempDir(), "nonexistent-journalctl"),
		})
		err := p.Produce(context.Background(), func(event.Event) error { return nil })
		assert.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("returns ErrCommandFailed with stderr details on non-zero exit", func(t *testing.T) {
		bin := writeFakeScript(t, `
echo "Failed to seek to cursor: Invalid argument" >&2
exit 1
`)
		p := journald.NewProducer(journald.Options{Binary: bin})
		err := p.Produce(context.Background(), func(event.Event) error { return nil })
		require.Error(t, err)
		assert.ErrorIs(t, err, journald.ErrCommandFailed)
		assert.Contains(t, err.Error(), "Failed to seek to cursor")
	})

	t.Run("returns ErrCommandFailed cleanly even when stderr is empty", func(t *testing.T) {
		bin := writeFakeScript(t, `exit 2`)
		p := journald.NewProducer(journald.Options{Binary: bin})
		err := p.Produce(context.Background(), func(event.Event) error { return nil })
		require.Error(t, err)
		assert.ErrorIs(t, err, journald.ErrCommandFailed)
	})

	t.Run("stops and reaps child process cleanly when emit returns error mid-stream", func(t *testing.T) {
		bin := writeFakeScript(t, `
printf '%s\n' '{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"first"}'
sleep 30
`)
		sentinel := errors.New("consumer stopped")
		p := journald.NewProducer(journald.Options{Binary: bin, Follow: true})

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err := p.Produce(ctx, func(event.Event) error {
			return sentinel
		})
		assert.ErrorIs(t, err, sentinel)
	})

	t.Run("cancels running subprocess cleanly on context cancellation mid-stream", func(t *testing.T) {
		bin := writeFakeScript(t, `
printf '%s\n' '{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"first"}'
sleep 30
`)
		ctx, cancel := context.WithCancel(context.Background())
		p := journald.NewProducer(journald.Options{Binary: bin, Follow: true})

		seen := 0
		err := p.Produce(ctx, func(event.Event) error {
			seen++
			cancel()
			return nil
		})
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, seen)
	})

	t.Run("cancels running subprocess cleanly while blocked before emitting any line", func(t *testing.T) {
		bin := writeFakeScript(t, `sleep 30`)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		p := journald.NewProducer(journald.Options{Binary: bin, Follow: true})
		err := p.Produce(ctx, func(event.Event) error { return nil })
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	})

	t.Run("returns error when binary is not executable", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "not-exec")
		require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o600))

		p := journald.NewProducer(journald.Options{Binary: path})
		err := p.Produce(context.Background(), func(event.Event) error { return nil })
		assert.ErrorIs(t, err, os.ErrPermission)
	})

	t.Run("emits earlier valid events and still returns ErrCommandFailed when subprocess later fails", func(t *testing.T) {
		bin := writeFakeScript(t, `
printf '%s\n' '{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"before-crash"}'
echo "journal corrupted" >&2
exit 1
`)
		p := journald.NewProducer(journald.Options{Binary: bin})

		var got []event.Event
		err := p.Produce(context.Background(), func(ev event.Event) error {
			got = append(got, ev)
			return nil
		})
		require.ErrorIs(t, err, journald.ErrCommandFailed)
		assert.Contains(t, err.Error(), "journal corrupted")
		require.Len(t, got, 1)
		assert.Equal(t, "before-crash", got[0].Msg)
	})

	t.Run("sanitizes non-UTF-8 stderr and ignores whitespace-only stderr on failure", func(t *testing.T) {
		nonUTF8Bin := writeFakeScript(t, `printf 'err \377\376 detail\n' >&2; exit 1`)
		err := journald.NewProducer(journald.Options{Binary: nonUTF8Bin}).Produce(context.Background(), func(event.Event) error {
			return nil
		})
		require.ErrorIs(t, err, journald.ErrCommandFailed)
		assert.True(t, utf8.ValidString(err.Error()))
		assert.Contains(t, err.Error(), "\uFFFD")

		wsBin := writeFakeScript(t, `printf '   \n\t\n' >&2; exit 2`)
		err = journald.NewProducer(journald.Options{Binary: wsBin}).Produce(context.Background(), func(event.Event) error {
			return nil
		})
		require.ErrorIs(t, err, journald.ErrCommandFailed)
		assert.Equal(t, "journalctl command failed: exit status 2", err.Error())
	})

	t.Run("does not hang when subprocess ignores SIGTERM", func(t *testing.T) {
		bin := writeFakeScript(t, `trap '' TERM; sleep 30`)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		p := journald.NewProducer(journald.Options{Binary: bin, Follow: true})
		start := time.Now()
		err := p.Produce(ctx, func(event.Event) error { return nil })
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Less(t, time.Since(start), 3*time.Second)
	})

	t.Run("supports concurrent reusable Produce calls without data races", func(t *testing.T) {
		bin := writeFakeScript(t, `printf '%s\n' '{"__REALTIME_TIMESTAMP":"1000","MESSAGE":"ok"}'`)
		p := journald.NewProducer(journald.Options{Binary: bin})

		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				count := 0
				err := p.Produce(context.Background(), func(event.Event) error {
					count++
					return nil
				})
				assert.NoError(t, err)
				assert.Equal(t, 1, count)
			}()
		}
		wg.Wait()
	})
}
