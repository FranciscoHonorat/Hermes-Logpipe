# ADR 0004 — Normalização explícita de timestamps para RFC 3339 UTC na entrada

- **Status:** Aceito
- **Data:** 2026-12-23

## Contexto

As três fontes da Fase 1 registram tempo de formas incompatíveis:

- **`journald`:** `__REALTIME_TIMESTAMP` em microssegundos desde a época Unix (UTC).
- **`dpkg.log`:** `YYYY-MM-DD HH:MM:SS` no horário local da máquina, sem indicação de fuso.
- **`apt/history.log`:** `YYYY-MM-DD  HH:MM:SS` (com dois espaços) no horário local da máquina, sem indicação de fuso.

Propagar timestamps em formatos mistos ou em horário local quebra ordenação cronológica entre fontes, correlação de pacotes `apt`/`dpkg` com eventos do `journald`, viradas de dia/mês/ano e transições de horário de verão (DST).

## Decisão

Normalizar **todos os timestamps para `time.UTC` na borda de entrada (producers)** antes de emitir qualquer `event.Event`:

1. No `journald`, converter `__REALTIME_TIMESTAMP` com validação estrita de dígitos não-negativos via `time.UnixMicro(us).UTC()`.
2. Em `dpkg` e `apt`, centralizar o parse em `logio.ParseLocalTime(layout, value, loc)` usando `time.ParseInLocation(..., loc).UTC()`, com `*time.Location` injetável (fallback para `time.Local` quando `nil`) para garantir testes determinísticos em múltiplos fusos e cenários de DST.
3. No `event.Event`, serializar `time` sempre como `e.Time.UTC().Format(time.RFC3339Nano)` (sufixo `Z`), preservando microssegundos do `journald` sem adicionar zeros supérfluos aos timestamps em segundos de `dpkg`/`apt`.

## Alternativas Consideradas

- **Deixar conversão de fuso para o `hermes-pipe`:** rejeitado porque o `hermes-pipe` não conhece o fuso local do host produtor nem o formato específico de cada log Linux.
- **Usar `time.RFC3339` (truncando subsegundos):** rejeitado por perder a precisão em microssegundos do `journald`, prejudicando ordenação de eventos no mesmo segundo.

## Consequências

- **Positivas:** linha do tempo única em UTC entre `journald`, `dpkg` e `apt`; testes 100% determinísticos independentes do fuso da máquina ou do runner de CI.
- **Negativas:** logs gravados em horário local ambíguo durante a volta do horário de verão dependem da resolução padrão de `time.ParseInLocation`.
