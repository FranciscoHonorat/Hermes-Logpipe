// Package fanin merges canonical event streams from multiple Linux log producers
// concurrently, closing the combined stream only after every producer completes.
package fanin

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/FranciscoHonorat/logpipe/internal/event"
)

const defaultBufferSize = 256

var (
	// ErrNilConsume indicates a nil consume callback was supplied to Run.
	ErrNilConsume = errors.New("consume callback is required")
	// ErrInvalidWindow indicates Until is not strictly after Since.
	ErrInvalidWindow = errors.New("invalid time window: until must be after since")
	// ErrNilProducer indicates a NamedProducer has a nil Producer implementation.
	ErrNilProducer = errors.New("producer is nil")
)

// Producer is implemented by each normalized event source (journald, dpkg, apt).
type Producer interface {
	Produce(ctx context.Context, emit func(event.Event) error) error
}

// NamedProducer pairs a Producer with a human-readable identifier and optional-file behavior.
type NamedProducer struct {
	Name     string
	Producer Producer
	// Optional ignores os.ErrNotExist returned by the producer (e.g., when a package log does not exist).
	Optional bool
}

func (np NamedProducer) label(idx int) string {
	if np.Name != "" {
		return np.Name
	}
	return fmt.Sprintf("#%d", idx)
}

// Window defines a half-open time interval [Since, Until) in UTC.
// Zero endpoints are unbounded.
type Window struct {
	Since time.Time
	Until time.Time
}

// Validate checks that Window endpoints are consistent.
func (w Window) Validate() error {
	if !w.Since.IsZero() && !w.Until.IsZero() && !w.Until.After(w.Since) {
		return fmt.Errorf("%w (since=%s until=%s)", ErrInvalidWindow, w.Since.UTC().Format(time.RFC3339), w.Until.UTC().Format(time.RFC3339))
	}
	return nil
}

// Contains reports whether t falls inside [Since, Until).
func (w Window) Contains(t time.Time) bool {
	if !w.Since.IsZero() && t.Before(w.Since) {
		return false
	}
	if !w.Until.IsZero() && !t.Before(w.Until) {
		return false
	}
	return true
}

// Options configures fan-in execution.
type Options struct {
	Window     Window
	BufferSize int
}

func (o Options) bufferSize() int {
	if o.BufferSize > 0 {
		return o.BufferSize
	}
	return defaultBufferSize
}

// Stats summarizes event ingestion across all producers in a fan-in run.
type Stats struct {
	Total    int64
	Filtered int64
	BySource map[event.Source]int64
}

type producerResult struct {
	filtered int64
	err      error
}

// Run executes all producers concurrently using a sync.WaitGroup, filters events by opts.Window,
// and delivers accepted events sequentially to consume. The internal stream closes only after all
// producers return, preventing goroutine leaks on normal completion, errors, or cancellation.
func Run(
	ctx context.Context,
	producers []NamedProducer,
	opts Options,
	consume func(event.Event) error,
) (Stats, error) {
	if err := validateRunArgs(ctx, producers, opts, consume); err != nil {
		return Stats{}, err
	}
	stats := Stats{BySource: make(map[event.Source]int64, len(producers))}
	if len(producers) == 0 {
		return stats, nil
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	eventsCh := make(chan event.Event, opts.bufferSize())
	results := make([]producerResult, len(producers))

	var wg sync.WaitGroup
	for i, np := range producers {
		wg.Go(func() {
			res := runProducer(runCtx, np, opts.Window, eventsCh)
			if res.err != nil {
				res.err = fmt.Errorf("producer %s: %w", np.label(i), res.err)
				cancel()
			}
			results[i] = res
		})
	}

	go func() {
		wg.Wait()
		close(eventsCh)
	}()

	consumeErr := drainEvents(runCtx, cancel, eventsCh, &stats, consume)

	var prodErrs []error
	for _, res := range results {
		stats.Filtered += res.filtered
		if res.err != nil {
			prodErrs = append(prodErrs, res.err)
		}
	}

	return stats, cmp.Or(ctx.Err(), consumeErr, errors.Join(prodErrs...))
}

func validateRunArgs(ctx context.Context, producers []NamedProducer, opts Options, consume func(event.Event) error) error {
	if consume == nil {
		return ErrNilConsume
	}
	if err := opts.Window.Validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for i, np := range producers {
		if np.Producer == nil {
			return fmt.Errorf("producer %s: %w", np.label(i), ErrNilProducer)
		}
	}
	return nil
}

func runProducer(
	ctx context.Context,
	np NamedProducer,
	window Window,
	out chan<- event.Event,
) producerResult {
	var filtered int64
	err := np.Producer.Produce(ctx, func(ev event.Event) error {
		if !window.Contains(ev.Time) {
			filtered++
			return nil
		}
		select {
		case out <- ev:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if err == nil || (np.Optional && errors.Is(err, os.ErrNotExist)) {
		return producerResult{filtered: filtered}
	}
	// Ignore cancellation triggered by a sibling producer or consumer stopping the run.
	if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
		return producerResult{filtered: filtered}
	}
	return producerResult{filtered: filtered, err: err}
}

func drainEvents(
	runCtx context.Context,
	cancel context.CancelFunc,
	eventsCh <-chan event.Event,
	stats *Stats,
	consume func(event.Event) error,
) error {
	var consumeErr error
	for ev := range eventsCh {
		if consumeErr != nil || runCtx.Err() != nil {
			continue
		}
		if err := consume(ev); err != nil {
			consumeErr = err
			cancel()
			continue
		}
		stats.Total++
		stats.BySource[ev.Source]++
	}
	return consumeErr
}
