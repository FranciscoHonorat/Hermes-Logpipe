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

func discardConsume(event.Event) error { return nil }

func staticProducer(events ...event.Event) fanin.Producer {
	return funcProducer(func(_ context.Context, emit func(event.Event) error) error {
		for _, ev := range events {
			if err := emit(ev); err != nil {
				return err
			}
		}
		return nil
	})
}

func errProducer(err error) fanin.Producer {
	return funcProducer(func(context.Context, func(event.Event) error) error {
		return err
	})
}

func endlessProducer(ts time.Time, exited *atomic.Bool) fanin.Producer {
	return funcProducer(func(_ context.Context, emit func(event.Event) error) error {
		defer exited.Store(true)
		for {
			if err := emit(sampleEvent(ts, event.SourceJournald, "tick")); err != nil {
				return err
			}
		}
	})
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
	day := fanin.Window{Since: base, Until: base.Add(24 * time.Hour)}

	tests := []struct {
		name   string
		window fanin.Window
		ts     time.Time
		want   bool
	}{
		{"unbounded accepts any timestamp", fanin.Window{}, base, true},
		{"since inclusive exact match", day, base, true},
		{"one nanosecond before since excluded", day, base.Add(-time.Nanosecond), false},
		{"one nanosecond before until included", day, base.Add(24*time.Hour - time.Nanosecond), true},
		{"until exclusive exact match", day, base.Add(24 * time.Hour), false},
		{"since-only open upper bound", fanin.Window{Since: base}, base.Add(100 * time.Hour), true},
		{"until-only open lower bound", fanin.Window{Until: base}, base.Add(-100 * time.Hour), true},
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
	window := fanin.Window{Since: base, Until: base.Add(24 * time.Hour)}

	producers := []fanin.NamedProducer{
		{
			Name: "journald",
			Producer: staticProducer(
				sampleEvent(base.Add(-time.Second), event.SourceJournald, "before"),
				sampleEvent(base, event.SourceJournald, "start-inclusive"),
				sampleEvent(base.Add(2*time.Hour), event.SourceJournald, "middle"),
				sampleEvent(base.Add(24*time.Hour), event.SourceJournald, "end-exclusive"),
			),
		},
		{
			Name:     "dpkg",
			Producer: staticProducer(sampleEvent(base.Add(5*time.Hour), event.SourceDpkg, "upgrade sudo")),
		},
		{
			Name:     "apt",
			Producer: staticProducer(sampleEvent(base.Add(6*time.Hour), event.SourceApt, "cmd=apt-get upgrade")),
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
	assert.Equal(t, map[event.Source]int64{
		event.SourceJournald: 2,
		event.SourceDpkg:     1,
		event.SourceApt:      1,
	}, stats.BySource)
	assert.Len(t, got, 4)
}

func TestRunOptionalProducerErrorSemantics(t *testing.T) {
	base := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	wrappedNotExist := fmt.Errorf("open /var/log/apt/history.log: %w", os.ErrNotExist)

	tests := []struct {
		name      string
		producers []fanin.NamedProducer
		wantErr   error
		wantTotal int64
	}{
		{
			name: "optional ignores wrapped ErrNotExist",
			producers: []fanin.NamedProducer{
				{Name: "missing-apt", Optional: true, Producer: errProducer(wrappedNotExist)},
				{Name: "journald", Producer: staticProducer(sampleEvent(base, event.SourceJournald, "ok"))},
			},
			wantTotal: 1,
		},
		{
			name: "optional still fails on non-NotExist error",
			producers: []fanin.NamedProducer{
				{Name: "unreadable-dpkg", Optional: true, Producer: errProducer(os.ErrPermission)},
			},
			wantErr: os.ErrPermission,
		},
		{
			name: "required fails on ErrNotExist",
			producers: []fanin.NamedProducer{
				{Name: "required-dpkg", Optional: false, Producer: errProducer(os.ErrNotExist)},
			},
			wantErr: os.ErrNotExist,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stats, err := fanin.Run(context.Background(), tc.producers, fanin.Options{}, discardConsume)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantTotal, stats.Total)
		})
	}
}

func TestRunCancelsSiblingsAndJoinsErrorsDeterministically(t *testing.T) {
	errA := errors.New("boom-a")
	errB := errors.New("boom-b")
	var siblingCanceled atomic.Bool

	producers := []fanin.NamedProducer{
		{Name: "first", Producer: errProducer(errA)},
		{
			Name: "slow-sibling",
			Producer: funcProducer(func(ctx context.Context, _ func(event.Event) error) error {
				<-ctx.Done()
				siblingCanceled.Store(true)
				return ctx.Err()
			}),
		},
		{Name: "third", Producer: errProducer(errB)},
	}

	_, err := fanin.Run(context.Background(), producers, fanin.Options{}, discardConsume)
	require.ErrorIs(t, err, errA)
	require.ErrorIs(t, err, errB)
	assert.Equal(t, "producer first: boom-a\nproducer third: boom-b", err.Error())
	assert.True(t, siblingCanceled.Load())
}

func TestRunCancelsProducersOnConsumeErrorWithoutOvercounting(t *testing.T) {
	base := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	consumeErr := errors.New("broken pipe")
	var producerDone atomic.Bool
	var calls int

	producers := []fanin.NamedProducer{
		{Name: "endless", Producer: endlessProducer(base, &producerDone)},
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
		{Name: "stream", Producer: endlessProducer(base, &producerExited)},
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
		events := make([]event.Event, perProducer)
		for i := range perProducer {
			ts := base.Add(time.Duration(i) * time.Second)
			if i%4 == 0 {
				ts = base.Add(-time.Second) // out of window
			}
			events[i] = sampleEvent(ts, src, "m")
		}
		return fanin.NamedProducer{Name: string(src), Producer: staticProducer(events...)}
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

	assert.Equal(t, int64(3*perProducer), stats.Total+stats.Filtered)
	assert.Equal(t, int64(450), stats.Total)
	assert.Equal(t, int64(150), stats.Filtered)
	assert.Equal(t, map[event.Source]int64{
		event.SourceJournald: 150,
		event.SourceDpkg:     150,
		event.SourceApt:      150,
	}, stats.BySource)
}

func TestRunPreconditions(t *testing.T) {
	now := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name      string
		ctx       context.Context
		producers []fanin.NamedProducer
		opts      fanin.Options
		consume   func(event.Event) error
		wantErr   error
		wantMsg   string
	}{
		{
			name:    "nil consume",
			ctx:     context.Background(),
			wantErr: fanin.ErrNilConsume,
		},
		{
			name:    "invalid window equal endpoints",
			ctx:     context.Background(),
			opts:    fanin.Options{Window: fanin.Window{Since: now, Until: now}},
			consume: discardConsume,
			wantErr: fanin.ErrInvalidWindow,
		},
		{
			name:    "invalid window inverted endpoints",
			ctx:     context.Background(),
			opts:    fanin.Options{Window: fanin.Window{Since: now.Add(time.Hour), Until: now}},
			consume: discardConsume,
			wantErr: fanin.ErrInvalidWindow,
		},
		{
			name:    "canceled context",
			ctx:     canceledCtx,
			consume: discardConsume,
			wantErr: context.Canceled,
		},
		{
			name:      "named nil producer",
			ctx:       context.Background(),
			producers: []fanin.NamedProducer{{Name: "bad"}},
			consume:   discardConsume,
			wantErr:   fanin.ErrNilProducer,
			wantMsg:   "producer bad",
		},
		{
			name:      "unnamed nil producer uses index fallback",
			ctx:       context.Background(),
			producers: []fanin.NamedProducer{{}},
			consume:   discardConsume,
			wantErr:   fanin.ErrNilProducer,
			wantMsg:   "producer #0",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := fanin.Run(tc.ctx, tc.producers, tc.opts, tc.consume)
			require.ErrorIs(t, err, tc.wantErr)
			if tc.wantMsg != "" {
				assert.ErrorContains(t, err, tc.wantMsg)
			}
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

func BenchmarkRun(b *testing.B) {
	base := time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC)
	window := fanin.Window{Since: base, Until: base.Add(time.Hour)}

	makeEvents := func(src event.Source, n int) []event.Event {
		evs := make([]event.Event, n)
		for i := range n {
			ts := base.Add(time.Duration(i) * time.Millisecond)
			if i%2 == 0 {
				ts = base.Add(-time.Second)
			}
			evs[i] = sampleEvent(ts, src, "bench")
		}
		return evs
	}

	producers := []fanin.NamedProducer{
		{Name: "journald", Producer: staticProducer(makeEvents(event.SourceJournald, 500)...)},
		{Name: "dpkg", Producer: staticProducer(makeEvents(event.SourceDpkg, 500)...)},
		{Name: "apt", Producer: staticProducer(makeEvents(event.SourceApt, 500)...)},
	}
	opts := fanin.Options{Window: window}

	b.ReportAllocs()
	for b.Loop() {
		stats, err := fanin.Run(context.Background(), producers, opts, discardConsume)
		if err != nil {
			b.Fatal(err)
		}
		if stats.Total != 750 || stats.Filtered != 750 {
			b.Fatalf("unexpected stats: %+v", stats)
		}
	}
}
