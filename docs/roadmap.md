# Roadmap — Logpipe

Este documento define as fases de entrega, o escopo e as decisões de design do **Logpipe**: o adaptador local de logs para Linux que conecta fontes do sistema operacional (`journald`, `dpkg.log`, `apt/history.log`) ao [`hermes-pipe`](https://github.com/FranciscoHonorat/hermes-pipe) e entrega alertas no desktop e relatórios diários.

## Visão Geral e Fronteiras

Para evitar duplicação de código e manter cada repositório com um papel claro:

- **O que o Logpipe é:** agente de borda (*host adapter*) focado em I/O do Linux, normalização para JSONL (RFC 3339 UTC), execução do `hermes-pipe` como subprocesso, controle de checkpoint do `journald` e entrega para consumo humano.
- **O que o Logpipe NÃO é:**
  - Não é motor de regras, filtros ou agregação (responsabilidade do **`hermes-pipe`**).
  - Não é gestor de ciclo de vida de incidentes, `ACK`/resolução ou outbox (responsabilidade do **`Alert State Manager`**).
  - Não é plataforma de telemetria web/APM com traces distribuídos (responsabilidade do **`Hermes-Observability-Platform`**).

---

## Resumo das Fases

| Fase | Nome | Foco Principal | Status |
| :--- | :--- | :--- | :--- |
| **Fase 1** | **Contrato e Normalização (Base)** | Schemas JSONL dos 3 producers (`journald`, `dpkg`, `apt`) e conversão UTC | Concluído |
| **Fase 2** | **Modo Resumo (MVP Útil)** | Execução do `hermes-pipe --stats` sobre período fechado + relatório HTML/MD | Concluído |
| **Fase 3** | **Modo Vigiar (Tempo Real)** | `journalctl -f`, `triage` sem estado, checkpoint *at-least-once* e notificação desktop | Planejado |
| **Fase 4** | **Operação Contínua (`systemd`)** | Unit e timer `--user`, configuração limpa, logs locais e retenção de relatórios | Planejado |
| **Fase 5** | **Qualidade e Uso Real (7–14 dias)** | Dogfooding no Ubuntu, calibração de regras/cooldown e consolidação de métricas | Planejado |
| **Fase 6** | **Integração Opcional (Webhook)** | Emissão de eventos `FIRING` com `fingerprint` para o `Alert State Manager` | Futuro / Opcional |

---

## Fase 1 — Contrato e Normalização (Base)

**Objetivo:** Garantir que as entradas heterogêneas do Linux saiam em um contrato JSONL único e previsível antes de chegar ao `hermes-pipe`.

### Entregáveis
- Definição do schema JSONL canônico contendo:
  - `time` (RFC 3339 em UTC, obrigatório e imutável)
  - `source` (`journald`, `dpkg` ou `apt`)
  - `host`, `unit`, `priority`, `level`, `msg`
  - `cursor` (presente nos eventos vindos do `journald`)
- **Producer `journald`:** leitura via `journalctl -o json`, conversão de `__REALTIME_TIMESTAMP` (microssegundos) para RFC 3339 UTC e tratamento seguro de `MESSAGE` binário (array de bytes).
- **Producer `dpkg.log`:** parse linha a linha com conversão explícita de horário local para UTC.
- **Producer `apt/history.log`:** parse de blocos multi-linha (`Start-Date:` ... `End-Date:`) convertidos para eventos individuais.
- Suporte a arquivos rotacionados (`.log.1`, `.gz`) em viradas de mês.
- Testes unitários cobrindo linhas malformadas, fusos horários e mensagens não-UTF-8.

---

## Fase 2 — Modo Resumo (MVP Útil)

**Objetivo:** Entregar valor real no dia a dia fechando o fluxo `fontes Linux → hermes-pipe → relatório diário`, sem depender de estado persistente.

### Entregáveis
- Fan-in seguro entre os producers (`journald` e arquivos de pacote) usando `sync.WaitGroup` para fechar o stream apenas quando todos terminarem.
- Wrapper `os/exec` para invocar `hermes-pipe run -c resumo.yaml --stats`:
  - Leitura de `stdout` e `stderr` em goroutines separadas (prevenindo deadlock por buffer cheio).
  - Tratamento correto de exit codes: `0` e `1` continuam fluxo normal (`1` significa apenas eventos rejeitados no `stderr`); `2`, `3` e `130` falham a execução com erro claro.
- Parser da linha final `{"summary":{...}}` e métricas de `--stats` do `stderr`.
- Gerador de relatórios diários:
  - `relatório.md` (fácil de versionar, ler no terminal ou usar em documentação).
  - `relatório.html` (visual limpo e offline, sem assets externos).
  - Seção obrigatória com a **saúde do pipeline** (`read`, `emitted`, `dropped`, `errored`, tempo e eventos/s).
- Arquivo de exemplo `configs/resumo.yaml` compatível com o `hermes-pipe` (`filter`, `dedup`, `triage`, `aggregate`).

**Critério de pronto:** rodar o comando para o dia anterior gera os dois relatórios com dados reais do Ubuntu, correlação de pacotes `apt`/`dpkg` e tabela de `summary`/`--stats`.

---

## Fase 3 — Modo Vigiar (Tempo Real)

**Objetivo:** Acompanhar o `journald` continuamente e notificar eventos relevantes no desktop sem perder o controle do cursor.

### Entregáveis
- Producer contínuo (`journalctl -f -o json`) com suporte a retomada via `--after-cursor`.
- Arquivo de exemplo `configs/vigiar.yaml` usando **apenas stages sem estado** (`triage`) para garantir que o campo `cursor` atravesse o pipeline sem ser descartado nem retido em memória.
- Consumer de alertas:
  - Ignora `auto_ok` para notificação (mas ainda confirma o cursor).
  - Aplica limiares simples e `cooldown` para evitar tempestade de notificações.
  - Dispara notificação no desktop (ex.: `notify-send` / D-Bus).
- Persistência atômica do checkpoint do cursor (escrita em arquivo temporário + `rename`).
- **Política de falha explícita:** entrega *at-least-once* (se houver crash entre notificar e salvar o cursor, o evento pode reprocessar no restart).
- **Fallback de cursor expirado:** se o `journald` rotacionar e o cursor salvo não existir mais, registrar aviso e retomar de um `--since` configurável (ex.: últimos 5 minutos).
- Graceful shutdown (`SIGTERM`/`SIGINT`) finalizando o subprocesso de forma limpa.

---

## Fase 4 — Operação Contínua (`systemd --user`)

**Objetivo:** Rodar silenciosamente como serviço pessoal, sem root e sem portas abertas.

### Entregáveis
- Unit `logpipe-vigiar.service` (`systemd --user`) com política de restart controlada.
- Unit + timer `logpipe-resumo.service` e `logpipe-resumo.timer` rodando diariamente após a meia-noite (com `Persistent=true` para não pular dias em que o computador estava desligado).
- Arquivo de configuração local em `~/.config/logpipe/` (paths dos YAMLs, diretório de relatórios, cooldown, fallback de cursor).
- Rotação/retenção simples dos relatórios antigos em `~/.local/share/logpipe/reports/`.
- Documentação de instalação e permissões (`adm` no Ubuntu ou `systemd-journal` em demais distros).

---

## Fase 5 — Qualidade e Uso Real (7–14 dias)

**Objetivo:** Validar o sistema em uso diário orgânico e consolidar métricas confiáveis.

### Entregáveis
- Rodar `Vigiar` e `Resumo` diariamente no Ubuntu por pelo menos 7 a 14 dias.
- Salvar o histórico de `summary`/`--stats` diários para análise agregada (`dropped / read`, `errored / read`, tempo médio e exit codes observados).
- Anotar falsos positivos do `Vigiar` e calibrar regras do `triage` e `cooldown` (registrando o antes/depois).
- Checklist de anonimização antes de exibir qualquer trecho de log ou relatório em documentação pública/portfólio (remover hostnames, IPs, caminhos com usuário, SSIDs e payloads sensíveis).

---

## Fase 6 — Integração Opcional com `Alert State Manager` (Futuro)

**Objetivo:** Permitir que o modo `Vigiar` atue como emissor externo (*emitter*) quando o `Alert State Manager` estiver pronto — sem acoplar os dois projetos.

### Entregáveis
- Sink HTTP opcional no consumer do `Vigiar` (desligado por padrão para preservar o modo 100% offline).
- Geração de `fingerprint` estável (ex.: hash de `host + unit + triage.rule`).
- Envio de `POST` `FIRING` com timeout curto e política de retry/backoff; falha de rede não bloqueia a notificação local nem trava o checkpoint indefinidamente.

---

## Principais Decisões de Design

1. **Composição via pipes em vez de importar pacotes:** como os pacotes do `hermes-pipe` ficam em `internal/`, o Logpipe executa o `hermes-pipe` como subprocesso JSONL. Isso mantém o `hermes-pipe` livre de I/O de rede/SO e preserva suas invariantes.
2. **Sem `filter` nem `aggregate` no modo `Vigiar`:** estágios que descartam ou retêm eventos quebram o avanço do checkpoint por cursor. Por isso o `Vigiar` usa apenas `triage` (sem estado).
3. **Normalização de tempo na entrada:** `journald` (microssegundos) e `dpkg`/`apt` (hora local) são convertidos para RFC 3339 UTC antes de entrar no `hermes-pipe`.
4. **Exit code `1` não é falha fatal:** no `hermes-pipe`, código `1` sinaliza apenas que houve linhas rejeitadas enviadas ao `stderr`. O Logpipe deve sempre consumir `stdout` e `stderr` normalmente nesse caso.
5. **Entrega *at-least-once* no `Vigiar`:** preferir eventual notificação duplicada após um crash a perder um evento crítico ou manter estado complexo de transação no desktop.