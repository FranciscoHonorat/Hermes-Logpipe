package fanin_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/FranciscoHonorat/logpipe/internal/apt"
	"github.com/FranciscoHonorat/logpipe/internal/dpkg"
	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/fanin"
	"github.com/FranciscoHonorat/logpipe/internal/journald"
)

// Compile-time checks guaranteeing all Phase 1 producers satisfy fanin.Producer.
var (
	_ fanin.Producer = (*journald.Producer)(nil)
	_ fanin.Producer = (*dpkg.Producer)(nil)
	_ fanin.Producer = (*apt.Producer)(nil)
)

type funcProducer func(ctx context.Context, emit func(event.Event) error) error

func (f funcProducer) Produce(ctx context.Context, emit func(event.Event) error) error {
	return f(ctx, emit)
}

func sampleEvent(t time.Time, src event.Source, msg string) event.Event {
	return event.Event{
		Time:     t.UTC(),
		Source:   src,
		Host:     "host",
		Unit:     string(src),
		Priority: event.Info,
		Msg:      msg,
	}
}

func TestWindowContainsAndValidate(t *testing.T) {
	base := time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC)
	brt := time.FixedZone("BRT", -3*3600)

	tests := []struct {
		name   string
		window fanin.Window
		ts     time.Time
		want   bool
	}{
		{
			name:   "unbounded accepts any timestamp",
			window: fanin.Window{},
			ts:     base,
			want:   true,
		},
		{
			name:   "since inclusive exact match",
			window: fanin.Window{Since: base, Until: base.Add(24 * time.Hour)},
			ts:     base,
			want:   true,
		},
		{
			name:   "one nanosecond before since excluded",
			window: fanin.Window{Since: base, Until: base.Add(24 * time.Hour)},
			ts:     base.Add(-time.Nanosecond),
			want:   false,
		},
		{
			name:   "one nanosecond before until included",
			window: fanin.Window{Since: base, Until: base.Add(24 * time.Hour)},
			ts:     base.Add(24*time.Hour - time.Nanosecond),
			want:   true,
		},
		{
			name:   "until exclusive exact match",
			window: fanin.Window{Since: base, Until: base.Add(24 * time.Hour)},
			ts:     base.Add(24 * time.Hour),
			want:   false,
		},
		{
			name:   "since-only open upper bound",
			window: fanin.Window{Since: base},
			ts:     base.Add(100 * time.Hour),
			want:   true,
		},
		{
			name:   "until-only open lower bound",
			window: fanin.Window{Until: base},
			ts:     base.Add(-100 * time.Hour),
			want:   true,
		},
		{
			name: "compares instants across timezones",
			window: fanin.Window{
				Since: time.Date(2026, 10, 8, 0, 0, 0, 0, brt), // 03:00:00Z
				Until: time.Date(2026, 10, 9, 0, 0, 0, 0, brt), // next day 03:00:00Z
			},
			ts:   time.Date(2026, 10, 8, 3, 0, 0, 0, time.UTC),
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, tc.window.Validate())
			assert.Equal(t, tc.want, tc.window.Contains(tc.ts))
		})
	}
}

func TestRunWaitsForAllProducersBeforeClosingStream(t *testing.T) {
	base := time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC)
	fastDone := make(chan struct{})
	releaseSlow := make(chan struct{})

	producers := []fanin.NamedProducer{
		{
			Name: "fast",
			Producer: funcProducer(func(_ context.Context, emit func(event.Event) error) error {
				defer close(fastDone)
				return emit(sampleEvent(base.Add(time.Minute), event.SourceDpkg, "fast-event"))
			}),
		},
		{
			Name: "slow",
			Producer: funcProducer(func(_ context.Context, emit func(event.Event) error) error {
				<-releaseSlow
				return emit(sampleEvent(base.Add(2*time.Minute), event.SourceJournald, "slow-event"))
			}),
		},
	}

	go func() {
		<-fastDone
		close(releaseSlow)
	}()

	var msgs []string
	stats, err := fanin.Run(context.Background(), producers, fanin.Options{BufferSize: 1}, func(ev event.Event) error {
		msgs = append(msgs, ev.Msg)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), stats.Total)
	assert.ElementsMatch(t, []string{"fast-event", "slow-event"}, msgs)
}

func TestRunMergesMultipleProducersAndAppliesWindow(t *testing.T) {
	base := time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC)
	window := fanin.Window{
		Since: base,
		Until: base.Add(24 * time.Hour),
	}

	producers := []fanin.NamedProducer{
		{
			Name: "journald",
			Producer: funcProducer(func(_ context.Context, emit func(event.Event) error) error {
				for _, ev := range []event.Event{
					sampleEvent(base.Add(-time.Second), event.SourceJournald, "before"),
					sampleEvent(base, event.SourceJournald, "start-inclusive"),
					sampleEvent(base.Add(2*time.Hour), event.SourceJournald, "middle"),
					sampleEvent(base.Add(24*time.Hour), event.SourceJournald, "end-exclusive"),
				} {
					if err := emit(ev); err != nil {
						return err
					}
				}
				return nil
			}),
		},
		{
			Name: "dpkg",
			Producer: funcProducer(func(_ context.Context, emit func(event.Event) error) error {
				return emit(sampleEvent(base.Add(5*time.Hour), event.SourceDpkg, "upgrade sudo"))
			}),
		},
		{
			Name: "apt",
			Producer: funcProducer(func(_ context.Context, emit func(event.Event) error) error {
				return emit(sampleEvent(base.Add(6*time.Hour), event.SourceApt, "cmd=apt-get upgrade"))
			}),
		},
	}

	var got []event.Event
	stats, err := fanin.Run(context.Background(), producers, fanin.Options{Window: window, BufferSize: 2}, func(ev event.Event) error {
		got = append(got, ev)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, int64(4), stats.Total)
	assert.Equal(t, int64(2), stats.Filtered)
	assert.Equal(t, int64(2), stats.BySource[event.SourceJournald])
	assert.Equal(t, int64(1), stats.BySource[event.SourceDpkg])
	assert.Equal(t, int64(1), stats.BySource[event.SourceApt])
	assert.Len(t, got, 4)
}

func TestRunOptionalProducerErrorSemantics(t *testing.T) {
	base := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)

	t.Run("optional ignores wrapped ErrNotExist", func(t *testing.T) {
		producers := []fanin.NamedProducer{
			{
				Name:     "missing-apt",
				Optional: true,
				Producer: funcProducer(func(_ context.Context, _ func(event.Event) error) error {
					return fmt.Errorf("open /var/log/apt/history.log: %w", os.ErrNotExist)
				}),
			},
			{
				Name: "journald",
				Producer: funcProducer(func(_ context.Context, emit func(event.Event) error) error {
					return emit(sampleEvent(base, event.SourceJournald, "ok"))
				}),
			},
		}

		stats, err := fanin.Run(context.Background(), producers, fanin.Options{}, func(event.Event) error { return nil })
		require.NoError(t, err)
		assert.Equal(t, int64(1), stats.Total)
	})

	t.Run("optional still fails on non-NotExist error", func(t *testing.T) {
		producers := []fanin.NamedProducer{
			{
				Name:     "unreadable-dpkg",
				Optional: true,
				Producer: funcProducer(func(_ context.Context, _ func(event.Event) error) error {
					return os.ErrPermission
				}),
			},
		}

		_, err := fanin.Run(context.Background(), producers, fanin.Options{}, func(event.Event) error { return nil })
		require.ErrorIs(t, err, os.ErrPermission)
	})

	t.Run("required fails on ErrNotExist", func(t *testing.T) {
		producers := []fanin.NamedProducer{
			{
				Name:     "required-dpkg",
				Optional: false,
				Producer: funcProducer(func(_ context.Context, _ func(event.Event) error) error {
					return os.ErrNotExist
				}),
			},
		}

		_, err := fanin.Run(context.Background(), producers, fanin.Options{}, func(event.Event) error { return nil })
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}

func TestRunCancelsSiblingsOnProducerError(t *testing.T) {
	boom := errors.New("boom")
	var siblingCanceled atomic.Bool

	producers := []fanin.NamedProducer{
		{
			Name: "failing",
			Producer: funcProducer(func(_ context.Context, _ func(event.Event) error) error {
				return boom
			}),
		},
		{
			Name: "slow-sibling",
			Producer: funcProducer(func(ctx context.Context, _ func(event.Event) error) error {
				<-ctx.Done()
				siblingCanceled.Store(true)
				return ctx.Err()
			}),
		},
	}

	_, err := fanin.Run(context.Background(), producers, fanin.Options{}, func(event.Event) error { return nil })
	require.ErrorIs(t, err, boom)
	assert.True(t, siblingCanceled.Load())
}

func TestRunCancelsProducersOnConsumeErrorWithoutOvercounting(t *testing.T) {
	base := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	consumeErr := errors.New("broken pipe")
	var producerDone atomic.Bool
	var calls int

	producers := []fanin.NamedProducer{
		{
			Name: "endless",
			Producer: funcProducer(func(ctx context.Context, emit func(event.Event) error) error {
				defer producerDone.Store(true)
				for {
					if err := emit(sampleEvent(base, event.SourceJournald, "tick")); err != nil {
						return err
					}
					if ctx.Err() != nil {
						return ctx.Err()
					}
				}
			}),
		},
	}

	stats, err := fanin.Run(context.Background(), producers, fanin.Options{BufferSize: 1}, func(event.Event) error {
		calls++
		if calls == 2 {
			return consumeErr
		}
		return nil
	})
	require.ErrorIs(t, err, consumeErr)
	assert.True(t, producerDone.Load())
	assert.Equal(t, int64(1), stats.Total, "failed consume event must not be counted as delivered")
	assert.Equal(t, int64(1), stats.BySource[event.SourceJournald])
}

func TestRunParentCancelStopsProducersCleanly(t *testing.T) {
	base := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	ctx, cancel := context.WithCancel(context.Background())
	var producerExited atomic.Bool

	producers := []fanin.NamedProducer{
		{
			Name: "stream",
			Producer: funcProducer(func(_ context.Context, emit func(event.Event) error) error {
				defer producerExited.Store(true)
				for {
					if err := emit(sampleEvent(base, event.SourceJournald, "msg")); err != nil {
						return err
					}
				}
			}),
		},
	}

	_, err := fanin.Run(ctx, producers, fanin.Options{BufferSize: 4}, func(event.Event) error {
		cancel()
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, producerExited.Load(), "Run must wait for producer goroutines to exit before returning")
}

func TestRunConcurrentStressSerializesConsumeAndConservesCounts(t *testing.T) {
	base := time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC)
	window := fanin.Window{Since: base, Until: base.Add(time.Hour)}

	const perProducer = 200
	makeProd := func(src event.Source) fanin.NamedProducer {
		return fanin.NamedProducer{
			Name: string(src),
			Producer: funcProducer(func(_ context.Context, emit func(event.Event) error) error {
				for i := range perProducer {
					ts := base.Add(time.Duration(i) * time.Second)
					if i%4 == 0 {
						ts = base.Add(-time.Second) // out of window
					}
					if err := emit(sampleEvent(ts, src, "m")); err != nil {
						return err
					}
				}
				return nil
			}),
		}
	}

	producers := []fanin.NamedProducer{
		makeProd(event.SourceJournald),
		makeProd(event.SourceDpkg),
		makeProd(event.SourceApt),
	}

	var inConsume atomic.Int32
	stats, err := fanin.Run(context.Background(), producers, fanin.Options{Window: window, BufferSize: 1}, func(event.Event) error {
		assert.Equal(t, int32(1), inConsume.Add(1), "consume must never be invoked concurrently")
		inConsume.Add(-1)
		return nil
	})
	require.NoError(t, err)

	totalProduced := int64(3 * perProducer)
	assert.Equal(t, totalProduced, stats.Total+stats.Filtered)
	assert.Equal(t, int64(450), stats.Total)
	assert.Equal(t, int64(150), stats.Filtered)
	assert.Equal(t, int64(150), stats.BySource[event.SourceJournald])
	assert.Equal(t, int64(150), stats.BySource[event.SourceDpkg])
	assert.Equal(t, int64(150), stats.BySource[event.SourceApt])
}

func TestRunPreconditions(t *testing.T) {
	now := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	noop := func(event.Event) error { return nil }
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name      string
		ctx       context.Context
		producers []fanin.NamedProducer
		opts      fanin.Options
		consume   func(event.Event) error
		wantErr   error
	}{
		{
			name:    "nil consume",
			ctx:     context.Background(),
			consume: nil,
			wantErr: fanin.ErrNilConsume,
		},
		{
			name:    "invalid window equal endpoints",
			ctx:     context.Background(),
			opts:    fanin.Options{Window: fanin.Window{Since: now, Until: now}},
			consume: noop,
			wantErr: fanin.ErrInvalidWindow,
		},
		{
			name:    "invalid window inverted endpoints",
			ctx:     context.Background(),
			opts:    fanin.Options{Window: fanin.Window{Since: now.Add(time.Hour), Until: now}},
			consume: noop,
			wantErr: fanin.ErrInvalidWindow,
		},
		{
			name:    "canceled context",
			ctx:     canceledCtx,
			consume: noop,
			wantErr: context.Canceled,
		},
		{
			name:      "nil producer",
			ctx:       context.Background(),
			producers: []fanin.NamedProducer{{Name: "bad"}},
			consume:   noop,
			wantErr:   fanin.ErrNilProducer,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := fanin.Run(tc.ctx, tc.producers, tc.opts, tc.consume)
			require.ErrorIs(t, err, tc.wantErr)
		})
	}
}

func TestRunEmptyProducers(t *testing.T) {
	stats, err := fanin.Run(context.Background(), nil, fanin.Options{}, func(event.Event) error {
		t.Fatal("consume should not be called")
		return nil
	})
	require.NoError(t, err)
	assert.Zero(t, stats.Total)
}
