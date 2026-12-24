package report_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/hermes"
	"github.com/FranciscoHonorat/logpipe/internal/report"
)

func sampleData() report.Data {
	base := time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC)
	return report.Data{
		Host:        "ubuntu-workstation",
		ConfigPath:  "configs/resumo.yaml",
		GeneratedAt: base.Add(24*time.Hour + 5*time.Minute),
		WindowSince: base,
		WindowUntil: base.Add(24 * time.Hour),
		Location:    time.UTC,
		ExitCode:    1,
		HasSummary:  true,
		Summary: hermes.Summary{
			Read:         1250,
			Emitted:      3,
			Dropped:      1246,
			Errored:      1,
			Generated:    0,
			ElapsedMS:    42.75,
			EventsPerSec: 29239.76,
			Buffer:       64,
			Workers:      2,
			GOMAXPROCS:   8,
		},
		IngestTotal:    1250,
		IngestFiltered: 340,
		IngestBySource: map[event.Source]int64{
			event.SourceJournald: 1200,
			event.SourceDpkg:     45,
			event.SourceApt:      5,
		},
		ParseErrors: 2,
		Records: []hermes.Record{
			{
				Time:           base.Add(9*time.Hour + 20*time.Minute),
				Source:         "journald",
				Host:           "ubuntu-workstation",
				Unit:           "nginx.service",
				TriageDecision: "human_review",
				TriageRule:     "service_failure",
				Count:          4,
				HasCount:       true,
			},
			{
				Time:           base.Add(9*time.Hour + 15*time.Minute),
				Source:         "journald",
				Host:           "ubuntu-workstation",
				Unit:           "kernel",
				TriageDecision: "quarantine",
				TriageRule:     "oom_or_segfault",
				Count:          2,
				HasCount:       true,
				Evicted:        true,
				Metrics:        map[string]any{"p95_latency_ms": 285.5},
			},
			{
				Time:           base.Add(9*time.Hour + 5*time.Minute),
				Source:         "apt",
				Host:           "ubuntu-workstation",
				Unit:           "apt",
				TriageDecision: "human_review",
				TriageRule:     "apt_transaction",
				Count:          1,
				HasCount:       true,
			},
		},
		RejectedTotal: 1,
		Rejected: []hermes.RejectedRecord{
			{
				Line:  18,
				Stage: "parse",
				Error: "invalid json",
				Raw:   "corrupted line",
			},
		},
		PackageActivity: []report.PackageActivity{
			{
				Time:   base.Add(9*time.Hour + 5*time.Minute),
				Source: event.SourceApt,
				Action: "upgrade",
				Detail: "cmd=apt-get upgrade; upgrade=nginx:amd64 (1.24, 1.26)",
			},
			{
				Time:   base.Add(9*time.Hour + 6*time.Minute),
				Source: event.SourceDpkg,
				Action: "upgrade",
				Detail: "upgrade nginx:amd64 1.24 1.26",
			},
			{
				Time:   base.Add(2 * time.Hour),
				Source: event.SourceDpkg,
				Action: "install",
				Detail: "install curl:amd64 8.5.0",
			},
		},
	}
}

func TestCorrelatePackagesMatchesWindowBeforeIncidentOnly(t *testing.T) {
	base := time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC)
	records := []hermes.Record{
		{
			Time:           base,
			Source:         "journald",
			Unit:           "nginx.service",
			TriageDecision: "human_review",
			TriageRule:     "service_failure",
		},
		{
			Time:           base,
			Source:         "apt",
			Unit:           "apt",
			TriageDecision: "human_review",
			TriageRule:     "apt_transaction",
		},
		{
			Time:           base,
			Source:         "journald",
			Unit:           "snapd.service",
			TriageDecision: "auto_ok",
		},
	}
	pkgs := []report.PackageActivity{
		{Time: base.Add(-40 * time.Minute), Source: event.SourceDpkg, Action: "upgrade", Detail: "too old"},
		{Time: base.Add(-10 * time.Minute), Source: event.SourceApt, Action: "upgrade", Detail: "in window apt"},
		{Time: base.Add(-5 * time.Minute), Source: event.SourceDpkg, Action: "upgrade", Detail: "in window dpkg"},
		{Time: base.Add(2 * time.Minute), Source: event.SourceDpkg, Action: "install", Detail: "after incident"},
	}

	corrs := report.CorrelatePackages(records, pkgs, 30*time.Minute)
	require.Len(t, corrs, 2)
	assert.Equal(t, "nginx.service", corrs[0].IncidentUnit)
	assert.Equal(t, "in window dpkg", corrs[0].Package.Detail)
	assert.Equal(t, 5*time.Minute, corrs[0].Delta)
	assert.Equal(t, "in window apt", corrs[1].Package.Detail)
	assert.Equal(t, 10*time.Minute, corrs[1].Delta)
}

func TestRenderMarkdownIncludesHealthOrderingCorrelationAndEscaping(t *testing.T) {
	data := sampleData()
	data.Records[0].Unit = "svc|with\nnewline"
	origOrder := data.Records[0].TriageDecision

	var buf bytes.Buffer
	require.NoError(t, report.RenderMarkdown(&buf, data))
	md := buf.String()

	// Caller's slice must not be mutated.
	assert.Equal(t, origOrder, data.Records[0].TriageDecision)

	// Mandatory pipeline health metrics.
	for _, want := range []string{
		"ubuntu-workstation",
		"Saúde do Pipeline",
		"1250",
		"1246",
		"42.75",
		"29239.76",
		"journald",
		"dpkg",
		"apt",
	} {
		assert.Contains(t, md, want)
	}

	// Quarantine must appear before human_review in the occurrences table.
	idxQuarantine := strings.Index(md, "oom_or_segfault")
	idxReview := strings.Index(md, "service_failure")
	require.Positive(t, idxQuarantine)
	require.Positive(t, idxReview)
	assert.Less(t, idxQuarantine, idxReview)

	// Extra metric & evicted indicator present.
	assert.Contains(t, md, "p95_latency_ms=285.5")
	assert.Contains(t, md, "evicted")

	// Package activity & temporal correlation present.
	assert.Contains(t, md, "upgrade nginx:amd64 1.24 1.26")
	assert.Contains(t, md, "Correlação")

	// Rejected records section present.
	assert.Contains(t, md, "corrupted line")

	// Pipe and newline must be escaped so Markdown table rows are intact.
	assert.Contains(t, md, `svc\|with newline`)
	assert.NotContains(t, md, "svc|with\nnewline")
}

func TestRenderHTMLOfflineAndXSSSafe(t *testing.T) {
	data := sampleData()
	xss := `<script>alert("xss")</script>`
	data.Host = xss
	data.Records[0].Unit = xss
	data.PackageActivity[0].Detail = xss
	data.Rejected[0].Raw = xss

	var buf bytes.Buffer
	require.NoError(t, report.RenderHTML(&buf, data))
	htmlOut := buf.String()

	assert.Contains(t, htmlOut, "<!DOCTYPE html>")
	assert.Contains(t, htmlOut, "<style>")
	// Must be strictly offline with no external assets.
	assert.NotContains(t, htmlOut, "http://")
	assert.NotContains(t, htmlOut, "https://")

	// Mandatory pipeline health section & metrics.
	assert.Contains(t, htmlOut, "Saúde do Pipeline")
	assert.Contains(t, htmlOut, "1250")
	assert.Contains(t, htmlOut, "42.75")
	assert.Contains(t, htmlOut, "29239.76")
	assert.Contains(t, htmlOut, "oom_or_segfault")
	assert.Contains(t, htmlOut, "Correlação")

	// XSS payload must be escaped everywhere.
	assert.NotContains(t, htmlOut, xss)
	assert.Contains(t, htmlOut, "&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;")
}

func TestRenderEmptyState(t *testing.T) {
	base := time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC)
	empty := report.Data{
		Host:        "clean-host",
		WindowSince: base,
		WindowUntil: base.Add(24 * time.Hour),
		HasSummary:  true,
		Summary:     hermes.Summary{Read: 0, Emitted: 0, Dropped: 0, Errored: 0},
	}

	var mdBuf, htmlBuf bytes.Buffer
	require.NoError(t, report.RenderMarkdown(&mdBuf, empty))
	require.NoError(t, report.RenderHTML(&htmlBuf, empty))

	assert.Contains(t, mdBuf.String(), "Nenhuma ocorrência")
	assert.Contains(t, htmlBuf.String(), "Nenhuma ocorrência")
	assert.Contains(t, mdBuf.String(), "Saúde do Pipeline")
	assert.Contains(t, htmlBuf.String(), "Saúde do Pipeline")
}

func TestWriteFilesCreatesDirAndWritesAtomically(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "nested", "2026-10-08")
	paths, err := report.WriteFiles(outDir, sampleData())
	require.NoError(t, err)

	assert.Equal(t, filepath.Join(outDir, report.MarkdownFilename), paths.Markdown)
	assert.Equal(t, filepath.Join(outDir, report.HTMLFilename), paths.HTML)

	// #nosec G304 -- reading temp files created by this test.
	mdBytes, err := os.ReadFile(paths.Markdown)
	require.NoError(t, err)
	assert.Contains(t, string(mdBytes), "Saúde do Pipeline")

	// #nosec G304 -- reading temp files created by this test.
	htmlBytes, err := os.ReadFile(paths.HTML)
	require.NoError(t, err)
	assert.Contains(t, string(htmlBytes), "<!DOCTYPE html>")

	// No leftover temporary files.
	entries, err := os.ReadDir(outDir)
	require.NoError(t, err)
	assert.Len(t, entries, 2)
}

func TestWriteFilesInvalidDirFails(t *testing.T) {
	_, err := report.WriteFiles("   ", sampleData())
	require.ErrorIs(t, err, report.ErrInvalidOutputDir)
}

func TestRenderEdgeCasesDecisionsConservationAndRejectedEventJSON(t *testing.T) {
	base := time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC)
	brt := time.FixedZone("BRT", -3*3600)

	data := report.Data{
		Host:       "edge-host",
		Location:   brt,
		ExitCode:   2,
		HasSummary: true,
		Summary:    hermes.Summary{Read: 10, Emitted: 1, Dropped: 1, Errored: 0}, // intentionally non-conserved
		Records: []hermes.Record{
			{Time: base, Source: "journald", Unit: "a.service", TriageDecision: "auto_ok", TriageReason: "routine", Msg: "ok"},
			{Time: base, Source: "journald", Unit: "b.service", TriageDecision: "custom_state"},
		},
		RejectedTotal: 1,
		Rejected: []hermes.RejectedRecord{
			{Line: 7, Stage: "filter", Error: "bad field", Event: []byte(`{"unit":"u"}`)},
		},
	}

	var mdBuf, htmlBuf bytes.Buffer
	require.NoError(t, report.RenderMarkdown(&mdBuf, data))
	require.NoError(t, report.RenderHTML(&htmlBuf, data))

	assert.Contains(t, mdBuf.String(), "divergente")
	assert.Contains(t, mdBuf.String(), "sem filtro de período")
	assert.Contains(t, mdBuf.String(), `{"unit":"u"}`)
	assert.Contains(t, mdBuf.String(), "routine; ok")
	assert.Contains(t, htmlBuf.String(), "badge-ok")
	assert.Contains(t, htmlBuf.String(), "badge-neutral")
	assert.Contains(t, htmlBuf.String(), "-03:00")

	// Also verify missing summary shows "indisponível" and CorrelatePackages handles default/empty inputs.
	data.HasSummary = false
	mdBuf.Reset()
	require.NoError(t, report.RenderMarkdown(&mdBuf, data))
	assert.Contains(t, mdBuf.String(), "indisponível")

	assert.Nil(t, report.CorrelatePackages(nil, nil, 0))
	assert.Empty(t, report.CorrelatePackages(
		[]hermes.Record{{Source: "journald", TriageDecision: "quarantine"}}, // zero timestamp
		[]report.PackageActivity{{Source: event.SourceApt}},                 // zero timestamp
		0,
	))
}

func BenchmarkRenderMarkdown(b *testing.B) {
	data := sampleData()
	var buf bytes.Buffer
	b.ReportAllocs()
	for b.Loop() {
		buf.Reset()
		if err := report.RenderMarkdown(&buf, data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRenderHTML(b *testing.B) {
	data := sampleData()
	var buf bytes.Buffer
	b.ReportAllocs()
	for b.Loop() {
		buf.Reset()
		if err := report.RenderHTML(&buf, data); err != nil {
			b.Fatal(err)
		}
	}
}
