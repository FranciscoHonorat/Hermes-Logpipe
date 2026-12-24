package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/FranciscoHonorat/logpipe/internal/report"
)

func TestRunCLIUsageAndUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer

	assert.Equal(t, 2, run(context.Background(), nil, &stdout, &stderr))
	assert.Contains(t, stderr.String(), "resumo")

	stdout.Reset()
	stderr.Reset()
	assert.Equal(t, 0, run(context.Background(), []string{"--help"}, &stdout, &stderr))
	assert.Contains(t, stdout.String(), "logpipe resumo")

	stdout.Reset()
	stderr.Reset()
	assert.Equal(t, 2, run(context.Background(), []string{"desconhecido"}, &stdout, &stderr))
	assert.Contains(t, stderr.String(), "desconhecido")
}

func TestRunCLIResumoCommandGeneratesReports(t *testing.T) {
	dir := t.TempDir()
	outDir := filepath.Join(dir, "out")
	dpkgPath := filepath.Join(dir, "dpkg.log")
	require.NoError(t, os.WriteFile(dpkgPath, []byte("2026-10-08 10:00:00 install htop:amd64 3.3.0\n"), 0o600))

	fakeHermes := filepath.Join(dir, "fake-hermes")
	script := `#!/bin/sh
set -eu
cat > /dev/null
printf '%s\n' '{"count":1,"host":"test-host","source":"dpkg","time":"2026-10-08T10:00:00Z","triage.decision":"human_review","triage.rule":"dpkg_package_change","unit":"dpkg"}'
printf '%s\n' '{"summary":{"read":1,"emitted":1,"dropped":0,"errored":0,"generated":0,"elapsed_ms":1.0,"events_per_sec":1000,"buffer":64,"workers":1,"gomaxprocs":4}}' >&2
`
	// #nosec G306 -- test helper script must be executable by the current user.
	require.NoError(t, os.WriteFile(fakeHermes, []byte(script), 0o700))

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"resumo",
		"-c", "configs/resumo.yaml",
		"--out-dir", outDir,
		"--since", "2026-10-08T00:00:00Z",
		"--until", "2026-10-09T00:00:00Z",
		"--hermes-bin", fakeHermes,
		"--no-journald",
		"--dpkg-log", dpkgPath,
		"--apt-log", "",
		"--host", "test-host",
	}, &stdout, &stderr)

	assert.Equal(t, 0, code, "stderr: %s", stderr.String())
	assert.Contains(t, stdout.String(), filepath.Join(outDir, report.MarkdownFilename))
	assert.Contains(t, stdout.String(), filepath.Join(outDir, report.HTMLFilename))
	assert.FileExists(t, filepath.Join(outDir, report.MarkdownFilename))
	assert.FileExists(t, filepath.Join(outDir, report.HTMLFilename))
}

func TestRunCLIResumoErrorsAndHelp(t *testing.T) {
	t.Run("help flag exits 0", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		assert.Equal(t, 0, run(context.Background(), []string{"resumo", "--help"}, &stdout, &stderr))
		assert.Contains(t, stderr.String(), "-out-dir")
	})

	t.Run("unknown flag exits 2", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		assert.Equal(t, 2, run(context.Background(), []string{"resumo", "--nao-existe"}, &stdout, &stderr))
	})

	t.Run("unexpected positional arguments exit 2", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		assert.Equal(t, 2, run(context.Background(), []string{"resumo", "extra.yaml"}, &stdout, &stderr))
		assert.Contains(t, stderr.String(), "parâmetros posicionais inesperados")
	})

	t.Run("conflicting period flags exit 2", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{
			"resumo",
			"--date", "2026-10-08",
			"--since", "2026-10-08T00:00:00Z",
		}, &stdout, &stderr)
		assert.Equal(t, 2, code)
		assert.Contains(t, stderr.String(), "erro no período")
	})

	t.Run("runtime failure exits 1", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{
			"resumo",
			"--out-dir", t.TempDir(),
			"--no-journald",
			"--dpkg-log", "",
			"--apt-log", "",
			"--hermes-bin", filepath.Join(t.TempDir(), "missing-hermes"),
		}, &stdout, &stderr)
		assert.Equal(t, 1, code)
		assert.Contains(t, stderr.String(), "erro ao gerar resumo")
	})
}
