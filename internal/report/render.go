package report

import (
	"fmt"
	"html/template"
	"io"
	"strings"
)

var mdReplacer = strings.NewReplacer(
	"\r\n", " ",
	"\n", " ",
	"\r", " ",
	"|", `\|`,
)

func escapeMD(s string) string {
	return mdReplacer.Replace(s)
}

// RenderMarkdown writes a clean, terminal- and git-friendly daily Markdown report to w.
func RenderMarkdown(w io.Writer, d Data) error {
	vm := buildViewModel(d)

	var sb strings.Builder
	fmt.Fprintf(&sb, "# Relatório Diário — Logpipe\n\n")
	fmt.Fprintf(&sb, "- **Host:** %s\n", escapeMD(vm.Host))
	fmt.Fprintf(&sb, "- **Período:** %s\n", escapeMD(vm.WindowLabel))
	fmt.Fprintf(&sb, "- **Gerado em:** %s\n", escapeMD(vm.GeneratedAt))
	fmt.Fprintf(&sb, "- **Configuração:** `%s`\n", escapeMD(vm.ConfigPath))
	fmt.Fprintf(&sb, "- **Exit code (`hermes-pipe`):** %s\n\n", escapeMD(vm.ExitStatusLabel))

	writeMarkdownHealth(&sb, vm)
	writeMarkdownRecords(&sb, vm)
	writeMarkdownPackages(&sb, vm)
	writeMarkdownCorrelations(&sb, vm)
	writeMarkdownRejected(&sb, vm)

	_, err := io.WriteString(w, sb.String())
	return err
}

func writeMarkdownHealth(sb *strings.Builder, vm viewModel) {
	sb.WriteString("## Saúde do Pipeline\n\n")
	sb.WriteString("| Métrica | Valor |\n")
	sb.WriteString("| :--- | ---: |\n")
	fmt.Fprintf(sb, "| `read` | %d |\n", vm.Summary.Read)
	fmt.Fprintf(sb, "| `emitted` | %d |\n", vm.Summary.Emitted)
	fmt.Fprintf(sb, "| `dropped` | %d |\n", vm.Summary.Dropped)
	fmt.Fprintf(sb, "| `errored` | %d |\n", vm.Summary.Errored)
	fmt.Fprintf(sb, "| `generated` | %d |\n", vm.Summary.Generated)
	fmt.Fprintf(sb, "| Conservação (`read + generated == emitted + dropped + errored`) | %s |\n", vm.ConservedLabel)
	if vm.Summary.HasStats() {
		fmt.Fprintf(sb, "| `elapsed_ms` | %.2f ms |\n", vm.Summary.ElapsedMS)
		fmt.Fprintf(sb, "| `events_per_sec` | %.2f eventos/s |\n", vm.Summary.EventsPerSec)
		fmt.Fprintf(sb, "| `buffer` / `workers` / `gomaxprocs` | %d / %d / %d |\n", vm.Summary.Buffer, vm.Summary.Workers, vm.Summary.GOMAXPROCS)
	}
	sb.WriteString("\n### Ingestão por Fonte\n\n")
	sb.WriteString("| Fonte | Eventos no período |\n")
	sb.WriteString("| :--- | ---: |\n")
	fmt.Fprintf(sb, "| `journald` | %d |\n", vm.JournaldCount)
	fmt.Fprintf(sb, "| `dpkg` | %d |\n", vm.DpkgCount)
	fmt.Fprintf(sb, "| `apt` | %d |\n", vm.AptCount)
	fmt.Fprintf(sb, "| Total enviado ao `hermes-pipe` | %d |\n", vm.IngestTotal)
	fmt.Fprintf(sb, "| Filtrados fora do período | %d |\n", vm.IngestFiltered)
	fmt.Fprintf(sb, "| Erros locais de parse | %d |\n\n", vm.ParseErrors)
}

func writeMarkdownRecords(sb *strings.Builder, vm viewModel) {
	sb.WriteString("## Ocorrências (Triagem e Agregação)\n\n")
	if len(vm.Records) == 0 {
		sb.WriteString("_Nenhuma ocorrência emitida pelo pipeline neste período._\n\n")
		return
	}
	sb.WriteString("| Decisão | Regra | Fonte | Unidade | Host | Qtd | Último horário | Detalhes / Métricas |\n")
	sb.WriteString("| :--- | :--- | :--- | :--- | :--- | ---: | :--- | :--- |\n")
	for _, r := range vm.Records {
		fmt.Fprintf(sb, "| %s | %s | %s | %s | %s | %d | %s | %s |\n",
			escapeMD(r.Decision),
			escapeMD(r.Rule),
			escapeMD(r.Source),
			escapeMD(r.Unit),
			escapeMD(r.Host),
			r.Count,
			escapeMD(r.LastTime),
			escapeMD(r.Extras),
		)
	}
	sb.WriteString("\n")
}

func writeMarkdownPackages(sb *strings.Builder, vm viewModel) {
	sb.WriteString("## Atividade de Pacotes (`apt` / `dpkg`)\n\n")
	if len(vm.Packages) == 0 {
		sb.WriteString("_Nenhuma alteração de pacotes registrada neste período._\n\n")
		return
	}
	sb.WriteString("| Horário | Fonte | Ação | Detalhe |\n")
	sb.WriteString("| :--- | :--- | :--- | :--- |\n")
	for _, p := range vm.Packages {
		fmt.Fprintf(sb, "| %s | %s | %s | %s |\n",
			escapeMD(p.Time),
			escapeMD(p.Source),
			escapeMD(p.Action),
			escapeMD(p.Detail),
		)
	}
	sb.WriteString("\n")
}

func writeMarkdownCorrelations(sb *strings.Builder, vm viewModel) {
	sb.WriteString("## Correlação de Pacotes × Ocorrências\n\n")
	if len(vm.Correlations) == 0 {
		sb.WriteString("_Nenhuma correlação temporal entre alterações de pacotes e ocorrências no período._\n\n")
		return
	}
	sb.WriteString("| Ocorrência | Decisão | Unidade | Regra | Intervalo | Pacote (`apt`/`dpkg`) |\n")
	sb.WriteString("| :--- | :--- | :--- | :--- | ---: | :--- |\n")
	for _, c := range vm.Correlations {
		fmt.Fprintf(sb, "| %s | %s | %s | %s | +%s | [%s] %s |\n",
			escapeMD(c.IncidentTime),
			escapeMD(c.Decision),
			escapeMD(c.Unit),
			escapeMD(c.Rule),
			escapeMD(c.Delta),
			escapeMD(c.PackageSrc),
			escapeMD(c.PackageInfo),
		)
	}
	sb.WriteString("\n")
}

func writeMarkdownRejected(sb *strings.Builder, vm viewModel) {
	if vm.RejectedTotal == 0 {
		return
	}
	fmt.Fprintf(sb, "## Registros Rejeitados pelo `hermes-pipe` (%d total)\n\n", vm.RejectedTotal)
	sb.WriteString("| Linha | Stage | Erro | Amostra |\n")
	sb.WriteString("| ---: | :--- | :--- | :--- |\n")
	for _, r := range vm.Rejected {
		fmt.Fprintf(sb, "| %d | %s | %s | %s |\n",
			r.Line,
			escapeMD(r.Stage),
			escapeMD(r.Error),
			escapeMD(r.Sample),
		)
	}
	sb.WriteString("\n")
}

// RenderHTML writes a self-contained, offline, XSS-safe daily HTML5 report to w.
func RenderHTML(w io.Writer, d Data) error {
	return htmlReportTmpl.Execute(w, buildViewModel(d))
}

var htmlReportTmpl = template.Must(template.New("report").Funcs(template.FuncMap{
	"fmtFloat": func(f float64) string { return fmt.Sprintf("%.2f", f) },
	"badgeClass": func(decision string) string {
		switch decision {
		case "quarantine":
			return "badge-quarantine"
		case "human_review":
			return "badge-review"
		case "auto_ok":
			return "badge-ok"
		default:
			return "badge-neutral"
		}
	},
}).Parse(`<!DOCTYPE html>
<html lang="pt-BR">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Relatório Diário — Logpipe ({{.Host}})</title>
<style>
  :root {
    --bg: #0f172a;
    --surface: #1e293b;
    --border: #334155;
    --text: #e2e8f0;
    --muted: #94a3b8;
    --accent: #38bdf8;
    --danger-bg: #450a0a;
    --danger-fg: #fca5a5;
    --warn-bg: #451a03;
    --warn-fg: #fcd34d;
    --ok-bg: #052e16;
    --ok-fg: #86efac;
  }
  @media (prefers-color-scheme: light) {
    :root {
      --bg: #f8fafc;
      --surface: #ffffff;
      --border: #e2e8f0;
      --text: #0f172a;
      --muted: #475569;
      --accent: #0284c7;
      --danger-bg: #fee2e2;
      --danger-fg: #991b1b;
      --warn-bg: #fef3c7;
      --warn-fg: #92400e;
      --ok-bg: #dcfce7;
      --ok-fg: #166534;
    }
  }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    padding: 2rem 1.25rem;
    background: var(--bg);
    color: var(--text);
    font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
    line-height: 1.5;
  }
  main { max-width: 1120px; margin: 0 auto; }
  header {
    border-bottom: 1px solid var(--border);
    padding-bottom: 1rem;
    margin-bottom: 1.5rem;
  }
  h1 { margin: 0 0 0.5rem; font-size: 1.75rem; }
  h2 { margin: 2rem 0 0.75rem; font-size: 1.25rem; border-left: 4px solid var(--accent); padding-left: 0.6rem; }
  .meta { color: var(--muted); font-size: 0.9rem; display: flex; flex-wrap: wrap; gap: 0.5rem 1.5rem; }
  .cards {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
    gap: 0.75rem;
    margin-bottom: 1rem;
  }
  .card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 8px;
    padding: 0.75rem 1rem;
  }
  .card .label { font-size: 0.78rem; text-transform: uppercase; letter-spacing: 0.04em; color: var(--muted); }
  .card .value { font-size: 1.35rem; font-weight: 700; margin-top: 0.2rem; }
  .table-wrap { overflow-x: auto; background: var(--surface); border: 1px solid var(--border); border-radius: 8px; }
  table { width: 100%; border-collapse: collapse; font-size: 0.9rem; }
  th, td { text-align: left; padding: 0.6rem 0.75rem; border-bottom: 1px solid var(--border); vertical-align: top; }
  th { font-size: 0.8rem; text-transform: uppercase; letter-spacing: 0.03em; color: var(--muted); }
  tr:last-child td { border-bottom: none; }
  td.num, th.num { text-align: right; font-variant-numeric: tabular-nums; }
  code { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 0.85em; }
  .badge {
    display: inline-block;
    padding: 0.15rem 0.5rem;
    border-radius: 999px;
    font-size: 0.78rem;
    font-weight: 600;
  }
  .badge-quarantine { background: var(--danger-bg); color: var(--danger-fg); }
  .badge-review { background: var(--warn-bg); color: var(--warn-fg); }
  .badge-ok { background: var(--ok-bg); color: var(--ok-fg); }
  .badge-neutral { background: var(--border); color: var(--text); }
  .empty { color: var(--muted); font-style: italic; margin: 0.5rem 0 1rem; }
</style>
</head>
<body>
<main>
  <header>
    <h1>Relatório Diário — Logpipe</h1>
    <div class="meta">
      <span><strong>Host:</strong> {{.Host}}</span>
      <span><strong>Período:</strong> {{.WindowLabel}}</span>
      <span><strong>Gerado em:</strong> {{.GeneratedAt}}</span>
      <span><strong>Config:</strong> <code>{{.ConfigPath}}</code></span>
      <span><strong>Exit code:</strong> {{.ExitStatusLabel}}</span>
    </div>
  </header>

  <section>
    <h2>Saúde do Pipeline</h2>
    <div class="cards">
      <div class="card"><div class="label">read</div><div class="value">{{.Summary.Read}}</div></div>
      <div class="card"><div class="label">emitted</div><div class="value">{{.Summary.Emitted}}</div></div>
      <div class="card"><div class="label">dropped</div><div class="value">{{.Summary.Dropped}}</div></div>
      <div class="card"><div class="label">errored</div><div class="value">{{.Summary.Errored}}</div></div>
      <div class="card"><div class="label">generated</div><div class="value">{{.Summary.Generated}}</div></div>
      {{if .Summary.HasStats}}
      <div class="card"><div class="label">elapsed_ms</div><div class="value">{{fmtFloat .Summary.ElapsedMS}} ms</div></div>
      <div class="card"><div class="label">events/s</div><div class="value">{{fmtFloat .Summary.EventsPerSec}}</div></div>
      {{end}}
    </div>
    <div class="table-wrap">
      <table>
        <thead><tr><th>Indicador</th><th class="num">Valor</th></tr></thead>
        <tbody>
          <tr><td>Conservação (<code>read + generated == emitted + dropped + errored</code>)</td><td class="num">{{.ConservedLabel}}</td></tr>
          {{if .Summary.HasStats}}
          <tr><td>Runtime (<code>buffer / workers / gomaxprocs</code>)</td><td class="num">{{.Summary.Buffer}} / {{.Summary.Workers}} / {{.Summary.GOMAXPROCS}}</td></tr>
          {{end}}
          <tr><td>Fonte <code>journald</code></td><td class="num">{{.JournaldCount}}</td></tr>
          <tr><td>Fonte <code>dpkg</code></td><td class="num">{{.DpkgCount}}</td></tr>
          <tr><td>Fonte <code>apt</code></td><td class="num">{{.AptCount}}</td></tr>
          <tr><td>Filtrados fora do período</td><td class="num">{{.IngestFiltered}}</td></tr>
          <tr><td>Erros locais de parse</td><td class="num">{{.ParseErrors}}</td></tr>
        </tbody>
      </table>
    </div>
  </section>

  <section>
    <h2>Ocorrências (Triagem e Agregação)</h2>
    {{if .Records}}
    <div class="table-wrap">
      <table>
        <thead>
          <tr><th>Decisão</th><th>Regra</th><th>Fonte</th><th>Unidade</th><th>Host</th><th class="num">Qtd</th><th>Último horário</th><th>Detalhes / Métricas</th></tr>
        </thead>
        <tbody>
          {{range .Records}}
          <tr>
            <td><span class="badge {{badgeClass .Decision}}">{{.Decision}}</span></td>
            <td><code>{{.Rule}}</code></td>
            <td>{{.Source}}</td>
            <td><code>{{.Unit}}</code></td>
            <td>{{.Host}}</td>
            <td class="num">{{.Count}}</td>
            <td>{{.LastTime}}</td>
            <td>{{.Extras}}</td>
          </tr>
          {{end}}
        </tbody>
      </table>
    </div>
    {{else}}
    <p class="empty">Nenhuma ocorrência emitida pelo pipeline neste período.</p>
    {{end}}
  </section>

  <section>
    <h2>Atividade de Pacotes (<code>apt</code> / <code>dpkg</code>)</h2>
    {{if .Packages}}
    <div class="table-wrap">
      <table>
        <thead><tr><th>Horário</th><th>Fonte</th><th>Ação</th><th>Detalhe</th></tr></thead>
        <tbody>
          {{range .Packages}}
          <tr>
            <td>{{.Time}}</td>
            <td><code>{{.Source}}</code></td>
            <td>{{.Action}}</td>
            <td><code>{{.Detail}}</code></td>
          </tr>
          {{end}}
        </tbody>
      </table>
    </div>
    {{else}}
    <p class="empty">Nenhuma alteração de pacotes registrada neste período.</p>
    {{end}}
  </section>

  <section>
    <h2>Correlação de Pacotes × Ocorrências</h2>
    {{if .Correlations}}
    <div class="table-wrap">
      <table>
        <thead><tr><th>Ocorrência</th><th>Decisão</th><th>Unidade</th><th>Regra</th><th class="num">Intervalo</th><th>Pacote</th></tr></thead>
        <tbody>
          {{range .Correlations}}
          <tr>
            <td>{{.IncidentTime}}</td>
            <td><span class="badge {{badgeClass .Decision}}">{{.Decision}}</span></td>
            <td><code>{{.Unit}}</code></td>
            <td><code>{{.Rule}}</code></td>
            <td class="num">+{{.Delta}}</td>
            <td><code>[{{.PackageSrc}}]</code> {{.PackageInfo}}</td>
          </tr>
          {{end}}
        </tbody>
      </table>
    </div>
    {{else}}
    <p class="empty">Nenhuma correlação temporal entre alterações de pacotes e ocorrências no período.</p>
    {{end}}
  </section>

  {{if gt .RejectedTotal 0}}
  <section>
    <h2>Registros Rejeitados pelo <code>hermes-pipe</code> ({{.RejectedTotal}} total)</h2>
    <div class="table-wrap">
      <table>
        <thead><tr><th class="num">Linha</th><th>Stage</th><th>Erro</th><th>Amostra</th></tr></thead>
        <tbody>
          {{range .Rejected}}
          <tr>
            <td class="num">{{.Line}}</td>
            <td><code>{{.Stage}}</code></td>
            <td>{{.Error}}</td>
            <td><code>{{.Sample}}</code></td>
          </tr>
          {{end}}
        </tbody>
      </table>
    </div>
  </section>
  {{end}}
</main>
</body>
</html>
`))
