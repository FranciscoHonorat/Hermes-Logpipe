package archtest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/FranciscoHonorat/logpipe/internal/apt"
	"github.com/FranciscoHonorat/logpipe/internal/dpkg"
	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/fanin"
	"github.com/FranciscoHonorat/logpipe/internal/hermes"
	"github.com/FranciscoHonorat/logpipe/internal/journald"
	"github.com/FranciscoHonorat/logpipe/internal/report"
)

func assertCanonicalEvent(t *testing.T, ev event.Event, expectedSource event.Source) {
	t.Helper()

	require.NoError(t, ev.Validate())
	assert.Equal(t, expectedSource, ev.Source)
	assert.Equal(t, time.UTC, ev.Time.Location(), "every producer must emit UTC timestamps (ADR 0004)")
	assert.True(t, utf8.ValidString(ev.Msg), "msg must always be valid UTF-8 (ADR 0005)")
	assert.True(t, utf8.ValidString(ev.Unit), "unit must always be valid UTF-8")
	assert.True(t, utf8.ValidString(ev.Host), "host must always be valid UTF-8")

	var buf bytes.Buffer
	require.NoError(t, event.WriteJSONL(&buf, ev))
	out := buf.String()
	require.True(t, strings.HasSuffix(out, "\n"), "WriteJSONL must terminate with newline")
	trimmed := strings.TrimSuffix(out, "\n")
	assert.NotContains(t, trimmed, "\n", "JSONL record must be strictly single-line")
	assert.NotContains(t, trimmed, "\r", "JSONL record must not contain raw carriage returns")

	var wire map[string]any
	require.NoError(t, json.Unmarshal([]byte(trimmed), &wire))
	wireTime, ok := wire["time"].(string)
	require.True(t, ok)
	assert.True(t, strings.HasSuffix(wireTime, "Z"), "wire time %q must be UTC with Z suffix", wireTime)

	var decoded event.Event
	require.NoError(t, json.Unmarshal([]byte(trimmed), &decoded))
	assert.True(t, ev.Time.Equal(decoded.Time))
	assert.Equal(t, time.UTC, decoded.Time.Location())
	assert.Equal(t, ev.Source, decoded.Source)
	assert.Equal(t, ev.Host, decoded.Host)
	assert.Equal(t, ev.Unit, decoded.Unit)
	assert.Equal(t, ev.Priority, decoded.Priority)
	assert.Equal(t, ev.Msg, decoded.Msg)
	assert.Equal(t, ev.Cursor, decoded.Cursor)
}

func assertMarkdownTableColumnsConsistent(t *testing.T, md string) {
	t.Helper()

	expectedPipes := 0
	for lineNum, rawLine := range strings.Split(md, "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "|") {
			expectedPipes = 0
			continue
		}
		unescaped := strings.ReplaceAll(line, `\|`, "")
		pipeCount := strings.Count(unescaped, "|")
		if expectedPipes == 0 {
			expectedPipes = pipeCount
			continue
		}
		assert.Equalf(t, expectedPipes, pipeCount,
			"markdown table column count drift at line %d: %q", lineNum+1, rawLine)
	}
}

type staticProducer struct {
	events []event.Event
}

func (p staticProducer) Produce(_ context.Context, emit func(event.Event) error) error {
	for _, ev := range p.events {
		if err := emit(ev); err != nil {
			return err
		}
	}
	return nil
}

func buildWindowProbeEvents(src event.Source, since, until time.Time, insideCount int) (events []event.Event, outOfWindow int64) {
	boundaryTimes := []time.Time{
		since.Add(-time.Nanosecond), // excluded
		since,                       // included (inclusive start)
		until.Add(-time.Nanosecond), // included
		until,                       // excluded (exclusive end)
		until.Add(time.Minute),      // excluded
	}

	events = make([]event.Event, 0, len(boundaryTimes)+insideCount)
	for i, ts := range boundaryTimes {
		if ts.Before(since) || !ts.Before(until) {
			outOfWindow++
		}
		events = append(events, event.Event{
			Time:     ts,
			Source:   src,
			Host:     "host-a",
			Unit:     string(src),
			Priority: event.Info,
			Msg:      fmt.Sprintf("boundary-%d", i),
		})
	}
	for i := range insideCount {
		events = append(events, event.Event{
			Time:     since.Add(time.Duration(i+1) * time.Second),
			Source:   src,
			Host:     "host-a",
			Unit:     string(src),
			Priority: event.Info,
			Msg:      fmt.Sprintf("inside-%d", i),
		})
	}
	return events, outOfWindow
}

// TestInvariantZeroValueNeverEmitsEmerg enforces ADR 0003:
// zero-value PriorityLevel must mean absent (never syslog 0 = emerg),
// and all 8 syslog codes 0..7 must round-trip bijectively.
func TestInvariantZeroValueNeverEmitsEmerg(t *testing.T) {
	t.Parallel()

	var zeroPriority event.PriorityLevel
	assert.Equal(t, event.PrioridadeAusente, zeroPriority)
	assert.False(t, zeroPriority.IsSet())
	code, ok := zeroPriority.SyslogCode()
	assert.False(t, ok)
	assert.Zero(t, code)

	ev := event.Event{
		Time:   time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC),
		Source: event.SourceJournald,
		Host:   "host-a",
		Unit:   "systemd",
		Msg:    "message without priority",
	}
	raw, err := ev.MarshalJSON()
	require.NoError(t, err)

	var wire map[string]any
	require.NoError(t, json.Unmarshal(raw, &wire))
	assert.NotContains(t, wire, "priority", "zero-value Priority must omit wire priority")
	assert.NotContains(t, wire, "level", "zero-value Priority must omit wire level")

	for syslogCode := 0; syslogCode <= 7; syslogCode++ {
		lvl, err := event.FromSyslogCode(syslogCode)
		require.NoError(t, err)
		assert.True(t, lvl.IsSet())

		gotCode, ok := lvl.SyslogCode()
		require.True(t, ok)
		assert.Equal(t, syslogCode, gotCode)

		e := event.Event{
			Time:     time.Date(2026, 12, 23, 10, 0, syslogCode, 0, time.UTC),
			Source:   event.SourceJournald,
			Host:     "host-a",
			Unit:     "kernel",
			Priority: lvl,
			Msg:      "priority roundtrip",
		}
		line, err := e.MarshalJSON()
		require.NoError(t, err)

		var decoded event.Event
		require.NoError(t, json.Unmarshal(line, &decoded))
		assert.Equal(t, e.Priority, decoded.Priority)
		assert.Equal(t, e.Level(), decoded.Level())
		decodedCode, decodedOK := decoded.Priority.SyslogCode()
		require.True(t, decodedOK)
		assert.Equal(t, syslogCode, decodedCode)
	}
}

// TestInvariantCanonicalContractAcrossAllRealFixtures verifies ADRs 0003, 0004, 0005, and 0006
// across every real anonymized Ubuntu log fixture in testdata/.
func TestInvariantCanonicalContractAcrossAllRealFixtures(t *testing.T) {
	t.Parallel()
	ws := loadWorkspace(t)
	brt := time.FixedZone("BRT", -3*3600)

	fixtures := []struct {
		name           string
		file           string
		expectedSource event.Source
		parse          func(ctx context.Context, r io.Reader, emit func(event.Event) error) error
		extraCheck     func(t *testing.T, ev event.Event)
	}{
		{
			name:           "journald",
			file:           "journald.jsonl",
			expectedSource: event.SourceJournald,
			parse: func(ctx context.Context, r io.Reader, emit func(event.Event) error) error {
				return journald.ParseStream(ctx, r, emit, nil)
			},
			extraCheck: func(t *testing.T, ev event.Event) {
				assert.NotEmpty(t, ev.Cursor, "journald events must preserve cursor for checkpointing")
			},
		},
		{
			name:           "dpkg",
			file:           "dpkg.log",
			expectedSource: event.SourceDpkg,
			parse: func(ctx context.Context, r io.Reader, emit func(event.Event) error) error {
				return dpkg.ParseStream(ctx, r, "fixture-host", brt, emit, nil)
			},
			extraCheck: func(t *testing.T, ev event.Event) {
				assert.Equal(t, "dpkg", ev.Unit)
				assert.Empty(t, ev.Cursor)
			},
		},
		{
			name:           "apt_history",
			file:           "apt-history.log",
			expectedSource: event.SourceApt,
			parse: func(ctx context.Context, r io.Reader, emit func(event.Event) error) error {
				return apt.ParseStream(ctx, r, "fixture-host", brt, emit, nil)
			},
			extraCheck: func(t *testing.T, ev event.Event) {
				assert.Equal(t, "apt", ev.Unit)
				assert.Empty(t, ev.Cursor)
				if strings.Contains(ev.Msg, "error=") {
					assert.Equal(t, event.Err, ev.Priority, "apt blocks with Error must escalate to err priority (ADR 0006)")
				}
			},
		},
	}

	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// #nosec G304 -- reading static repository test fixture from testdata/.
			f, err := os.Open(filepath.Join(ws.root, "testdata", tc.file))
			require.NoError(t, err)
			defer func() { _ = f.Close() }()

			var count int
			err = tc.parse(context.Background(), f, func(ev event.Event) error {
				assertCanonicalEvent(t, ev, tc.expectedSource)
				tc.extraCheck(t, ev)
				count++
				return nil
			})
			require.NoError(t, err)
			assert.Positivef(t, count, "expected real events from testdata/%s", tc.file)
		})
	}
}

// TestInvariantJSONLNoHTMLEscapingAndSingleLine enforces ADR 0003:
// common Linux log literals (<none>, &, >) must not be HTML-escaped and
// adversarial newlines must never break single-line JSONL framing.
func TestInvariantJSONLNoHTMLEscapingAndSingleLine(t *testing.T) {
	t.Parallel()

	brt := time.FixedZone("BRT", -3*3600)
	ev := event.Event{
		Time:     time.Date(2026, 12, 23, 22, 30, 0, 123456000, brt),
		Source:   event.SourceDpkg,
		Host:     "host-a",
		Unit:     "dpkg",
		Priority: event.Info,
		Msg:      "install pkg:amd64 <none> 1.2.3 & line1\nline2\rline3",
	}

	var buf bytes.Buffer
	require.NoError(t, event.WriteJSONL(&buf, ev))
	out := buf.String()

	assert.Equal(t, 1, strings.Count(out, "\n"), "WriteJSONL must emit exactly one newline")
	assert.Contains(t, out, "<none>", "HTML characters must not be escaped to \\u003c")
	assert.NotContains(t, out, `\u003c`)
	assert.NotContains(t, out, `\u003e`)
	assert.NotContains(t, out, `\u0026`)
	assert.Contains(t, out, `"time":"2026-12-24T01:30:00.123456Z"`, "non-UTC time must serialize in UTC")

	var decoded event.Event
	require.NoError(t, json.Unmarshal([]byte(out), &decoded))
	assert.Equal(t, ev.Msg, decoded.Msg)
	assert.True(t, ev.Time.Equal(decoded.Time))
	assert.Equal(t, time.UTC, decoded.Time.Location())
}

// TestInvariantFanInConservationAndWindowBoundary verifies ADR 0007:
// 1. Conservation: Total + Filtered == total emitted across all concurrent producers.
// 2. Half-open window [Since, Until): Since is inclusive, Until is exclusive.
// 3. Serialized delivery: consume is never invoked concurrently.
func TestInvariantFanInConservationAndWindowBoundary(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	window := fanin.Window{Since: since, Until: until}

	specs := []struct {
		source event.Source
		inside int
	}{
		{source: event.SourceJournald, inside: 100},
		{source: event.SourceDpkg, inside: 75},
		{source: event.SourceApt, inside: 50},
	}

	producers := make([]fanin.NamedProducer, 0, len(specs))
	var totalEmitted, expectedFiltered int64
	for _, spec := range specs {
		evs, filtered := buildWindowProbeEvents(spec.source, since, until, spec.inside)
		totalEmitted += int64(len(evs))
		expectedFiltered += filtered
		producers = append(producers, fanin.NamedProducer{
			Name:     string(spec.source),
			Producer: staticProducer{events: evs},
		})
	}

	var inConsume atomic.Int32
	var concurrentOverlap atomic.Bool
	var consumedCount int64

	stats, err := fanin.Run(context.Background(), producers, fanin.Options{
		Window:     window,
		BufferSize: 16,
	}, func(ev event.Event) error {
		if inConsume.Add(1) > 1 {
			concurrentOverlap.Store(true)
		}
		defer inConsume.Add(-1)

		assert.True(t, window.Contains(ev.Time), "consumed event %v must lie inside [Since, Until)", ev.Time)
		assert.False(t, ev.Time.Before(since), "event before Since must never reach consumer")
		assert.True(t, ev.Time.Before(until), "event at or after Until must never reach consumer")
		consumedCount++
		return nil
	})
	require.NoError(t, err)

	assert.False(t, concurrentOverlap.Load(), "fanin consume callback must be strictly serialized")
	assert.Equal(t, consumedCount, stats.Total)
	assert.Equal(t, expectedFiltered, stats.Filtered)
	assert.Equal(t, totalEmitted, stats.Total+stats.Filtered, "conservation law: Total + Filtered must equal emitted count")

	var sumBySource int64
	for _, c := range stats.BySource {
		sumBySource += c
	}
	assert.Equal(t, stats.Total, sumBySource, "sum of BySource must equal Total")
}

// TestInvariantOfflineHTMLAndMarkdownSafety enforces ADR 0007:
// untrusted log messages must never inject raw HTML/XSS or break Markdown tables,
// HTML must have zero external assets, and both formats must render pipeline health.
func TestInvariantOfflineHTMLAndMarkdownSafety(t *testing.T) {
	t.Parallel()

	xssPayload := `<script>alert("xss")</script><img src=x onerror=alert(1)>`
	mdInjection := "bad | pipe\n| injected | row |"
	t0 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	data := report.Data{
		Host:        "host-a",
		ConfigPath:  "configs/resumo.yaml",
		GeneratedAt: t0.Add(time.Hour),
		WindowSince: t0.Add(-12 * time.Hour),
		WindowUntil: t0.Add(12 * time.Hour),
		Location:    time.UTC,
		ExitCode:    1,
		HasSummary:  true,
		Summary: hermes.Summary{
			Read:         500,
			Emitted:      2,
			Dropped:      497,
			Errored:      1,
			ElapsedMS:    42.5,
			EventsPerSec: 11764.7,
		},
		IngestTotal: 500,
		Records: []hermes.Record{
			{
				Time:           t0,
				Source:         "journald",
				Unit:           "ssh.service",
				TriageDecision: "quarantine",
				TriageRule:     "auth_failure",
				TriageReason:   xssPayload,
				Msg:            xssPayload + " " + mdInjection,
				Count:          3,
				HasCount:       true,
			},
		},
		RejectedTotal: 1,
		Rejected: []hermes.RejectedRecord{
			{Stage: "parse", Error: xssPayload + " | " + mdInjection},
		},
	}

	var htmlBuf bytes.Buffer
	require.NoError(t, report.RenderHTML(&htmlBuf, data))
	htmlOut := htmlBuf.String()

	assert.NotContains(t, htmlOut, `<script>alert("xss")</script>`, "raw <script> must be HTML-escaped")
	assert.NotContains(t, htmlOut, `<img src=x onerror=alert(1)>`, "raw <img> tag must be HTML-escaped")
	assert.Contains(t, htmlOut, `&lt;script&gt;`, "escaped payload should remain visible for investigation")

	lowerHTML := strings.ToLower(htmlOut)
	for _, externalRef := range []string{`href="http://`, `href="https://`, `src="http://`, `src="https://`, `url(http://`, `url(https://`} {
		assert.NotContainsf(t, lowerHTML, externalRef, "HTML report must stay 100%% offline (found %q)", externalRef)
	}

	var mdBuf bytes.Buffer
	require.NoError(t, report.RenderMarkdown(&mdBuf, data))
	mdOut := mdBuf.String()

	assertMarkdownTableColumnsConsistent(t, mdOut)

	for _, metric := range []string{"500", "497", "42.5"} {
		assert.Contains(t, htmlOut, metric)
		assert.Contains(t, mdOut, metric)
	}
}

// TestInvariantCorrelatePackagesWindowSemantics verifies causality and boundaries:
// a package change at Tp correlates with a non-package quarantine/human_review record at Tr
// iff Tp <= Tr and Tr - Tp <= window.
func TestInvariantCorrelatePackagesWindowSemantics(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	win := 30 * time.Minute

	pkgs := []report.PackageActivity{
		{Time: base.Add(-31 * time.Minute), Source: event.SourceDpkg, Action: "upgrade", Detail: "too-old"},
		{Time: base.Add(-30 * time.Minute), Source: event.SourceDpkg, Action: "upgrade", Detail: "exact-boundary"},
		{Time: base.Add(-10 * time.Minute), Source: event.SourceApt, Action: "install", Detail: "within-window"},
		{Time: base, Source: event.SourceDpkg, Action: "remove", Detail: "same-instant"},
		{Time: base.Add(time.Second), Source: event.SourceDpkg, Action: "install", Detail: "future-must-not-correlate"},
	}

	records := []hermes.Record{
		{
			Time:           base,
			Source:         "journald",
			Unit:           "nginx.service",
			TriageDecision: "quarantine",
			TriageRule:     "service_failure",
		},
		{
			Time:           base,
			Source:         "journald",
			Unit:           "cron.service",
			TriageDecision: "auto_ok",
		},
		{
			Time:           base,
			Source:         "apt",
			Unit:           "apt",
			TriageDecision: "human_review",
			TriageRule:     "apt_transaction",
		},
	}

	corrs := report.CorrelatePackages(records, pkgs, win)
	require.Len(t, corrs, 3, "only the 3 in-window preceding packages for the non-package quarantine record should correlate")

	var matchedDetails []string
	for _, c := range corrs {
		assert.Equal(t, "nginx.service", c.IncidentUnit)
		assert.Equal(t, "quarantine", c.Decision)
		assert.False(t, c.Package.Time.After(c.IncidentTime), "future package change must never correlate")
		assert.GreaterOrEqual(t, c.Delta, time.Duration(0), "correlation delta must be non-negative")
		assert.LessOrEqual(t, c.Delta, win, "package change outside window must never correlate")
		assert.Equal(t, c.IncidentTime.Sub(c.Package.Time), c.Delta, "delta must equal IncidentTime - Package.Time")
		matchedDetails = append(matchedDetails, c.Package.Detail)
	}
	assert.ElementsMatch(t, []string{"exact-boundary", "within-window", "same-instant"}, matchedDetails)
}

// TestInvariantAtomicReportWriteLeavesNoTempFiles verifies ADR 0007:
// report.WriteFiles writes atomically and leaves only relatorio.md and relatorio.html.
func TestInvariantAtomicReportWriteLeavesNoTempFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	paths, err := report.WriteFiles(dir, report.Data{
		Host:        "host-a",
		ConfigPath:  "configs/resumo.yaml",
		GeneratedAt: now,
		WindowSince: now.Add(-24 * time.Hour),
		WindowUntil: now,
		Location:    time.UTC,
		HasSummary:  true,
	})
	require.NoError(t, err)

	assert.Equal(t, filepath.Join(dir, report.MarkdownFilename), paths.Markdown)
	assert.Equal(t, filepath.Join(dir, report.HTMLFilename), paths.HTML)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	assert.ElementsMatch(t, []string{report.MarkdownFilename, report.HTMLFilename}, names,
		"atomic write must leave no temporary files behind")
}
