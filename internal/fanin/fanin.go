// Package fanin merges canonical event streams from multiple Linux log producers
// concurrently, closing the combined stream only after every producer completes.
package fanin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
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

// Stats summarizes event ingestion across all producers in a fan-in run.
type Stats struct {
	Total    int64
	Filtered int64
	BySource map[event.Source]int64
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
	stats := Stats{BySource: make(map[event.Source]int64)}
	if consume == nil {
		return stats, ErrNilConsume
	}
	if err := opts.Window.Validate(); err != nil {
		return stats, err
	}
	if err := ctx.Err(); err != nil {
		return stats, err
	}
	for i, np := range producers {
		if np.Producer == nil {
			return stats, fmt.Errorf("producer %s: %w", producerName(np, i), ErrNilProducer)
		}
	}
	if len(producers) == 0 {
		return stats, nil
	}

	bufSize := opts.BufferSize
	if bufSize <= 0 {
		bufSize = defaultBufferSize
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	eventsCh := make(chan event.Event, bufSize)

	var (
		wg       sync.WaitGroup
		filtered atomic.Int64
		errMu    sync.Mutex
		prodErrs []error
	)

	for i, np := range producers {
		name := producerName(np, i)
		wg.Add(1)
		go func(name string, np NamedProducer) {
			defer wg.Done()
			err := np.Producer.Produce(runCtx, func(ev event.Event) error {
				if !opts.Window.Contains(ev.Time) {
					filtered.Add(1)
					return nil
				}
				select {
				case eventsCh <- ev:
					return nil
				case <-runCtx.Done():
					return runCtx.Err()
				}
			})
			if err == nil {
				return
			}
			if np.Optional && errors.Is(err, os.ErrNotExist) {
				return
			}
			// Ignore cancellation caused by another producer or consumer failing.
			if errors.Is(err, context.Canceled) && runCtx.Err() != nil {
				return
			}
			errMu.Lock()
			prodErrs = append(prodErrs, fmt.Errorf("producer %s: %w", name, err))
			errMu.Unlock()
			cancel()
		}(name, np)
	}

	go func() {
		wg.Wait()
		close(eventsCh)
	}()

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

	stats.Filtered = filtered.Load()

	if err := ctx.Err(); err != nil {
		return stats, err
	}
	if consumeErr != nil {
		return stats, consumeErr
	}
	if len(prodErrs) > 0 {
		return stats, errors.Join(prodErrs...)
	}
	return stats, nil
}

func producerName(np NamedProducer, idx int) string {
	if np.Name != "" {
		return np.Name
	}
	return fmt.Sprintf("#%d", idx)
}
