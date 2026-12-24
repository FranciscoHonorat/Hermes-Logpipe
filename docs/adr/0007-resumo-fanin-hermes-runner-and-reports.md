# ADR 0007 — Modo Resumo: fan-in seguro, subprocesso `hermes-pipe --stats` e relatórios offline

- **Status:** Aceito
- **Data:** 2026-12-24
- **Relacionado:** [ADR 0002 — Composição via subprocesso JSONL com `hermes-pipe`](0002-subprocess-composition-with-hermes-pipe.md)

## Contexto

A Fase 2 fecha o fluxo ponta a ponta `fontes Linux (journald, dpkg, apt) → hermes-pipe --stats → relatórios diários` sobre um período fechado (por padrão, o dia anterior no fuso local). Esse fluxo impõe quatro exigências operacionais:

1. **Concorrência sem vazamento nem contenção no fan-in:** os 3 producers rodam em paralelo, mas o `stdin` do `hermes-pipe` aceita apenas escrita sequencial e o stream só pode fechar quando todos os producers terminarem. Além disso, arquivos rotacionados (`dpkg.log`, `apt/history.log`) contêm semanas de registros que precisam ser filtrados para o intervalo `[Since, Until)`.
2. **Prevenção de deadlock e contrato real do `hermes-pipe`:** no `hermes-pipe`, a linha `{"summary":{...}}` (enriquecida com `--stats`) vai **sempre para o `stderr`** junto com registros rejeitados e logs `slog`, enquanto o `stdout` emite somente eventos/grupos JSONL válidos. Não drenar `stdout` e `stderr` em goroutines separadas trava o subprocesso quando o buffer do pipe enche (64 KiB no Linux).
3. **Semântica de exit codes:** exit code `1` no `hermes-pipe` não é falha fatal — sinaliza apenas linhas rejeitadas reportadas no `stderr`. Já `2` (config inválida), `3` (erro fatal de pipeline/I/O) e `130` (interrupção) devem abortar com erro claro e sem gravar relatórios parciais.
4. **Relatórios diários legíveis, seguros e offline:** `relatorio.md` e `relatorio.html` consomem mensagens não confiáveis vindas de logs do sistema, precisam incluir a seção obrigatória de saúde do pipeline (`summary`/`--stats`) e correlacionar alterações de pacotes (`apt`/`dpkg`) com ocorrências relevantes do `journald`.

## Decisão

1. **Fan-in lock-free em `internal/fanin`:**
   - Todos os producers implementam a interface mínima `Produce(ctx, emit)` e executam sob `sync.WaitGroup` (`wg.Go`). O canal unificado só é fechado após `wg.Wait()`, garantindo entrega sequencial ao consumidor e encerramento limpo em erros ou cancelamento.
   - Cada producer acumula a contagem de eventos filtrados fora da janela `[Since, Until)` localmente e grava um único `producerResult{filtered, err}` no próprio índice do slice de resultados ao sair — sem `sync.Mutex` nem contenção atômica no loop quente, com ordem determinística no `errors.Join`.
2. **Parser e runner do `hermes-pipe` em `internal/hermes`:**
   - `StderrCollector` classifica `{"summary":{...}}` (+ campos `--stats`), registros rejeitados (`stage` + `error` com guarda `msg == ""` para não confundir logs `slog`) e logs diagnósticos, com amostras limitadas em memória (`MaxRejected`/`MaxLogs`).
   - `ParseStdoutLine` usa `json.Decoder` com `UseNumber()` (preservando precisão `int64` em `count` e métricas), suportando tanto registros agregados (`triage.*`, `count`, `evicted`, `pNN_*`/`sum_*`/`ratio_*`) quanto eventos triados (`triage` aninhado).
   - `Runner.Run` executa `hermes-pipe run -c <yaml> --stats` em process group isolado (`Setpgid: true`, `SIGTERM` + `WaitDelay`) com 3 goroutines dedicadas (`stdin`, `stdout`, `stderr`), aguardando drenagem completa antes de `cmd.Wait()`. Exit codes `0` e `1` seguem fluxo normal; `2`, `3`, `130` e outros retornam erros sentinela tipados (`ErrConfigInvalid`, `ErrPipelineFailed`, `ErrInterrupted`, `ErrUnexpectedExit`), priorizando falha fatal de saída sobre `EPIPE` em cascata no `stdin`.
3. **Relatórios offline e escrita atômica em `internal/report`:**
   - `RenderMarkdown` escapa `|` e quebras de linha em células de tabela; `RenderHTML` usa `html/template` com CSS inline e zero assets externos (`http://`/`https://`).
   - `CorrelatePackages` vincula ocorrências `quarantine`/`human_review` não-pacote a alterações `apt`/`dpkg` ocorridas até `CorrelationWindow` (padrão `30m`) antes da ocorrência.
   - `WriteFiles` grava `relatorio.md` e `relatorio.html` via arquivo temporário no diretório destino + `Sync` + `Close` + `os.Rename`.
4. **Orquestração em passagem única e CLI em `internal/resumo` e `cmd/logpipe`:**
   - Durante o próprio fan-in para o `stdin` do `hermes-pipe`, o orquestrador extrai a atividade concreta de pacotes (`apt` e ações `install`/`upgrade`/`remove`/`purge` do `dpkg`, descartando linhas intermediárias ruidosas), evitando reler arquivos do disco.
   - Sub-segundos de `Until` são arredondados para cima ao repassar `--until` para o `journalctl`, enquanto `fanin.Window` aplica o intervalo exato `[Since, Until)`.
   - `configs/resumo.yaml` define o pipeline de referência (`triage` → `filter` → `dedup` → `aggregate`) aderente ao schema estrito `version: 1` do `hermes-pipe`.

## Alternativas Consideradas

- **Ler `dpkg.log` e `apt/history.log` uma segunda vez só para correlação no relatório:** rejeitado por duplicar I/O e parse; a captura limitada durante o fan-in mantém passagem única e memória controlada.
- **Usar `bytes.Buffer` ou `CombinedOutput` para `hermes-pipe`:** rejeitado porque mistura `stdout` e `stderr` (quebrando a fronteira entre eventos e `summary`/rejeições) e pode estourar memória em volumes altos.
- **Sobrescrever `relatorio.md`/`relatorio.html` diretamente com `os.WriteFile`:** rejeitado por expor arquivos truncados em caso de erro ou interrupção no meio da escrita.

## Consequências

- **Positivas:** fluxo diário completo e auditável sem estado persistente; 100% offline e resistente a XSS/quebra de tabelas; cobertura elevada sob `-race` e `golangci-lint` limpo em todos os pacotes.
- **Negativas:** a correlação de pacotes é baseada em proximidade temporal (`CorrelationWindow`) e não em grafo de dependências de pacotes/serviços, podendo gerar associações coincidentes quando múltiplas atualizações ocorrem na mesma janela.
