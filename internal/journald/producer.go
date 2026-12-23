package journald

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/logio"
)

const (
	defaultBinary     = "journalctl"
	maxStderrBytes    = 64 * 1024
	shutdownWaitDelay = 500 * time.Millisecond
)

var (
	// ErrCommandFailed indicates journalctl exited with a non-zero status.
	ErrCommandFailed = errors.New("journalctl command failed")
	// ErrNilEmit indicates a nil emit callback was supplied to Produce.
	ErrNilEmit = errors.New("emit callback is required")
)

// Options configures how the journald Producer invokes journalctl.
type Options struct {
	Binary      string
	Since       string
	Until       string
	AfterCursor string
	Follow      bool
	ExtraArgs   []string
	OnParseErr  logio.ParseErrorFunc
}

// Args builds the deterministic journalctl CLI argument slice for o.
func (o Options) Args() []string {
	args := []string{"--no-pager", "-o", "json"}
	if o.Since != "" {
		args = append(args, "--since", o.Since)
	}
	if o.Until != "" {
		args = append(args, "--until", o.Until)
	}
	if o.AfterCursor != "" {
		args = append(args, "--after-cursor", o.AfterCursor)
	}
	if o.Follow {
		args = append(args, "-f")
	}
	return append(args, o.ExtraArgs...)
}

// Producer executes `journalctl -o json` and streams normalized canonical events.
type Producer struct {
	opts Options
}

// NewProducer constructs a journald Producer with a defensive copy of opts.
func NewProducer(opts Options) *Producer {
	opts.ExtraArgs = slices.Clone(opts.ExtraArgs)
	return &Producer{opts: opts}
}

// Produce runs journalctl under ctx, streaming normalized events to emit until EOF or cancellation.
func (p *Producer) Produce(ctx context.Context, emit func(event.Event) error) error {
	if emit == nil {
		return ErrNilEmit
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := p.buildCommand(cmdCtx)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("create journalctl stdout pipe: %w", err)
	}

	stderr := &cappedBuffer{limit: maxStderrBytes}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %q: %w", cmd.Path, err)
	}

	parseErr := ParseStream(cmdCtx, stdout, emit, p.opts.OnParseErr)
	if parseErr != nil {
		cancel()
		_ = cmd.Wait()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return parseErr
	}

	waitErr := cmd.Wait()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return formatCommandError(waitErr, stderr.Bytes())
}

func (p *Producer) buildCommand(ctx context.Context) *exec.Cmd {
	binary := cmp.Or(p.opts.Binary, defaultBinary)
	// #nosec G204 -- journalctl binary path and flags are explicitly configured by the caller.
	cmd := exec.CommandContext(ctx, binary, p.opts.Args()...)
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

func formatCommandError(waitErr error, stderr []byte) error {
	if waitErr == nil {
		return nil
	}
	if msg := strings.TrimSpace(logio.SanitizeUTF8(stderr)); msg != "" {
		return fmt.Errorf("%w: %w: %s", ErrCommandFailed, waitErr, msg)
	}
	return fmt.Errorf("%w: %w", ErrCommandFailed, waitErr)
}

// cappedBuffer drains all writes without blocking while retaining at most limit bytes.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if remaining := c.limit - c.buf.Len(); remaining > 0 {
		_, _ = c.buf.Write(p[:min(len(p), remaining)])
	}
	return len(p), nil
}

func (c *cappedBuffer) Bytes() []byte {
	return c.buf.Bytes()
}
