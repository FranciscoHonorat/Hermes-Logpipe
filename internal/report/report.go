// Package report generates daily Markdown and offline HTML reports from hermes-pipe
// results, including mandatory pipeline health metrics and apt/dpkg package correlation.
package report

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/hermes"
)

const (
	// MarkdownFilename is the default Markdown report filename written by WriteFiles.
	MarkdownFilename = "relatorio.md"
	// HTMLFilename is the default offline HTML report filename written by WriteFiles.
	HTMLFilename = "relatorio.html"

	defaultCorrelationWindow = 30 * time.Minute
)

// ErrInvalidOutputDir indicates an empty or whitespace-only output directory path.
var ErrInvalidOutputDir = errors.New("output directory is required")

// PackageActivity represents a single apt transaction or dpkg package change observed in the window.
type PackageActivity struct {
	Time   time.Time
	Source event.Source
	Action string
	Detail string
}

// Correlation links a non-package occurrence to a preceding apt/dpkg package change
// within the configured correlation window.
type Correlation struct {
	IncidentTime time.Time
	IncidentUnit string
	IncidentRule string
	Decision     string
	Package      PackageActivity
	Delta        time.Duration
}

// Data contains all inputs required to render daily Markdown and HTML reports.
type Data struct {
	Host              string
	ConfigPath        string
	GeneratedAt       time.Time
	WindowSince       time.Time
	WindowUntil       time.Time
	Location          *time.Location
	ExitCode          int
	HasSummary        bool
	Summary           hermes.Summary
	IngestTotal       int64
	IngestFiltered    int64
	IngestBySource    map[event.Source]int64
	ParseErrors       int64
	Records           []hermes.Record
	RejectedTotal     int64
	Rejected          []hermes.RejectedRecord
	PackageActivity   []PackageActivity
	CorrelationWindow time.Duration
}

// Paths holds the resolved paths of the reports written by WriteFiles.
type Paths struct {
	Markdown string
	HTML     string
}

// CorrelatePackages links relevant non-package records (e.g., journald quarantine/human_review)
// with apt/dpkg package changes that happened at or up to window before the occurrence.
func CorrelatePackages(records []hermes.Record, pkgs []PackageActivity, window time.Duration) []Correlation {
	if window <= 0 {
		window = defaultCorrelationWindow
	}
	if len(records) == 0 || len(pkgs) == 0 {
		return nil
	}

	var out []Correlation
	for _, rec := range records {
		if !isCorrelatableOccurrence(rec) {
			continue
		}
		for _, pkg := range pkgs {
			if pkg.Time.IsZero() {
				continue
			}
			delta := rec.Time.Sub(pkg.Time)
			if delta < 0 || delta > window {
				continue
			}
			out = append(out, Correlation{
				IncidentTime: rec.Time.UTC(),
				IncidentUnit: rec.Unit,
				IncidentRule: rec.TriageRule,
				Decision:     rec.TriageDecision,
				Package:      pkg,
				Delta:        delta,
			})
		}
	}

	slices.SortFunc(out, func(a, b Correlation) int {
		return cmp.Or(
			b.IncidentTime.Compare(a.IncidentTime),
			cmp.Compare(a.Delta, b.Delta),
			cmp.Compare(a.IncidentUnit, b.IncidentUnit),
			cmp.Compare(a.Package.Detail, b.Package.Detail),
		)
	})
	return out
}

func isCorrelatableOccurrence(rec hermes.Record) bool {
	if rec.Time.IsZero() {
		return false
	}
	if rec.Source == string(event.SourceApt) || rec.Source == string(event.SourceDpkg) {
		return false
	}
	return rec.TriageDecision == "quarantine" || rec.TriageDecision == "human_review"
}

// WriteFiles atomically writes relatorio.md and relatorio.html inside dir, creating dir if absent.
func WriteFiles(dir string, d Data) (Paths, error) {
	if strings.TrimSpace(dir) == "" {
		return Paths{}, ErrInvalidOutputDir
	}
	cleanDir := filepath.Clean(dir)
	if err := os.MkdirAll(cleanDir, 0o750); err != nil {
		return Paths{}, fmt.Errorf("create report dir %q: %w", cleanDir, err)
	}

	paths := Paths{
		Markdown: filepath.Join(cleanDir, MarkdownFilename),
		HTML:     filepath.Join(cleanDir, HTMLFilename),
	}

	if err := writeAtomic(paths.Markdown, func(w io.Writer) error {
		return RenderMarkdown(w, d)
	}); err != nil {
		return Paths{}, err
	}
	if err := writeAtomic(paths.HTML, func(w io.Writer) error {
		return RenderHTML(w, d)
	}); err != nil {
		return Paths{}, err
	}
	return paths, nil
}

func writeAtomic(target string, render func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(target), ".logpipe-report-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file for %q: %w", target, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := render(tmp); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("render %q: %w", target, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync %q: %w", target, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %q: %w", target, err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return fmt.Errorf("rename %q: %w", target, err)
	}
	cleanup = false
	return nil
}

type viewModel struct {
	Host            string
	ConfigPath      string
	GeneratedAt     string
	WindowLabel     string
	ExitCode        int
	ExitStatusLabel string
	HasSummary      bool
	Summary         hermes.Summary
	ConservedLabel  string
	IngestTotal     int64
	IngestFiltered  int64
	ParseErrors     int64
	JournaldCount   int64
	DpkgCount       int64
	AptCount        int64
	Records         []recordRow
	Packages        []packageRow
	Correlations    []correlationRow
	RejectedTotal   int64
	Rejected        []rejectedRow
}

type recordRow struct {
	Decision string
	Rule     string
	Source   string
	Unit     string
	Host     string
	Count    int64
	LastTime string
	Extras   string
}

type packageRow struct {
	Time   string
	Source string
	Action string
	Detail string
}

type correlationRow struct {
	IncidentTime string
	Decision     string
	Unit         string
	Rule         string
	Delta        string
	PackageTime  string
	PackageSrc   string
	PackageInfo  string
}

type rejectedRow struct {
	Line   int64
	Stage  string
	Error  string
	Sample string
}

func buildViewModel(d Data) viewModel {
	loc := d.Location
	if loc == nil {
		loc = time.UTC
	}

	sortedRecords := sortRecords(d.Records)
	sortedPkgs := sortPackages(d.PackageActivity)
	corrs := CorrelatePackages(sortedRecords, sortedPkgs, d.CorrelationWindow)

	return viewModel{
		Host:            cmp.Or(d.Host, "desconhecido"),
		ConfigPath:      cmp.Or(d.ConfigPath, "—"),
		GeneratedAt:     formatTime(d.GeneratedAt, loc),
		WindowLabel:     formatWindow(d.WindowSince, d.WindowUntil, loc),
		ExitCode:        d.ExitCode,
		ExitStatusLabel: formatExitStatus(d.ExitCode),
		HasSummary:      d.HasSummary,
		Summary:         d.Summary,
		ConservedLabel:  formatConservation(d.HasSummary, d.Summary),
		IngestTotal:     d.IngestTotal,
		IngestFiltered:  d.IngestFiltered,
		ParseErrors:     d.ParseErrors,
		JournaldCount:   d.IngestBySource[event.SourceJournald],
		DpkgCount:       d.IngestBySource[event.SourceDpkg],
		AptCount:        d.IngestBySource[event.SourceApt],
		Records:         buildRecordRows(sortedRecords, loc),
		Packages:        buildPackageRows(sortedPkgs, loc),
		Correlations:    buildCorrelationRows(corrs, loc),
		RejectedTotal:   d.RejectedTotal,
		Rejected:        buildRejectedRows(d.Rejected),
	}
}

func buildRecordRows(records []hermes.Record, loc *time.Location) []recordRow {
	rows := make([]recordRow, len(records))
	for i, r := range records {
		rows[i] = recordRow{
			Decision: cmp.Or(r.TriageDecision, "—"),
			Rule:     cmp.Or(r.TriageRule, "—"),
			Source:   cmp.Or(r.Source, "—"),
			Unit:     cmp.Or(r.Unit, "—"),
			Host:     cmp.Or(r.Host, "—"),
			Count:    effectiveCount(r),
			LastTime: formatTime(r.Time, loc),
			Extras:   formatRecordExtras(r),
		}
	}
	return rows
}

func buildPackageRows(pkgs []PackageActivity, loc *time.Location) []packageRow {
	rows := make([]packageRow, len(pkgs))
	for i, p := range pkgs {
		rows[i] = packageRow{
			Time:   formatTime(p.Time, loc),
			Source: string(p.Source),
			Action: cmp.Or(p.Action, "—"),
			Detail: cmp.Or(p.Detail, "—"),
		}
	}
	return rows
}

func buildCorrelationRows(corrs []Correlation, loc *time.Location) []correlationRow {
	rows := make([]correlationRow, len(corrs))
	for i, c := range corrs {
		rows[i] = correlationRow{
			IncidentTime: formatTime(c.IncidentTime, loc),
			Decision:     c.Decision,
			Unit:         cmp.Or(c.IncidentUnit, "—"),
			Rule:         cmp.Or(c.IncidentRule, "—"),
			Delta:        c.Delta.Truncate(time.Second).String(),
			PackageTime:  formatTime(c.Package.Time, loc),
			PackageSrc:   string(c.Package.Source),
			PackageInfo:  cmp.Or(c.Package.Detail, "—"),
		}
	}
	return rows
}

func buildRejectedRows(rejected []hermes.RejectedRecord) []rejectedRow {
	rows := make([]rejectedRow, len(rejected))
	for i, r := range rejected {
		sample := r.Raw
		if sample == "" && len(r.Event) > 0 {
			sample = string(r.Event)
		}
		rows[i] = rejectedRow{
			Line:   r.Line,
			Stage:  cmp.Or(r.Stage, "—"),
			Error:  cmp.Or(r.Error, "—"),
			Sample: cmp.Or(sample, "—"),
		}
	}
	return rows
}

func sortRecords(records []hermes.Record) []hermes.Record {
	sorted := slices.Clone(records)
	slices.SortFunc(sorted, func(a, b hermes.Record) int {
		return cmp.Or(
			cmp.Compare(decisionRank(a.TriageDecision), decisionRank(b.TriageDecision)),
			cmp.Compare(effectiveCount(b), effectiveCount(a)),
			b.Time.Compare(a.Time),
			cmp.Compare(a.Source, b.Source),
			cmp.Compare(a.Unit, b.Unit),
			cmp.Compare(a.TriageRule, b.TriageRule),
		)
	})
	return sorted
}

func sortPackages(pkgs []PackageActivity) []PackageActivity {
	sorted := slices.Clone(pkgs)
	slices.SortFunc(sorted, func(a, b PackageActivity) int {
		return cmp.Or(
			b.Time.Compare(a.Time),
			cmp.Compare(string(a.Source), string(b.Source)),
			cmp.Compare(a.Detail, b.Detail),
		)
	})
	return sorted
}

func decisionRank(decision string) int {
	switch decision {
	case "quarantine":
		return 0
	case "human_review":
		return 1
	case "auto_ok":
		return 2
	default:
		return 3
	}
}

func effectiveCount(r hermes.Record) int64 {
	if r.HasCount {
		return r.Count
	}
	return 1
}

func formatConservation(hasSummary bool, sum hermes.Summary) string {
	if !hasSummary {
		return "indisponível"
	}
	if sum.Conserved() {
		return "OK"
	}
	return "divergente"
}

func formatRecordExtras(r hermes.Record) string {
	var parts []string
	if r.Evicted {
		parts = append(parts, "evicted")
	}
	if r.TriageReason != "" {
		parts = append(parts, r.TriageReason)
	}
	if r.Msg != "" {
		parts = append(parts, r.Msg)
	}
	if len(r.Metrics) > 0 {
		keys := make([]string, 0, len(r.Metrics))
		for k := range r.Metrics {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%v", k, r.Metrics[k]))
		}
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, "; ")
}

func formatTime(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return "—"
	}
	return t.In(loc).Format(time.RFC3339)
}

func formatWindow(since, until time.Time, loc *time.Location) string {
	if since.IsZero() && until.IsZero() {
		return "sem filtro de período"
	}
	return fmt.Sprintf("%s → %s", formatTime(since, loc), formatTime(until, loc))
}

func formatExitStatus(code int) string {
	switch code {
	case 0:
		return "0 (OK)"
	case 1:
		return "1 (OK com rejeições)"
	default:
		return fmt.Sprintf("%d", code)
	}
}
