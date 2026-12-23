# ADR 0006 — Regras de normalização semântica por fonte (`journald`, `dpkg`, `apt`)

- **Status:** Aceito
- **Data:** 2026-12-23

## Contexto

Cada fonte Linux possui nuances estruturais que impactam diretamente a qualidade de filtros, triagem e correlação nas fases seguintes:

- No **`journald`**, quando o `systemd` (PID 1) registra início/parada/falha de um serviço, `_SYSTEMD_UNIT` vem como `init.scope` enquanto o serviço real está em `UNIT`. Em sessões de usuário, `_SYSTEMD_UNIT` vem como `user@<uid>.service` e o serviço real em `USER_UNIT`. Já logs de kernel não possuem `_SYSTEMD_UNIT`, apenas `SYSLOG_IDENTIFIER=kernel`. Além disso, em 44 de 500 amostras reais de `testdata/journald.jsonl`, o campo `MESSAGE` vem serializado como array JSON de bytes (`[27, 91, ...]`) devido a sequências ANSI ou bytes binários.
- No **`apt/history.log`**, uma única operação ocupa um bloco multi-linha (`Start-Date:` ... `End-Date:`) que pode conter múltiplas ações (`Install`, `Upgrade`, `Remove`, etc.) e opcionalmente uma linha `Error:`.

## Decisão

1. **Precedência de `unit` no `journald`:** resolver via `cmp.Or(UNIT, USER_UNIT, _SYSTEMD_UNIT, SYSLOG_IDENTIFIER, _COMM)`, atribuindo o evento ao serviço ou componente real em vez de `init.scope` ou `user@1000.service`.
2. **Decode de `MESSAGE` em passagem única no `journald`:** tipo `journalMessage` implementando `json.Unmarshaler` diretamente na struct de decode:
   - String JSON → decodificada direto sem cópia intermediária (`1 alloc/op`).
   - Array JSON de inteiros `0..255` → validado contra elementos `null` e valores fora de faixa, convertido para `[]byte` e sanitizado via `logio.SanitizeUTF8`.
   - `null` ou ausente → string vazia `""`.
   - Qualquer outro tipo → `ErrInvalidMessage`.
3. **Normalização de blocos no `apt/history.log`:**
   - Cada transação (`Start-Date:` ... `End-Date:`, delimitada também por linha em branco, novo `Start-Date:` consecutivo ou EOF) vira **um evento individual** (`source: "apt"`, `unit: "apt"`).
   - Os campos relevantes são montados em ordem determinística via tabela única (`fieldSpecs`) com separador `; ` (`cmd=...; requested_by=...; install=...; upgrade=...; ...; error=...`), evitando escape ruidoso de aspas dentro do JSONL.
   - A presença de `Error:` escala automaticamente `priority` de `info` (`6`) para `err` (`3`).
4. **`dpkg.log`:** parse linha a linha preservando integralmente a ação e os argumentos após o timestamp local, com `source: "dpkg"`, `unit: "dpkg"` e `priority: info`.

## Alternativas Consideradas

- **Usar sempre `_SYSTEMD_UNIT` no `journald`:** rejeitado porque concentraria eventos de dezenas de serviços em `init.scope`, inutilizando agrupamentos por unidade.
- **Explodir cada pacote de um bloco `apt` em um evento separado:** rejeitado porque o `dpkg.log` já fornece a granularidade pacote a pacote; o papel do `apt/history.log` é preservar o contexto da transação (comando, usuário e erro).
- **Usar `[]*int` para rejeitar `null` em `MESSAGE` binário:** rejeitado por gerar uma alocação de heap por byte; a guarda `bytes.Contains(raw, []byte("null"))` rejeita `null` com zero alocações extras.

## Consequências

- **Positivas:** eventos ricos e consistentes para as regras de triagem e agregação da Fase 2/3; baixa alocação de memória em todos os parsers; alta fidelidade validada contra amostras reais anonimizadas em `testdata/`.
- **Negativas:** o formato de `msg` do `apt` usa `; ` como delimitador textual, exigindo estabilidade desse formato caso regras futuras do `hermes-pipe` façam match nele.
