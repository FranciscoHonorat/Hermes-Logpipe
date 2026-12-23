# ADR 0003 — Contrato canônico JSONL e segurança do zero-value de `PriorityLevel`

- **Status:** Aceito
- **Data:** 2026-12-23

## Contexto

As fontes de log do Linux possuem formatos, campos e semânticas completamente distintos. Antes de alimentar o `hermes-pipe`, todo evento precisa obedecer a um contrato único, previsível e imutável.

Além disso, no padrão syslog (`RFC 5424` / `journald`), o código numérico `0` representa **`emerg`** (emergência crítica). Em Go, o *zero value* de qualquer tipo inteiro é `0`. Se `Emerg` tivesse valor `0`, qualquer struct `Event` criada sem definir prioridade seria serializada silenciosamente como emergência.

## Decisão

Definir o contrato canônico em `internal/event` com as seguintes invariantes:

1. **Schema JSONL fixo:**
   - `time` (string RFC 3339 em UTC, obrigatório e imutável)
   - `source` (`journald`, `dpkg` ou `apt`, validado)
   - `host`, `unit`, `msg`
   - `priority` (inteiro syslog `0..7`, omitido quando ausente)
   - `level` (string canônica em minúsculas, derivada de `priority` e omitida quando ausente)
   - `cursor` (presente apenas quando não vazio, usado pelo `journald`)
2. **Deslocamento de `+1` em `PriorityLevel`:** `PrioridadeAusente = 0`, `Emerg = 1`, ..., `Debug = 8`.
   - `SyslogCode()` mapeia `Emerg..Debug` para `0..7` e retorna `ok = false` para `PrioridadeAusente`.
   - `priority` no wire é `*int` com `omitempty`, garantindo que `Emerg` serialize como `"priority": 0, "level": "emerg"` e `PrioridadeAusente` omita ambos os campos.
   - `level` nunca é armazenado separadamente na struct `Event` (DRY: derivado de `Priority`), impossibilitando estados inconsistentes em memória.
3. **Serialização sem HTML escaping:** `MarshalJSON` e `WriteJSONL` compartilham `encodeLine` com `SetEscapeHTML(false)`, preservando literais comuns em logs Linux como `<none>` (do `dpkg.log`) sem transformá-los em `\u003cnone\u003e`.
4. **Desserialização atômica:** `UnmarshalJSON` valida todos os campos (incluindo consistência entre `priority` e `level` quando ambos estão presentes) em uma cópia local e só muta `*e` em caso de sucesso.

## Alternativas Consideradas

- **Usar `Emerg = 0` e `*int` na struct de domínio:** aumenta verbosidade em todo chamador e dificulta comparações diretas.
- **Armazenar `Priority` e `Level` como campos independentes em `Event`:** rejeitado por violar DRY e permitir eventos contraditórios (`Priority: Err`, `Level: "info"`).
- **Usar `json.Marshal` padrão com HTML escaping:** rejeitado por poluir mensagens reais com `\u003c`, `\u003e` e `\u0026`.

## Consequências

- **Positivas:** impossível emitir emergência falsa por omissão; contrato simétrico em ida e volta (`MarshalJSON`/`UnmarshalJSON`); saída JSONL limpa e compatível com regexes do `hermes-pipe`.
- **Negativas:** conversões explícitas (`SyslogCode` / `FromSyslogCode`) necessárias na fronteira com códigos syslog `0..7`.
