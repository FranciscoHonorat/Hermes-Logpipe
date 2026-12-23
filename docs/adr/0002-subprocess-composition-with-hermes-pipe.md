# ADR 0002 — Composição via subprocesso JSONL com `hermes-pipe`

- **Status:** Aceito
- **Data:** 2026-12-23
- **Refina:** [ADR 0001 — Pipeline style with pure filters and state at the endpoints](0001-pipeline-style.md)

## Contexto

O Logpipe nasceu com a ideia de manter filtros puros no meio do pipeline e estado nas pontas (ADR 0001). Com a evolução do ecossistema, a engine de regras, filtros, deduplicação, triagem e agregação passou a viver em um repositório dedicado ([`hermes-pipe`](https://github.com/FranciscoHonorat/hermes-pipe)), cujos pacotes residem em `internal/` e não expõem API Go importável.

Duplicar a lógica de regras/agregação dentro do Logpipe violaria DRY e criaria divergência de comportamento entre projetos.

## Decisão

O Logpipe atua exclusivamente como **adaptador local de borda (*host adapter*)** para Linux:

1. Lê e normaliza fontes heterogêneas do SO (`journald`, `dpkg.log`, `apt/history.log`) para um contrato JSONL canônico.
2. Executa o `hermes-pipe` como subprocesso via `os/exec`, comunicando-se por `stdin`/`stdout`/`stderr` em JSONL.
3. Mantém fora do `hermes-pipe` todo I/O específico de sistema operacional, rotação de arquivos, checkpoint de cursor e entrega de alertas/relatórios.

## Alternativas Consideradas

- **Importar pacotes do `hermes-pipe` diretamente em Go:** inviável porque os pacotes do `hermes-pipe` são `internal/` por design e acoplaria o ciclo de release e o I/O de ambos os repositórios.
- **Reimplementar filtros e agregações no Logpipe:** rejeitado por duplicação de código e perda de foco arquitetural.

## Consequências

- **Positivas:** fronteira nítida entre coleta/normalização (Logpipe) e processamento/regras (`hermes-pipe`); contrato verificável em texto puro (JSONL) fácil de inspecionar e testar isoladamente.
- **Negativas:** custo de serialização/desserialização JSONL entre processos e necessidade de drenagem concorrente de `stdout`/`stderr` e tratamento explícito de exit codes do subprocesso.
