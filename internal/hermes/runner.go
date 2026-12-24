package hermes

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/FranciscoHonorat/logpipe/internal/logio"
)

const (
	defaultBinary      = "hermes-pipe"
	stdinBufferBytes   = 64 * 1024
	shutdownWaitDelay  = 500 * time.Millisecond
	maxDiagnosticLines = 3

	exitCodeRejected    = 1
	exitCodeConfigError = 2
	exitCodeFatalError  = 3
	exitCodeInterrupted = 130
)

var (
	// ErrMissingConfig indicates Options.ConfigPath was not provided.
	ErrMissingConfig = errors.New("hermes-pipe config path is required")
	// ErrNilFeed indicates a nil stdin feed callback was supplied to Run.
	ErrNilFeed = errors.New("feed callback is required")
	// ErrConfigInvalid indicates hermes-pipe exited with code 2 (invalid config or CLI arguments).
	ErrConfigInvalid = errors.New("hermes-pipe invalid configuration")
	// ErrPipelineFailed indicates hermes-pipe exited with code 3 (fatal pipeline or I/O failure).
	ErrPipelineFailed = errors.New("hermes-pipe pipeline failed")
	// ErrInterrupted indicates hermes-pipe exited with code 130 (interrupted by signal).
	ErrInterrupted = errors.New("hermes-pipe interrupted")
	// ErrUnexpectedExit indicates hermes-pipe exited with an unrecognized non-zero exit code.
	ErrUnexpectedExit = errors.New("hermes-pipe exited unexpectedly")
	// ErrMissingSummary indicates hermes-pipe exited 0 or 1 without emitting {"summary":{...}} on stderr.
	ErrMissingSummary = errors.New("hermes-pipe completed without emitting summary on stderr")
)

// Options configures how Runner invokes hermes-pipe.
type Options struct {
	Binary        string
	ConfigPath    string
	ExtraArgs     []string
	StderrOptions StderrOptions
}

// Args returns the deterministic CLI argument slice for invoking hermes-pipe with --stats.
func (o Options) Args() []string {
	args := make([]string, 0, 4+len(o.ExtraArgs))
	args = append(args, "run", "-c", o.ConfigPath, "--stats")
	return append(args, o.ExtraArgs...)
}

// Result holds the complete parsed output of a single hermes-pipe execution.
type Result struct {
	ExitCode      int
	Summary       Summary
	HasSummary    bool
	Records       []Record
	RejectedTotal int64
	Rejected      []RejectedRecord
	LogsTotal     int64
	Logs          []string
}

// Runner executes hermes-pipe as a subprocess with concurrent stdin/stdout/stderr handling.
type Runner struct {
	opts Options
}

// NewRunner constructs a Runner with a defensive copy of opts.
func NewRunner(opts Options) *Runner {
	opts.ExtraArgs = slices.Clone(opts.ExtraArgs)
	return &Runner{opts: opts}
}

type cmdPipes struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
}

// Run executes `hermes-pipe run -c <config> --stats`, feeding JSONL lines to stdin while
// draining stdout and stderr in separate goroutines to prevent pipe buffer deadlocks.
// Exit codes 0 and 1 succeed (1 indicates rejected events logged on stderr); codes 2, 3,
// 130, and other non-zero statuses return a descriptive wrapped sentinel error.
func (r *Runner) Run(ctx context.Context, feed func(ctx context.Context, w io.Writer) error) (Result, error) {
	if err := r.validateRun(ctx, feed); err != nil {
		return Result{}, err
	}

	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := r.buildCommand(cmdCtx)
	pipes, err := openPipes(cmd)
	if err != nil {
		return Result{}, err
	}
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("start %q: %w", cmd.Path, err)
	}

	var (
		ioWg      sync.WaitGroup
		records   []Record
		stderrCol = NewStderrCollector(r.opts.StderrOptions)
		feedErr   error
		stdoutErr error
		stderrErr error
	)

	ioWg.Go(func() {
		feedErr = feedStdin(cmdCtx, pipes.stdin, feed)
	})
	ioWg.Go(func() {
		if stdoutErr = readStdout(cmdCtx, pipes.stdout, &records); stdoutErr != nil {
			cancel()
		}
	})
	ioWg.Go(func() {
		if stderrErr = readStderr(cmdCtx, pipes.stderr, stderrCol); stderrErr != nil {
			cancel()
		}
	})

	ioWg.Wait()
	waitErr := cmd.Wait()

	res := buildResult(extractExitCode(waitErr), records, stderrCol)
	return res, resolveRunError(ctx, res, waitErr, feedErr, stdoutErr, stderrErr)
}

func (r *Runner) validateRun(ctx context.Context, feed func(context.Context, io.Writer) error) error {
	if strings.TrimSpace(r.opts.ConfigPath) == "" {
		return ErrMissingConfig
	}
	if feed == nil {
		return ErrNilFeed
	}
	return ctx.Err()
}

func (r *Runner) buildCommand(ctx context.Context) *exec.Cmd {
	binary := cmp.Or(r.opts.Binary, defaultBinary)
	// #nosec G204 -- hermes-pipe binary path and flags are explicitly configured by the caller.
	cmd := exec.CommandContext(ctx, binary, r.opts.Args()...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	cmd.WaitDelay = shutdownWaitDelay
	return cmd
}

func openPipes(cmd *exec.Cmd) (cmdPipes, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return cmdPipes{}, fmt.Errorf("create hermes-pipe stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return cmdPipes{}, fmt.Errorf("create hermes-pipe stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return cmdPipes{}, fmt.Errorf("create hermes-pipe stderr pipe: %w", err)
	}
	return cmdPipes{stdin: stdin, stdout: stdout, stderr: stderr}, nil
}

func buildResult(exitCode int, records []Record, stderrCol *StderrCollector) Result {
	return Result{
		ExitCode:      exitCode,
		Summary:       stderrCol.Summary(),
		HasSummary:    stderrCol.HasSummary(),
		Records:       records,
		RejectedTotal: stderrCol.RejectedTotal(),
		Rejected:      stderrCol.Rejected(),
		LogsTotal:     stderrCol.LogsTotal(),
		Logs:          stderrCol.Logs(),
	}
}

func resolveRunError(parentCtx context.Context, res Result, waitErr, feedErr, stdoutErr, stderrErr error) error {
	if err := parentCtx.Err(); err != nil {
		return err
	}
	if stdoutErr != nil && !errors.Is(stdoutErr, context.Canceled) {
		return stdoutErr
	}
	if stderrErr != nil && !errors.Is(stderrErr, context.Canceled) {
		return stderrErr
	}
	if waitErr != nil && res.ExitCode != exitCodeRejected {
		return classifyExitError(res.ExitCode, waitErr, res)
	}
	if feedErr != nil {
		return feedErr
	}
	if !res.HasSummary {
		return ErrMissingSummary
	}
	return nil
}

func feedStdin(ctx context.Context, stdin io.WriteCloser, feed func(context.Context, io.Writer) error) error {
	bw := bufio.NewWriterSize(stdin, stdinBufferBytes)
	feedErr := feed(ctx, bw)
	var flushErr error
	if feedErr == nil {
		flushErr = bw.Flush()
	}
	closeErr := stdin.Close()
	return cmp.Or(feedErr, flushErr, closeErr)
}

func readStdout(ctx context.Context, r io.Reader, out *[]Record) error {
	return logio.ScanLines(ctx, r, func(_ int, line []byte) error {
		if len(bytes.TrimSpace(line)) == 0 {
			return nil
		}
		rec, err := ParseStdoutLine(line)
		if err != nil {
			return err
		}
		*out = append(*out, rec)
		return nil
	})
}

func readStderr(ctx context.Context, r io.Reader, col *StderrCollector) error {
	return logio.ScanLines(ctx, r, func(_ int, line []byte) error {
		return col.AddLine(line)
	})
}

func extractExitCode(waitErr error) int {
	if waitErr == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func classifyExitError(code int, waitErr error, res Result) error {
	var sentinel error
	switch code {
	case exitCodeConfigError:
		sentinel = ErrConfigInvalid
	case exitCodeFatalError:
		sentinel = ErrPipelineFailed
	case exitCodeInterrupted:
		sentinel = ErrInterrupted
	default:
		sentinel = ErrUnexpectedExit
	}

	if detail := diagnosticDetail(res); detail != "" {
		return fmt.Errorf("%w (exit %d): %w: %s", sentinel, code, waitErr, detail)
	}
	return fmt.Errorf("%w (exit %d): %w", sentinel, code, waitErr)
}

func diagnosticDetail(res Result) string {
	if detail := cmp.Or(res.Summary.Error, res.Summary.Stopped); detail != "" {
		return detail
	}
	if len(res.Logs) == 0 {
		return ""
	}
	limit := min(len(res.Logs), maxDiagnosticLines)
	return strings.Join(res.Logs[:limit], "; ")
}
