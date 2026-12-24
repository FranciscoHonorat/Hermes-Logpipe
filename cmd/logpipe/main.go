// Command logpipe is the local Linux log adapter CLI for hermes-pipe.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/FranciscoHonorat/logpipe/internal/apt"
	"github.com/FranciscoHonorat/logpipe/internal/dpkg"
	"github.com/FranciscoHonorat/logpipe/internal/resumo"
)

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2

	defaultCorrelationWindow = 30 * time.Minute
)

const usageText = `Uso: logpipe <subcomando> [flags]

Subcomandos:
  resumo    Processa um período fechado via hermes-pipe --stats e gera relatorio.md e relatorio.html

Exemplo:
  logpipe resumo -c configs/resumo.yaml --out-dir ./reports
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return exitUsage
	}

	switch args[0] {
	case "-h", "--help", "help":
		printUsage(stdout)
		return exitOK
	case "resumo":
		return runResumo(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "subcomando desconhecido: %q\n\n", args[0])
		printUsage(stderr)
		return exitUsage
	}
}

func printUsage(w io.Writer) {
	_, _ = io.WriteString(w, usageText)
}

func runResumo(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("resumo", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		configPath    string
		outDir        string
		dateStr       string
		sinceStr      string
		untilStr      string
		hermesBin     string
		journalctlBin string
		dpkgLog       string
		aptLog        string
		noJournald    bool
		host          string
		corrWindow    time.Duration
	)

	fs.StringVar(&configPath, "c", "configs/resumo.yaml", "caminho do YAML de pipeline do hermes-pipe")
	fs.StringVar(&configPath, "config", "configs/resumo.yaml", "caminho do YAML de pipeline do hermes-pipe")
	fs.StringVar(&outDir, "out-dir", ".", "diretório de saída para relatorio.md e relatorio.html")
	fs.StringVar(&dateStr, "date", "", "dia fechado no formato YYYY-MM-DD (padrão: dia anterior no fuso local)")
	fs.StringVar(&sinceStr, "since", "", "início inclusivo do período (RFC3339, YYYY-MM-DD HH:MM:SS ou YYYY-MM-DD)")
	fs.StringVar(&untilStr, "until", "", "fim exclusivo do período (RFC3339, YYYY-MM-DD HH:MM:SS ou YYYY-MM-DD)")
	fs.StringVar(&hermesBin, "hermes-bin", "hermes-pipe", "binário do hermes-pipe")
	fs.StringVar(&journalctlBin, "journalctl-bin", "journalctl", "binário do journalctl")
	fs.StringVar(&dpkgLog, "dpkg-log", dpkg.DefaultPath, "caminho do dpkg.log (vazio desabilita)")
	fs.StringVar(&aptLog, "apt-log", apt.DefaultPath, "caminho do apt/history.log (vazio desabilita)")
	fs.BoolVar(&noJournald, "no-journald", false, "desabilita a coleta do journald")
	fs.StringVar(&host, "host", "", "sobrescreve o hostname no relatório")
	fs.DurationVar(&corrWindow, "correlation-window", defaultCorrelationWindow, "janela para correlação pacote × ocorrência (ex.: 30m)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "parâmetros posicionais inesperados: %v\n", fs.Args())
		return exitUsage
	}

	window, err := resumo.ResolveWindow(time.Now(), dateStr, sinceStr, untilStr, time.Local)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "erro no período: %v\n", err)
		return exitUsage
	}

	outcome, err := resumo.Run(ctx, resumo.Options{
		ConfigPath:          configPath,
		OutDir:              outDir,
		Window:              window,
		Location:            time.Local,
		Host:                host,
		HermesBinary:        hermesBin,
		JournalctlBinary:    journalctlBin,
		DisableJournald:     noJournald,
		DpkgPath:            dpkgLog,
		AptPath:             aptLog,
		PackageLogsOptional: true,
		CorrelationWindow:   corrWindow,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "erro ao gerar resumo: %v\n", err)
		return exitError
	}

	printResumoOutcome(stdout, outcome)
	return exitOK
}

func printResumoOutcome(w io.Writer, outcome resumo.Outcome) {
	sum := outcome.Hermes.Summary
	_, _ = fmt.Fprintf(w, "Relatórios gerados:\n  - %s\n  - %s\n", outcome.Paths.Markdown, outcome.Paths.HTML)
	if sum.HasStats() {
		_, _ = fmt.Fprintf(w, "Pipeline (exit=%d): read=%d emitted=%d dropped=%d errored=%d (%.2f ms, %.1f eventos/s)\n",
			outcome.Hermes.ExitCode, sum.Read, sum.Emitted, sum.Dropped, sum.Errored, sum.ElapsedMS, sum.EventsPerSec)
		return
	}
	_, _ = fmt.Fprintf(w, "Pipeline (exit=%d): read=%d emitted=%d dropped=%d errored=%d\n",
		outcome.Hermes.ExitCode, sum.Read, sum.Emitted, sum.Dropped, sum.Errored)
}
