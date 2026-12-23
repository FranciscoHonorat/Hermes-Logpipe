# ADR 0005 — Base compartilhada de I/O (`logio`), tolerância a linhas malformadas e subprocesso seguro

- **Status:** Aceito
- **Data:** 2026-12-23

## Contexto

Logs reais do Ubuntu expõem quatro problemas operacionais recorrentes:

1. **Linhas longas:** linhas de `Install:` no `apt/history.log` ou mensagens do `journald` podem ultrapassar o limite padrão de 64 KB do `bufio.Scanner`.
2. **Bytes não-UTF-8 e linhas corrompidas/truncadas:** amostras reais incluem bytes inválidos e blocos órfãos no início de arquivos rotacionados (como a linha 1 de `testdata/apt-history.log`). Abortar todo o stream por causa de um único registro ruim causaria perda silenciosa do restante do dia.
3. **Rotação mensal (`logrotate`):** arquivos de pacote giram para `.log.1`, `.log.2.gz`, ..., `.log.10.gz`. Ordenação lexicográfica colocaria `.10.gz` antes de `.2.gz` e inverteria a cronologia.
4. **Subprocesso `journalctl`:** não drenar `stderr` pode causar deadlock de pipe; não encerrar o grupo de processos pode deixar processos órfãos em cancelamento ou erro de consumidor.

## Decisão

Centralizar a infraestrutura de I/O em `internal/logio` (sem dependência de `internal/event`) e padronizar o comportamento dos producers:

1. **Leitura sem limite de 64 KB (`logio.ScanLines`):** baseado em `bufio.Reader.ReadBytes('\n')`, tratando LF, CRLF, EOF sem `\n` e cancelamento via `context.Context`.
2. **Sanitização UTF-8 única (`logio.SanitizeUTF8`):** delega diretamente para `strings.ToValidUTF8(string(b), "\uFFFD")`, garantindo saída UTF-8 válida em passagem única tanto para mensagens quanto para erros de `stderr`.
3. **Rotação cronológica com gzip transparente (`logio.ResolveRotatedFiles`, `OpenFile`, `ForEachRotated`):**
   - Ordenação numérica decrescente do índice de rotação (mais antigo primeiro: `.10.gz` → `.2.gz` → `.1` → `.log`), ignorando arquivos não relacionados e diretórios.
   - Fechamento determinístico de `*gzip.Reader` e `*os.File` a cada arquivo (sem `defer` em loop, evitando vazamento de file descriptors).
4. **Resiliência a registros malformados:** funções puras (`ParseLine`/`ParseBlock`) retornam erros sentinela verificáveis com `errors.Is`; no modo streaming (`ParseStream`), erros de parse são reportados via `logio.ParseErrorFunc` (com número da linha 1-based e texto sanitizado) sem interromper os registros válidos seguintes. Erros reais de I/O, de `emit` ou cancelamento de `ctx` encerram o stream imediatamente.
5. **Subprocesso `journalctl` isolado (`internal/journald`):** executa em process group próprio (`Setpgid: true`), encerra com `SIGTERM` + `WaitDelay` e drena `stderr` continuamente em um `cappedBuffer` de 64 KB (evitando deadlock e consumo ilimitado de memória).

## Alternativas Consideradas

- **Usar `bufio.Scanner` com buffer fixo aumentado:** ainda impõe teto arbitrário e falha com `bufio.ErrTooLong` em upgrades muito grandes.
- **Abortar o stream no primeiro erro de parse:** rejeitado por ser frágil diante de arquivos rotacionados no meio de um bloco ou corrupção pontual.
- **Ignorar erros de parse silenciosamente:** rejeitado por mascarar quebras de formato; o hook `ParseErrorFunc` preserva observabilidade.

## Consequências

- **Positivas:** zero duplicação de lógica de rotação, gzip, scan e UTF-8 entre `journald`, `dpkg` e `apt`; resiliência comprovada contra arquivos reais do Ubuntu; zero vazamento de FDs ou processos filhos.
- **Negativas:** o uso de `syscall.SysProcAttr{Setpgid: true}` vincula o producer `journald` a sistemas Unix/Linux (compatível com o escopo explícito do Logpipe).
