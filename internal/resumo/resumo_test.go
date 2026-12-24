package resumo_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/FranciscoHonorat/logpipe/internal/fanin"
	"github.com/FranciscoHonorat/logpipe/internal/hermes"
	"github.com/FranciscoHonorat/logpipe/internal/report"
	"github.com/FranciscoHonorat/logpipe/internal/resumo"
)

func writeFakeScript(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	script := "#!/bin/sh\nset -eu\n" + body + "\n"
	// #nosec G306 -- test helper script must be executable by the current user.
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	return path
}

func TestResolveWindow(t *testing.T) {
	brt := time.FixedZone("BRT", -3*3600)
	now := time.Date(2026, 10, 9, 14, 30, 0, 0, brt)

	t.Run("defaults to yesterday in local timezone converted to UTC", func(t *testing.T) {
		w, err := resumo.ResolveWindow(now, "", "", "", brt)
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 10, 8, 3, 0, 0, 0, time.UTC), w.Since)
		assert.Equal(t, time.Date(2026, 10, 9, 3, 0, 0, 0, time.UTC), w.Until)
	})

	t.Run("explicit date covers full calendar day in loc", func(t *testing.T) {
		w, err := resumo.ResolveWindow(now, "2026-10-07", "", "", brt)
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 10, 7, 3, 0, 0, 0, time.UTC), w.Since)
		assert.Equal(t, time.Date(2026, 10, 8, 3, 0, 0, 0, time.UTC), w.Until)
	})

	t.Run("explicit since and until accept RFC3339, local datetime, and date", func(t *testing.T) {
		w, err := resumo.ResolveWindow(now, "", "2026-10-08T00:00:00Z", "2026-10-08 12:00:00", time.UTC)
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC), w.Since)
		assert.Equal(t, time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC), w.Until)

		w2, err := resumo.ResolveWindow(now, "", "2026-10-07", "2026-10-08", time.UTC)
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC), w2.Since)
		assert.Equal(t, time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC), w2.Until)
	})

	t.Run("rejects combining date with since or until", func(t *testing.T) {
		_, err := resumo.ResolveWindow(now, "2026-10-08", "2026-10-08T00:00:00Z", "", time.UTC)
		require.ErrorIs(t, err, resumo.ErrConflictingPeriod)
	})

	t.Run("rejects invalid timestamps and inverted windows", func(t *testing.T) {
		_, err := resumo.ResolveWindow(now, "not-a-date", "", "", time.UTC)
		require.ErrorIs(t, err, resumo.ErrInvalidPeriod)

		_, err = resumo.ResolveWindow(now, "", "bad-since", "", time.UTC)
		require.ErrorIs(t, err, resumo.ErrInvalidPeriod)

		_, err = resumo.ResolveWindow(now, "", "", "bad-until", time.UTC)
		require.ErrorIs(t, err, resumo.ErrInvalidPeriod)

		_, err = resumo.ResolveWindow(now, "", "2026-10-09T00:00:00Z", "2026-10-08T00:00:00Z", time.UTC)
		require.ErrorIs(t, err, fanin.ErrInvalidWindow)
	})
}

func TestExtractPackageActivity(t *testing.T) {
	ts := time.Date(2026, 10, 8, 9, 5, 0, 0, time.UTC)

	tests := []struct {
		name       string
		ev         event.Event
		wantOK     bool
		wantAction string
	}{
		{
			name:   "ignores journald events",
			ev:     event.Event{Time: ts, Source: event.SourceJournald, Msg: "started"},
			wantOK: false,
		},
		{
			name:       "captures dpkg upgrade",
			ev:         event.Event{Time: ts, Source: event.SourceDpkg, Msg: "upgrade sudo:amd64 1.9 2.0"},
			wantOK:     true,
			wantAction: "upgrade",
		},
		{
			name:       "captures dpkg remove",
			ev:         event.Event{Time: ts, Source: event.SourceDpkg, Msg: "remove nano:amd64 7.2 <none>"},
			wantOK:     true,
			wantAction: "remove",
		},
		{
			name:   "ignores noisy dpkg status intermediate lines",
			ev:     event.Event{Time: ts, Source: event.SourceDpkg, Msg: "status half-configured sudo:amd64 2.0"},
			wantOK: false,
		},
		{
			name:       "captures apt error transaction",
			ev:         event.Event{Time: ts, Source: event.SourceApt, Priority: event.Err, Msg: "cmd=apt-get upgrade; error=dpkg returned an error"},
			wantOK:     true,
			wantAction: "error",
		},
		{
			name:       "captures apt install transaction",
			ev:         event.Event{Time: ts, Source: event.SourceApt, Priority: event.Info, Msg: "cmd=apt-get install tofu; install=tofu:amd64 (1.13.1)"},
			wantOK:     true,
			wantAction: "install",
		},
		{
			name:       "captures generic apt transaction fallback",
			ev:         event.Event{Time: ts, Source: event.SourceApt, Priority: event.Info, Msg: "cmd=apt-get autoremove"},
			wantOK:     true,
			wantAction: "transaction",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pkg, ok := resumo.ExtractPackageActivity(tc.ev)
			assert.Equal(t, tc.wantOK, ok)
			if tc.wantOK {
				assert.Equal(t, tc.wantAction, pkg.Action)
				assert.Equal(t, tc.ev.Source, pkg.Source)
				assert.Equal(t, tc.ev.Msg, pkg.Detail)
			}
		})
	}
}

func TestRunEndToEndStreamsAllThreeProducersThroughHermesAndWritesReports(t *testing.T) {
	dir := t.TempDir()
	outDir := filepath.Join(dir, "reports")
	stdinCapture := filepath.Join(dir, "captured-stdin.jsonl")

	dpkgFile := filepath.Join(dir, "dpkg.log")
	require.NoError(t, os.WriteFile(dpkgFile, []byte(
		"2026-10-07 23:59:59 upgrade oldpkg:amd64 1.0 1.1\n"+
			"malformed-dpkg-line\n"+
			"2026-10-08 09:05:48 upgrade sudo:amd64 1.9 2.0\n"+
			"2026-10-08 09:05:49 status installed sudo:amd64 2.0\n",
	), 0o600))

	aptFile := filepath.Join(dir, "history.log")
	require.NoError(t, os.WriteFile(aptFile, []byte(
		"Start-Date: 2026-10-08  09:05:45\n"+
			"Commandline: apt-get upgrade -y\n"+
			"Upgrade: sudo:amd64 (1.9, 2.0)\n"+
			"End-Date: 2026-10-08  09:05:50\n",
	), 0o600))

	journalTs := time.Date(2026, 10, 8, 9, 15, 0, 0, time.UTC).UnixMicro()
	fakeJournalctl := writeFakeScript(t, "fake-journalctl", fmt.Sprintf(
		`printf '{"__REALTIME_TIMESTAMP":"%d","_HOSTNAME":"ubuntu","_SYSTEMD_UNIT":"sudo.service","PRIORITY":"3","MESSAGE":"authentication failure","__CURSOR":"c1"}\n'`,
		journalTs,
	))

	fakeHermes := writeFakeScript(t, "fake-hermes-pipe", `
cat > "`+stdinCapture+`"
printf '%s\n' '{"count":1,"host":"ubuntu","source":"journald","time":"2026-10-08T09:15:00Z","triage.decision":"human_review","triage.rule":"auth_failure","unit":"sudo.service"}'
printf '%s\n' '{"count":1,"host":"ubuntu","source":"apt","time":"2026-10-08T09:05:45Z","triage.decision":"human_review","triage.rule":"apt_transaction","unit":"apt"}'
printf '%s\n' '{"line":99,"stage":"parse","error":"sample rejected","raw":"bad"}' >&2
printf '%s\n' '{"summary":{"read":4,"emitted":2,"dropped":1,"errored":1,"generated":0,"elapsed_ms":3.2,"events_per_sec":1250,"buffer":64,"workers":1,"gomaxprocs":4}}' >&2
exit 1
`)

	window := fanin.Window{
		Since: time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		Until: time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC),
	}

	outcome, err := resumo.Run(context.Background(), resumo.Options{
		ConfigPath:          "configs/resumo.yaml",
		OutDir:              outDir,
		Window:              window,
		Location:            time.UTC,
		Host:                "ubuntu",
		HermesBinary:        fakeHermes,
		JournalctlBinary:    fakeJournalctl,
		DpkgPath:            dpkgFile,
		AptPath:             aptFile,
		PackageLogsOptional: false,
		Now:                 func() time.Time { return time.Date(2026, 10, 9, 0, 5, 0, 0, time.UTC) },
	})
	require.NoError(t, err)

	assert.Equal(t, 1, outcome.Hermes.ExitCode)
	assert.Equal(t, int64(4), outcome.Ingest.Total)
	assert.Equal(t, int64(1), outcome.Ingest.Filtered)
	assert.Equal(t, int64(1), outcome.ParseErrors)
	assert.Equal(t, filepath.Join(outDir, report.MarkdownFilename), outcome.Paths.Markdown)
	assert.Equal(t, filepath.Join(outDir, report.HTMLFilename), outcome.Paths.HTML)

	// #nosec G304 -- reading temp files created by this test.
	stdinData, err := os.ReadFile(stdinCapture)
	require.NoError(t, err)
	assert.Contains(t, string(stdinData), `"source":"journald"`)
	assert.Contains(t, string(stdinData), `"source":"dpkg"`)
	assert.Contains(t, string(stdinData), `"source":"apt"`)

	// #nosec G304 -- reading temp files created by this test.
	mdBytes, err := os.ReadFile(outcome.Paths.Markdown)
	require.NoError(t, err)
	md := string(mdBytes)
	assert.Contains(t, md, "Saúde do Pipeline")
	assert.Contains(t, md, "auth_failure")
	assert.Contains(t, md, "upgrade sudo:amd64 1.9 2.0")
	assert.Contains(t, md, "Correlação de Pacotes")

	// #nosec G304 -- reading temp files created by this test.
	htmlBytes, err := os.ReadFile(outcome.Paths.HTML)
	require.NoError(t, err)
	assert.Contains(t, string(htmlBytes), "<!DOCTYPE html>")
	assert.Contains(t, string(htmlBytes), "auth_failure")
}

func TestRunPreconditionsAndDefaultWindow(t *testing.T) {
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)

	t.Run("rejects empty output dir", func(t *testing.T) {
		_, err := resumo.Run(context.Background(), resumo.Options{ConfigPath: "resumo.yaml"})
		require.ErrorIs(t, err, report.ErrInvalidOutputDir)
	})

	t.Run("rejects invalid window before invoking hermes-pipe", func(t *testing.T) {
		_, err := resumo.Run(context.Background(), resumo.Options{
			ConfigPath: "resumo.yaml",
			OutDir:     t.TempDir(),
			Window:     fanin.Window{Since: now, Until: now},
		})
		require.ErrorIs(t, err, fanin.ErrInvalidWindow)
	})

	t.Run("defaults zero window to yesterday from Now clock", func(t *testing.T) {
		fakeHermes := writeFakeScript(t, "fake-hermes", `
cat > /dev/null
printf '%s\n' '{"summary":{"read":0,"emitted":0,"dropped":0,"errored":0,"generated":0}}' >&2
`)
		out, err := resumo.Run(context.Background(), resumo.Options{
			ConfigPath:      "resumo.yaml",
			OutDir:          t.TempDir(),
			Location:        time.UTC,
			DisableJournald: true,
			HermesBinary:    fakeHermes,
			Now:             func() time.Time { return now },
		})
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC), out.Window.Since)
		assert.Equal(t, time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC), out.Window.Until)
	})

	t.Run("rounds sub-second until up for journalctl while enforcing exact window", func(t *testing.T) {
		dir := t.TempDir()
		argsFile := filepath.Join(dir, "journalctl-args.txt")
		fakeJournalctl := writeFakeScript(t, "fake-journalctl", `printf '%s\n' "$@" > "`+argsFile+`"`)
		fakeHermes := writeFakeScript(t, "fake-hermes", `
cat > /dev/null
printf '%s\n' '{"summary":{"read":0,"emitted":0,"dropped":0,"errored":0,"generated":0}}' >&2
`)
		_, err := resumo.Run(context.Background(), resumo.Options{
			ConfigPath: "resumo.yaml",
			OutDir:     t.TempDir(),
			Window: fanin.Window{
				Since: time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
				Until: time.Date(2026, 10, 8, 12, 0, 0, 500_000_000, time.UTC),
			},
			Location:         time.UTC,
			JournalctlBinary: fakeJournalctl,
			HermesBinary:     fakeHermes,
		})
		require.NoError(t, err)
		// #nosec G304 -- reading temp file created by this test.
		rawArgs, err := os.ReadFile(argsFile)
		require.NoError(t, err)
		assert.Contains(t, string(rawArgs), "2026-10-08 12:00:01 UTC")
	})
}

func TestRunPropagatesHermesConfigFailureWithoutWritingReports(t *testing.T) {
	dir := t.TempDir()
	outDir := filepath.Join(dir, "reports")

	fakeHermes := writeFakeScript(t, "fake-hermes-pipe", `
printf '%s\n' 'invalid yaml' >&2
exit 2
`)

	_, err := resumo.Run(context.Background(), resumo.Options{
		ConfigPath:      "broken.yaml",
		OutDir:          outDir,
		DisableJournald: true,
		HermesBinary:    fakeHermes,
	})
	require.ErrorIs(t, err, hermes.ErrConfigInvalid)
	_, statErr := os.Stat(outDir)
	assert.ErrorIs(t, statErr, os.ErrNotExist)
}
