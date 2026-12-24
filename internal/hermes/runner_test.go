package hermes_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/hermes"
)

func writeFakeHermes(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-hermes-pipe")
	script := "#!/bin/sh\nset -eu\n" + body + "\n"
	// #nosec G306 -- test helper script must be executable by the current user.
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	return path
}

func noopFeed(context.Context, io.Writer) error { return nil }

func TestOptionsArgs(t *testing.T) {
	extra := []string{"-v"}
	opts := hermes.Options{
		ConfigPath: "configs/resumo.yaml",
		ExtraArgs:  extra,
	}
	got := opts.Args()
	assert.Equal(t, []string{"run", "-c", "configs/resumo.yaml", "--stats", "-v"}, got)

	got[len(got)-1] = "--mutated"
	assert.Equal(t, "-v", opts.ExtraArgs[0])
}

func TestRunnerPreconditions(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name    string
		ctx     context.Context
		opts    hermes.Options
		feed    func(context.Context, io.Writer) error
		wantErr error
	}{
		{
			name:    "missing config path",
			ctx:     context.Background(),
			opts:    hermes.Options{},
			feed:    noopFeed,
			wantErr: hermes.ErrMissingConfig,
		},
		{
			name:    "nil feed callback",
			ctx:     context.Background(),
			opts:    hermes.Options{ConfigPath: "resumo.yaml"},
			feed:    nil,
			wantErr: hermes.ErrNilFeed,
		},
		{
			name:    "canceled context",
			ctx:     canceledCtx,
			opts:    hermes.Options{ConfigPath: "resumo.yaml"},
			feed:    noopFeed,
			wantErr: context.Canceled,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := hermes.NewRunner(tc.opts)
			_, err := r.Run(tc.ctx, tc.feed)
			require.ErrorIs(t, err, tc.wantErr)
		})
	}
}

func TestRunnerSuccessExitZero(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	stdinFile := filepath.Join(dir, "stdin.jsonl")

	bin := writeFakeHermes(t, `
printf '%s\n' "$@" > "`+argsFile+`"
cat > "`+stdinFile+`"
printf '%s\n' '{"count":3,"host":"ubuntu","source":"journald","time":"2026-10-08T12:00:00Z","triage.decision":"human_review","triage.rule":"service_failure","unit":"foo.service"}'
printf '%s\n' '{"summary":{"read":3,"emitted":1,"dropped":2,"errored":0,"generated":0,"elapsed_ms":2.5,"events_per_sec":1200,"buffer":64,"workers":1,"gomaxprocs":8}}' >&2
`)

	extra := []string{"-v"}
	r := hermes.NewRunner(hermes.Options{
		Binary:     bin,
		ConfigPath: "configs/resumo.yaml",
		ExtraArgs:  extra,
	})
	extra[0] = "--mutated-after-new"

	ev := event.Event{
		Time:     time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC),
		Source:   event.SourceJournald,
		Host:     "ubuntu",
		Unit:     "foo.service",
		Priority: event.Err,
		Msg:      "failed with result 'exit-code'",
	}

	res, err := r.Run(context.Background(), func(_ context.Context, w io.Writer) error {
		return event.WriteJSONL(w, ev)
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	require.True(t, res.HasSummary)
	assert.Equal(t, int64(3), res.Summary.Read)
	assert.Equal(t, int64(1), res.Summary.Emitted)
	assert.True(t, res.Summary.HasStats())
	require.Len(t, res.Records, 1)
	assert.Equal(t, "service_failure", res.Records[0].TriageRule)
	assert.Equal(t, int64(3), res.Records[0].Count)

	// #nosec G304 -- reading temp files created by this test.
	rawArgs, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Equal(t, "run\n-c\nconfigs/resumo.yaml\n--stats\n-v\n", string(rawArgs))

	// #nosec G304 -- reading temp files created by this test.
	rawStdin, err := os.ReadFile(stdinFile)
	require.NoError(t, err)
	assert.Contains(t, string(rawStdin), `"unit":"foo.service"`)
}

func TestRunnerExitOneContinuesNormally(t *testing.T) {
	bin := writeFakeHermes(t, `
cat > /dev/null
printf '%s\n' '{"count":1,"host":"ubuntu","source":"apt","time":"2026-10-08T13:00:00Z","triage.decision":"human_review","triage.rule":"apt_transaction","unit":"apt"}'
printf '%s\n' '{"line":2,"stage":"parse","error":"invalid json","raw":"bad"}' >&2
printf '%s\n' '{"summary":{"read":2,"emitted":1,"dropped":0,"errored":1,"generated":0,"elapsed_ms":1.1,"events_per_sec":1818,"buffer":64,"workers":1,"gomaxprocs":4}}' >&2
exit 1
`)

	r := hermes.NewRunner(hermes.Options{
		Binary:     bin,
		ConfigPath: "configs/resumo.yaml",
	})

	res, err := r.Run(context.Background(), noopFeed)
	require.NoError(t, err)
	assert.Equal(t, 1, res.ExitCode)
	require.True(t, res.HasSummary)
	assert.Equal(t, int64(1), res.Summary.Errored)
	assert.Equal(t, int64(1), res.RejectedTotal)
	require.Len(t, res.Rejected, 1)
	assert.Equal(t, "parse", res.Rejected[0].Stage)
	require.Len(t, res.Records, 1)
	assert.Equal(t, "apt_transaction", res.Records[0].TriageRule)
}

func TestRunnerFatalExitCodes(t *testing.T) {
	tests := []struct {
		name     string
		code     int
		stderr   string
		wantErr  error
		wantText string
	}{
		{
			name:     "exit 2 invalid config",
			code:     2,
			stderr:   `config error: unknown field "foo"`,
			wantErr:  hermes.ErrConfigInvalid,
			wantText: `unknown field "foo"`,
		},
		{
			name:     "exit 3 fatal pipeline error with summary error",
			code:     3,
			stderr:   `{"summary":{"read":10,"emitted":0,"dropped":0,"errored":0,"generated":0,"error":"disk full"}}`,
			wantErr:  hermes.ErrPipelineFailed,
			wantText: "disk full",
		},
		{
			name:     "exit 130 interrupted",
			code:     130,
			stderr:   `{"summary":{"read":5,"emitted":2,"dropped":3,"errored":0,"generated":0,"stopped":"sigint"}}`,
			wantErr:  hermes.ErrInterrupted,
			wantText: "sigint",
		},
		{
			name:     "exit 42 unexpected",
			code:     42,
			stderr:   `unexpected crash`,
			wantErr:  hermes.ErrUnexpectedExit,
			wantText: "unexpected crash",
		},
		{
			name:    "exit 3 with empty stderr",
			code:    3,
			stderr:  ``,
			wantErr: hermes.ErrPipelineFailed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stderrCmd string
			if tc.stderr != "" {
				stderrCmd = fmt.Sprintf("printf '%%s\\n' '%s' >&2\n", tc.stderr)
			}
			bin := writeFakeHermes(t, fmt.Sprintf("cat > /dev/null\n%sexit %d\n", stderrCmd, tc.code))

			r := hermes.NewRunner(hermes.Options{Binary: bin, ConfigPath: "resumo.yaml"})
			res, err := r.Run(context.Background(), noopFeed)
			require.ErrorIs(t, err, tc.wantErr)
			if tc.wantText != "" {
				assert.ErrorContains(t, err, tc.wantText)
			}
			assert.Equal(t, tc.code, res.ExitCode)
		})
	}
}

func TestRunnerMissingSummaryFails(t *testing.T) {
	bin := writeFakeHermes(t, `
cat > /dev/null
printf '%s\n' '{"count":1,"source":"dpkg","time":"2026-10-08T12:00:00Z"}'
`)

	r := hermes.NewRunner(hermes.Options{Binary: bin, ConfigPath: "resumo.yaml"})
	_, err := r.Run(context.Background(), noopFeed)
	require.ErrorIs(t, err, hermes.ErrMissingSummary)
}

func TestRunnerConcurrentLargeStdoutStderrStdinNoDeadlock(t *testing.T) {
	// Writes >256KB to BOTH stdout and stderr concurrently while consuming >256KB from stdin.
	bin := writeFakeHermes(t, `
cat > /dev/null
pad=$(printf '%0200d' 0)
i=0
while [ "$i" -lt 1500 ]; do
  printf '{"count":1,"host":"h","msg":"%s","source":"journald","time":"2026-10-08T12:00:00Z"}\n' "$pad"
  printf '{"line":%d,"stage":"filter","error":"err-%s","raw":"x"}\n' "$i" "$pad" >&2
  i=$((i + 1))
done
printf '{"summary":{"read":1500,"emitted":1500,"dropped":0,"errored":1500,"generated":1500,"elapsed_ms":10,"events_per_sec":150000,"buffer":64,"workers":1,"gomaxprocs":4}}\n' >&2
exit 1
`)

	r := hermes.NewRunner(hermes.Options{
		Binary:        bin,
		ConfigPath:    "resumo.yaml",
		StderrOptions: hermes.StderrOptions{MaxRejected: 5},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	bigMsg := strings.Repeat("a", 512)
	res, err := r.Run(ctx, func(_ context.Context, w io.Writer) error {
		ev := event.Event{
			Time:     time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC),
			Source:   event.SourceJournald,
			Host:     "h",
			Unit:     "u",
			Priority: event.Info,
			Msg:      bigMsg,
		}
		for range 600 {
			if err := event.WriteJSONL(w, ev); err != nil {
				return err
			}
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res.ExitCode)
	assert.Len(t, res.Records, 1500)
	assert.Equal(t, int64(1500), res.RejectedTotal)
	assert.Len(t, res.Rejected, 5)
}

func TestRunnerEarlyExitTwoTakesPrecedenceOverBrokenPipe(t *testing.T) {
	bin := writeFakeHermes(t, `
printf '%s\n' 'invalid yaml syntax' >&2
exit 2
`)

	r := hermes.NewRunner(hermes.Options{Binary: bin, ConfigPath: "broken.yaml"})
	_, err := r.Run(context.Background(), func(ctx context.Context, w io.Writer) error {
		line := strings.Repeat("x", 4096) + "\n"
		for range 1000 {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if _, err := io.WriteString(w, line); err != nil {
				return err
			}
		}
		return nil
	})
	require.ErrorIs(t, err, hermes.ErrConfigInvalid)
	assert.ErrorContains(t, err, "invalid yaml syntax")
}

func TestRunnerFeedErrorPropagates(t *testing.T) {
	bin := writeFakeHermes(t, `
cat > /dev/null
printf '%s\n' '{"summary":{"read":0,"emitted":0,"dropped":0,"errored":0,"generated":0}}' >&2
`)

	feedBoom := errors.New("upstream producer failure")
	r := hermes.NewRunner(hermes.Options{Binary: bin, ConfigPath: "resumo.yaml"})
	_, err := r.Run(context.Background(), func(context.Context, io.Writer) error {
		return feedBoom
	})
	require.ErrorIs(t, err, feedBoom)
}

func TestRunnerInvalidStdoutRecordFails(t *testing.T) {
	bin := writeFakeHermes(t, `
cat > /dev/null
printf '\n'
printf '%s\n' 'not-valid-json'
printf '%s\n' '{"summary":{"read":1,"emitted":1,"dropped":0,"errored":0,"generated":0}}' >&2
`)

	r := hermes.NewRunner(hermes.Options{Binary: bin, ConfigPath: "resumo.yaml"})
	_, err := r.Run(context.Background(), noopFeed)
	require.ErrorIs(t, err, hermes.ErrInvalidRecord)
}

func TestRunnerMalformedStderrSummaryFails(t *testing.T) {
	bin := writeFakeHermes(t, `
cat > /dev/null
printf '%s\n' '{"summary":"broken"}' >&2
`)

	r := hermes.NewRunner(hermes.Options{Binary: bin, ConfigPath: "resumo.yaml"})
	_, err := r.Run(context.Background(), noopFeed)
	require.ErrorIs(t, err, hermes.ErrInvalidSummary)
}

func TestRunnerMissingBinaryFails(t *testing.T) {
	r := hermes.NewRunner(hermes.Options{
		Binary:     filepath.Join(t.TempDir(), "does-not-exist"),
		ConfigPath: "resumo.yaml",
	})
	_, err := r.Run(context.Background(), noopFeed)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestRunnerContextCancellationStopsSubprocess(t *testing.T) {
	bin := writeFakeHermes(t, `
sleep 30
`)

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	r := hermes.NewRunner(hermes.Options{Binary: bin, ConfigPath: "resumo.yaml"})
	_, err := r.Run(ctx, func(fctx context.Context, _ io.Writer) error {
		<-fctx.Done()
		return fctx.Err()
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
