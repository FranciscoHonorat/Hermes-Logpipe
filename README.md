# logpipe

Adaptador local de logs para Linux escrito em Go. Coleta eventos do sistema operacional (`journald`, `dpkg.log` e `apt/history.log`), normaliza tudo para um contrato JSONL em UTC, delega triagem e agregação ao [`hermes-pipe`](https://github.com/FranciscoHonorat/hermes-pipe) via subprocesso e entrega relatórios diários offline e alertas no desktop.

> Tudo roda localmente na máquina: sem `root`, sem portas abertas e sem enviar logs para fora.

## Por que `logpipe` + `hermes-pipe`?

Para manter cada repositório simples, testável e sem duplicação de código:

- **`logpipe` (este repositório):** agente de borda focado em I/O do Linux — lê `journalctl` e arquivos rotacionados (`.log.1`, `.gz`), normaliza timestamps para RFC 3339 UTC, orquestra o `hermes-pipe` como subprocesso sem *deadlock*, gera relatórios offline e (na Fase 3) controla checkpoint de cursor e notificações no desktop.
- **`hermes-pipe`:** motor genérico de pipeline JSONL (`triage`, `filter`, `dedup`, `aggregate`), métricas `--stats` e contrato de *exit codes* — sem dependência de Linux, `systemd` ou arquivos do sistema.

---

## Status do Roadmap

O planejamento detalhado está em [`docs/roadmap.md`](docs/roadmap.md).

| Fase | Nome | Foco Principal | Status |
| :--- | :--- | :--- | :--- |
| **Fase 1** | **Contrato e Normalização** | Schemas JSONL dos 3 producers (`journald`, `dpkg`, `apt`), arquivos rotacionados e UTC | Concluído |
| **Fase 2** | **Modo Resumo (MVP)** | Fan-in concorrente, subprocesso `hermes-pipe --stats`, correlação de pacotes e relatórios HTML/MD | Concluído |
| **Fase 3** | **Modo Vigiar (Tempo Real)** | `journalctl -f`, `triage` sem estado, checkpoint *at-least-once* e notificação desktop | Planejado |
| **Fase 4** | **Operação Contínua (`systemd`)** | Units e timer `--user`, config local e retenção de relatórios | Planejado |
| **Fase 5** | **Qualidade e Uso Real (7–14 dias)** | Dogfooding no Ubuntu, calibração de regras/`cooldown` e métricas consolidadas | Planejado |
| **Fase 6** | **Integração Opcional (Webhook)** | Emissão opcional de eventos `FIRING` com `fingerprint` para o `Alert State Manager` | Futuro / Opcional |

---

## Arquitetura

### Modo Resumo (disponível)

Coleta um período fechado `[Since, Until)` em paralelo (fan-in), envia o stream JSONL pelo `stdin` do `hermes-pipe run -c configs/resumo.yaml --stats`, lê `stdout` (grupos agregados) e `stderr` (`summary`/`--stats` e rejeições) em goroutines dedicadas e grava `relatorio.md` e `relatorio.html` de forma atômica.

```mermaid
flowchart LR
    J["journald (journalctl -o json)"] --> F["logpipe: fan-in e normalizacao UTC"]
    D["dpkg.log (+ .1 / .gz)"] --> F
    A["apt/history.log (+ .1 / .gz)"] --> F

    F -- "JSONL (stdin)" --> H["hermes-pipe: triage -> filter -> dedup -> aggregate"]
    F -. "acoes concretas apt/dpkg" .-> R["logpipe: correlacao e render"]

    H -- "grupos JSONL (stdout)" --> R
    H -- "summary / --stats / rejeicoes (stderr)" --> R

    R --> M["relatorio.md"]
    R --> T["relatorio.html (offline)"]
```

### Modo Vigiar (planejado — Fase 3)

Acompanha o `journald` continuamente (`journalctl -f -o json`) usando apenas `triage` sem estado no `hermes-pipe` para que o `cursor` atravesse o pipeline sem ser descartado nem retido.

```mermaid
flowchart LR
    J["journald (journalctl -f)"] --> P["logpipe: producer continuo"]
    P -- "JSONL + cursor (stdin)" --> H["hermes-pipe: triage (sem estado)"]
    H -- "eventos triados (stdout)" --> C["logpipe: consumer de alertas (limiares + cooldown)"]
    C --> N["Notificacao no desktop"]
    C -. "checkpoint atomico (at-least-once)" .-> K[("cursor salvo")]
    K -. "--after-cursor" .-> P
```

---

## Contrato com o `hermes-pipe`

- **Schema JSONL canônico (entrada):** `time` (RFC 3339 UTC), `source` (`journald`, `dpkg` ou `apt`), `host`, `unit`, `priority` (`0..7`), `level`, `msg` e `cursor` (presente em eventos do `journald`).
- **Separação de canais:** `stdout` recebe apenas eventos/grupos JSONL válidos; `stderr` recebe a linha final `{"summary":{...}}` (enriquecida por `--stats`), registros rejeitados e logs diagnósticos.
- **Semântica de *exit codes*:**
  - `0` e `1`: fluxo normal (`1` indica apenas que houve linhas rejeitadas reportadas no `stderr`).
  - `2` (config inválida), `3` (erro fatal de pipeline/I/O) e `130` (interrupção): abortam com erro claro sem sobrescrever relatórios.

---

## Requisitos

- Linux com `systemd` (`journalctl`)
- Go **1.27** ou superior (conforme `go.mod`)
- Binário compilado do [`hermes-pipe`](https://github.com/FranciscoHonorat/hermes-pipe)
- Usuário no grupo `adm` (Ubuntu/Debian) ou `systemd-journal` (demais distros) para ler o journal completo do sistema

---

## Como usar (Modo Resumo)

### 1. Compile o `logpipe`

```bash
make build
```

### 2. Execute o resumo do dia anterior

Se o `hermes-pipe` estiver no seu `PATH`:

```bash
./bin/logpipe resumo -c configs/resumo.yaml --out-dir /tmp/logpipe-reports
```

Se o binário do `hermes-pipe` estiver em outro diretório, passe `--hermes-bin`:

```bash
./bin/logpipe resumo \
  -c configs/resumo.yaml \
  --hermes-bin /caminho/para/hermes-pipe \
  --out-dir /tmp/logpipe-reports
```

### 3. Outras opções úteis

- **Dia específico:** `--date 2026-12-23`
- **Intervalo customizado:** `--since "2026-12-24 00:00:00" --until "2026-12-24 12:00:00"`
- **Janela de correlação pacote × ocorrência:** `--correlation-window 30m`
- **Desabilitar fontes opcionais:** `--no-journald`, `--dpkg-log ""`, `--apt-log ""`

### Exemplo de saída

```text
Relatórios gerados:
  - /tmp/logpipe-reports/relatorio.md
  - /tmp/logpipe-reports/relatorio.html
Pipeline (exit=0): read=14334 emitted=17 dropped=14334 errored=0 (868.01 ms, 16513.6 eventos/s)
```

Os relatórios incluem resumo executivo, ocorrências triadas (`quarantine` e `human_review`), correlação com alterações de pacotes (`apt`/`dpkg`), rejeições do pipeline e tabela de saúde (`summary`/`--stats`). O `relatorio.html` é 100% offline (CSS inline, zero assets externos).

---

## Desenvolvimento e Testes

```bash
make test   # go test -race ./...
make lint   # golangci-lint run ./...
make bench  # go test -bench=. -benchmem -run=^$ ./...
make build  # compila bin/logpipe
```

### Estrutura do repositório

- [`cmd/logpipe`](cmd/logpipe): entrypoint CLI e subcomando `resumo`.
- [`configs/resumo.yaml`](configs/resumo.yaml): pipeline de referência `version: 1` para o `hermes-pipe`.
- [`internal/event`](internal/event): schema JSONL canônico e mapeamento de prioridades syslog.
- [`internal/logio`](internal/logio): leitura resiliente de streams longos e arquivos rotacionados (`.1`, `.gz`).
- [`internal/journald`](internal/journald), [`internal/dpkg`](internal/dpkg), [`internal/apt`](internal/apt): producers e parsers das fontes Linux.
- [`internal/fanin`](internal/fanin): fan-in concorrente com `WaitGroup` e filtro de janela `[Since, Until)`.
- [`internal/hermes`](internal/hermes): parser `stdout`/`stderr` e runner `os/exec` concorrente sem *deadlock*.
- [`internal/report`](internal/report): correlação de pacotes e renderização offline/atômica em Markdown e HTML.
- [`internal/resumo`](internal/resumo): orquestrador de período fechado em passagem única.
- [`scripts/anonymize.sh`](scripts/anonymize.sh): utilitário para sanitizar amostras de logs antes de publicar.

---

## Decisões de Arquitetura (ADRs)

- [ADR 0001 — Estilo de pipeline](docs/adr/0001-pipeline-style.md)
- [ADR 0002 — Composição via subprocesso JSONL com `hermes-pipe`](docs/adr/0002-subprocess-composition-with-hermes-pipe.md)
- [ADR 0003 — Contrato JSONL canônico de eventos](docs/adr/0003-canonical-jsonl-event-contract.md)
- [ADR 0004 — Normalização de timestamps para UTC na ingestão](docs/adr/0004-utc-time-normalization-at-ingestion.md)
- [ADR 0005 — Leitura resiliente e I/O de logs rotacionados](docs/adr/0005-resilient-streaming-and-rotated-log-io.md)
- [ADR 0006 — Regras de normalização por fonte (`journald`, `dpkg`, `apt`)](docs/adr/0006-source-specific-normalization-rules.md)
- [ADR 0007 — Modo Resumo: fan-in seguro, subprocesso `hermes-pipe --stats` e relatórios offline](docs/adr/0007-resumo-fanin-hermes-runner-and-reports.md)
