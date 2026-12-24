// Package resumo orchestrates Logpipe's closed-period summary mode:
// fanning in journald, dpkg.log, and apt/history.log, streaming canonical JSONL
// through hermes-pipe --stats, and generating daily Markdown and HTML reports.
package resumo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"github.com/FranciscoHonorat/logpipe/internal/apt"
	"github.com/FranciscoHonorat/logpipe/internal/dpkg"
	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/fanin"
	"github.com/FranciscoHonorat/logpipe/internal/hermes"
	"github.com/FranciscoHonorat/logpipe/internal/journald"
	"github.com/FranciscoHonorat/logpipe/internal/logio"
	"github.com/FranciscoHonorat/logpipe/internal/report"
)

const (
	defaultMaxPackageActivity = 500
	journalctlTimeLayout      = "2006-01-02 15:04:05 UTC"
	dateLayout                = "2006-01-02"
	localDateTimeLayout       = "2006-01-02 15:04:05"
)

var aptActionTokens = [...]struct {
	token  string
	action string
}{
	{"install=", "install"},
	{"upgrade=", "upgrade"},
	{"remove=", "remove"},
	{"purge=", "purge"},
	{"downgrade=", "downgrade"},
	{"reinstall=", "reinstall"},
}

var (
	// ErrConflictingPeriod indicates --date was combined with --since or --until.
	ErrConflictingPeriod = errors.New("date cannot be combined with since or until")
	// ErrInvalidPeriod indicates a date, since, or until value could not be parsed.
	ErrInvalidPeriod = errors.New("invalid period timestamp")
)

// Options configures a closed-period resumo execution.
type Options struct {
	ConfigPath          string
	OutDir              string
	Window              fanin.Window
	Location            *time.Location
	Host                string
	HermesBinary        string
	HermesExtraArgs     []string
	JournalctlBinary    string
	JournalctlExtraArgs []string
	DisableJournald     bool
	DpkgPath            string
	AptPath             string
	PackageLogsOptional bool
	CorrelationWindow   time.Duration
	MaxPackageActivity  int
	Now                 func() time.Time
}

func (o Options) maxPackageActivity() int {
	if o.MaxPackageActivity > 0 {
		return o.MaxPackageActivity
	}
	return defaultMaxPackageActivity
}

// Outcome summarizes a completed resumo run, including written report paths and metrics.
type Outcome struct {
	Paths       report.Paths
	Window      fanin.Window
	Ingest      fanin.Stats
	ParseErrors int64
	Hermes      hermes.Result
}

// ResolveWindow resolves the closed half-open [Since, Until) window in UTC.
// When dateStr, sinceStr, and untilStr are all empty, it defaults to yesterday in loc.
func ResolveWindow(now time.Time, dateStr, sinceStr, untilStr string, loc *time.Location) (fanin.Window, error) {
	if loc == nil {
		loc = time.Local
	}
	dateStr = strings.TrimSpace(dateStr)
	sinceStr = strings.TrimSpace(sinceStr)
	untilStr = strings.TrimSpace(untilStr)

	if dateStr != "" && (sinceStr != "" || untilStr != "") {
		return fanin.Window{}, ErrConflictingPeriod
	}

	if dateStr != "" {
		day, err := time.ParseInLocation(dateLayout, dateStr, loc)
		if err != nil {
			return fanin.Window{}, fmt.Errorf("%w %q: %w", ErrInvalidPeriod, dateStr, err)
		}
		return fanin.Window{
			Since: day.UTC(),
			Until: day.AddDate(0, 0, 1).UTC(),
		}, nil
	}

	if sinceStr == "" && untilStr == "" {
		localNow := now.In(loc)
		todayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
		return fanin.Window{
			Since: todayStart.AddDate(0, 0, -1).UTC(),
			Until: todayStart.UTC(),
		}, nil
	}

	var w fanin.Window
	if sinceStr != "" {
		ts, err := parseFlexibleTime(sinceStr, loc)
		if err != nil {
			return fanin.Window{}, err
		}
		w.Since = ts
	}
	if untilStr != "" {
		ts, err := parseFlexibleTime(untilStr, loc)
		if err != nil {
			return fanin.Window{}, err
		}
		w.Until = ts
	}
	if err := w.Validate(); err != nil {
		return fanin.Window{}, err
	}
	return w, nil
}

func parseFlexibleTime(raw string, loc *time.Location) (time.Time, error) {
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts.UTC(), nil
	}
	for _, layout := range []string{localDateTimeLayout, dateLayout} {
		if ts, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return ts.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("%w %q (expected RFC3339, YYYY-MM-DD HH:MM:SS, or YYYY-MM-DD)", ErrInvalidPeriod, raw)
}

// ExtractPackageActivity extracts a concise PackageActivity record from apt or dpkg events.
// Noisy intermediate dpkg state transitions (status/configure/startup/trigproc) are ignored.
func ExtractPackageActivity(ev event.Event) (report.PackageActivity, bool) {
	switch ev.Source {
	case event.SourceApt:
		return report.PackageActivity{
			Time:   ev.Time.UTC(),
			Source: event.SourceApt,
			Action: classifyAptAction(ev),
			Detail: ev.Msg,
		}, true
	case event.SourceDpkg:
		action, _, _ := strings.Cut(ev.Msg, " ")
		switch action {
		case "install", "upgrade", "remove", "purge":
			return report.PackageActivity{
				Time:   ev.Time.UTC(),
				Source: event.SourceDpkg,
				Action: action,
				Detail: ev.Msg,
			}, true
		default:
			return report.PackageActivity{}, false
		}
	default:
		return report.PackageActivity{}, false
	}
}

func classifyAptAction(ev event.Event) string {
	if ev.Priority == event.Err || strings.Contains(ev.Msg, "error=") {
		return "error"
	}
	for _, spec := range aptActionTokens {
		if strings.Contains(ev.Msg, spec.token) {
			return spec.action
		}
	}
	return "transaction"
}

type runState struct {
	opts        Options
	host        string
	loc         *time.Location
	generatedAt time.Time
	window      fanin.Window
	parseErrors atomic.Int64
	ingest      fanin.Stats
	pkgActivity []report.PackageActivity
}

func (s *runState) reportData(hermesRes hermes.Result) report.Data {
	return report.Data{
		Host:              s.host,
		ConfigPath:        s.opts.ConfigPath,
		GeneratedAt:       s.generatedAt,
		WindowSince:       s.window.Since,
		WindowUntil:       s.window.Until,
		Location:          s.loc,
		ExitCode:          hermesRes.ExitCode,
		HasSummary:        hermesRes.HasSummary,
		Summary:           hermesRes.Summary,
		IngestTotal:       s.ingest.Total,
		IngestFiltered:    s.ingest.Filtered,
		IngestBySource:    s.ingest.BySource,
		ParseErrors:       s.parseErrors.Load(),
		Records:           hermesRes.Records,
		RejectedTotal:     hermesRes.RejectedTotal,
		Rejected:          hermesRes.Rejected,
		PackageActivity:   s.pkgActivity,
		CorrelationWindow: s.opts.CorrelationWindow,
	}
}

func (s *runState) producers() []fanin.NamedProducer {
	onParseErr := func(int, string, error) {
		s.parseErrors.Add(1)
	}
	var producers []fanin.NamedProducer

	if !s.opts.DisableJournald {
		jOpts := journald.Options{
			Binary:     s.opts.JournalctlBinary,
			ExtraArgs:  s.opts.JournalctlExtraArgs,
			OnParseErr: onParseErr,
		}
		if !s.window.Since.IsZero() {
			jOpts.Since = s.window.Since.UTC().Format(journalctlTimeLayout)
		}
		if !s.window.Until.IsZero() {
			jOpts.Until = formatJournalctlUntil(s.window.Until)
		}
		producers = append(producers, fanin.NamedProducer{
			Name:     string(event.SourceJournald),
			Producer: journald.NewProducer(jOpts),
		})
	}

	if path := strings.TrimSpace(s.opts.DpkgPath); path != "" {
		producers = append(producers, fanin.NamedProducer{
			Name:     string(event.SourceDpkg),
			Optional: s.opts.PackageLogsOptional,
			Producer: dpkg.NewProducer(dpkg.Options{
				Path:       path,
				Host:       s.host,
				Location:   s.loc,
				OnParseErr: onParseErr,
			}),
		})
	}

	if path := strings.TrimSpace(s.opts.AptPath); path != "" {
		producers = append(producers, fanin.NamedProducer{
			Name:     string(event.SourceApt),
			Optional: s.opts.PackageLogsOptional,
			Producer: apt.NewProducer(apt.Options{
				Path:       path,
				Host:       s.host,
				Location:   s.loc,
				OnParseErr: onParseErr,
			}),
		})
	}

	return producers
}

// formatJournalctlUntil rounds sub-second Until timestamps up to the next whole second so
// journalctl never truncates events in the final partial second; fanin.Window enforces exact [Since, Until).
func formatJournalctlUntil(until time.Time) string {
	u := until.UTC()
	if u.Nanosecond() > 0 {
		u = u.Truncate(time.Second).Add(time.Second)
	}
	return u.Format(journalctlTimeLayout)
}

// Run executes the complete resumo pipeline: fan-in of configured Linux log producers,
// hermes-pipe subprocess processing with --stats, and atomic generation of Markdown and HTML reports.
func Run(ctx context.Context, opts Options) (Outcome, error) {
	if strings.TrimSpace(opts.OutDir) == "" {
		return Outcome{}, report.ErrInvalidOutputDir
	}

	loc := opts.Location
	if loc == nil {
		loc = time.Local
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	generatedAt := nowFn().UTC()

	window, err := resolveRunWindow(opts.Window, generatedAt, loc)
	if err != nil {
		return Outcome{}, err
	}

	state := &runState{
		opts:        opts,
		host:        logio.DefaultHost(opts.Host),
		loc:         loc,
		generatedAt: generatedAt,
		window:      window,
	}

	producers := state.producers()
	maxPkg := opts.maxPackageActivity()

	runner := hermes.NewRunner(hermes.Options{
		Binary:     opts.HermesBinary,
		ConfigPath: opts.ConfigPath,
		ExtraArgs:  opts.HermesExtraArgs,
	})

	hermesRes, err := runner.Run(ctx, func(runCtx context.Context, w io.Writer) error {
		var runErr error
		state.ingest, runErr = fanin.Run(runCtx, producers, fanin.Options{Window: window}, func(ev event.Event) error {
			if len(state.pkgActivity) < maxPkg {
				if pkg, ok := ExtractPackageActivity(ev); ok {
					state.pkgActivity = append(state.pkgActivity, pkg)
				}
			}
			return event.WriteJSONL(w, ev)
		})
		return runErr
	})
	if err != nil {
		return Outcome{}, err
	}

	paths, err := report.WriteFiles(opts.OutDir, state.reportData(hermesRes))
	if err != nil {
		return Outcome{}, err
	}

	return Outcome{
		Paths:       paths,
		Window:      window,
		Ingest:      state.ingest,
		ParseErrors: state.parseErrors.Load(),
		Hermes:      hermesRes,
	}, nil
}

func resolveRunWindow(w fanin.Window, now time.Time, loc *time.Location) (fanin.Window, error) {
	if w.Since.IsZero() && w.Until.IsZero() {
		return ResolveWindow(now, "", "", "", loc)
	}
	if err := w.Validate(); err != nil {
		return fanin.Window{}, err
	}
	return w, nil
}
