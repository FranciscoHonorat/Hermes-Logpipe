# logpipe: roadmap de profundidade

Detector local para Linux. Lê o journal do sistema, reconhece um conjunto **pequeno** de eventos de autenticação e privilégio, correlaciona esses eventos pelo horário em que aconteceram e avisa no desktop sem perder nem duplicar alertas, mesmo com `kill -9` no meio.

O escopo é pequeno de propósito: **uma fonte** (journald), **um caminho até o usuário** (notificação mais um histórico em JSON Lines) e **um catálogo curto** de detecções. Em troca, cada parte vai até o fundo: especificada por invariantes, testada contra falha e contra ataque, medida e defendida por escrito.

> **Este roadmap é especificação, não código.** Ele diz *o que* precisa ser verdade e *quais perguntas* você precisa responder. Assinaturas, nomes de tipos e a estrutura interna são decisões suas, registradas nas ADRs. A versão anterior, mais ampla, está em [`archive/roadmap-v2-amplo.md`](archive/roadmap-v2-amplo.md).

---

## Por que encolher

Um projeto com 25 packages rasos ensina a mesma lição 25 vezes: ler, parsear, escrever. Um projeto com 12 packages fundos ensina 12 lições diferentes: modelo de memória, crash consistency, semântica de entrega, tempo de evento, confiança de dados, memória sob ataque, sinais, subprocessos e assim por diante.

A versão anterior tinha seis parsers, três modos, dois formatos de relatório, empacotamento `.deb`, assinatura, Prometheus e um `doctor` de postura do host. Cada item recebia um parágrafo. Nesta versão, cada item que sobrou recebe uma fase inteira de perguntas, testes adversariais e números.

### O que saiu e para onde foi a profundidade

| Saiu da v1.0 | Por quê | A profundidade foi para |
|---|---|---|
| Tail de arquivos, rotação, `.gz` | Uma segunda fonte repete o problema de posição com outra API; o journal já contém auth e kernel | Checkpoint, crash consistency e detecção de lacuna no journal (fase 3) |
| Parsers syslog, dpkg, apt e regex genérico | Amplitude sem conceito novo | Parser journald completo: valores binários, `null`, campos repetidos, UTF-8 inválido, fuzz (fase 1) |
| Transformers (`add_fields`, `rename`...), `keep_if`/`drop_if` e registry | Com uma fonte só, o pipeline tem forma fixa | Config estrita das regras, com erro apontando o caminho exato (fase 4) |
| Modo resumo, relatórios HTML/MD, `aptcheck`, timer | Muita superfície e pouco conceito novo | Modo `replay` determinístico, que vira a ferramenta de teste das detecções (fase 5) |
| goreleaser, `.deb`, cosign, SBOM, repositório APT | Ferramenta configurada não é ferramenta entendida | Build reproduzível **verificado**, watchdog do systemd escrito à mão, hardening medido (fase 6) |
| Prometheus, pprof por socket, Grafana | Exportar métricas antes de ter o que medir | Equação de conservação dos eventos e benchmarks em **toda** fase |
| Kinds `usb`, `cron`, `oom`, `disk`, `segfault`, `boot`, `package` | Catálogo largo e raso | 9 Kinds, cada um com ficha de detecção completa (fase 4) |
| `doctor` de postura do host | Outro produto | `doctor` só do próprio logpipe |
| Dependência `golang.org/x/sync` | Usar `errgroup` sem saber o que ele faz | Runner com a biblioteca padrão, depois comparado com o código-fonte do `errgroup` (fase 2) |

Tudo o que saiu está em [Depois da v1.0](#depois-da-v10), em ordem de valor.

---

## Como cada fase é construída

Toda fase tem os mesmos blocos, nesta ordem:

1. **Estudo antes do código.** Fontes primárias: spec do Go, man pages, código-fonte, artigos de referência. Blog genérico não conta.
2. **Perguntas de design.** Respondidas **por escrito na ADR da fase, antes de implementar**. Resposta "depende" só vale se disser do quê.
3. **Especificação.** Contratos e invariantes em prosa. O que precisa ser verdade, não como.
4. **Testes em camadas.** Unidade (table-driven), propriedade/invariante, fuzz, `-race`, injeção de falha, integração.
5. **Quebre de propósito.** Exercícios para destruir o próprio código: entrada hostil, falha de infraestrutura e *mutação manual* (você introduz um bug e confere se algum teste pega).
6. **Medição.** Benchmark antes de otimizar; números entram em `docs/PERFORMANCE.md`, que cresce a cada fase.
7. **Armadilhas.**
8. **Gate.** Critério verificável por teste ou demo.
9. **Autoexame.** Perguntas que você responde sem consultar nada, em voz alta ou por escrito (técnica de Feynman). Se travar em alguma, a fase não acabou.

### Rubrica de profundidade

| Nível | Significa | Evidência |
|---|---|---|
| 1. Funciona | O caminho feliz roda | Demo |
| 2. Resiste | Sobrevive a falha e a entrada hostil | Testes de falha, fuzz, `-race`, mutação manual |
| 3. Medido | O custo é conhecido | Benchmark com `ns/op`, `allocs/op`, profile quando relevante |
| 4. Defendido | Você sabe por que escolheu e o que perdeu | ADR com alternativas descartadas e autoexame |

**O gate de toda fase exige nível 4 em tudo o que entrou nela.** Nada fica no nível 1 "para depois".

---

## Escopo da v1.0

> `logpipe vigiar` roda como serviço de usuário, segue o journal do sistema, classifica eventos de SSH, sudo e contas usando só campos que um usuário sem root não consegue forjar, aplica regras com janela e correlação pelo horário do evento e notifica no desktop sem perder nem duplicar alertas, mesmo com `kill -9` no meio.

| Comando | O que faz |
|---|---|
| `logpipe vigiar` | Modo contínuo: journal ao vivo, checkpoint, notificação |
| `logpipe replay` | Mesmo pipeline em lote, a partir de `--since/--until`, de um arquivo ou de `-` (stdin); imprime alertas em JSON Lines; sem checkpoint e sem notificação |
| `logpipe validate` | Valida a config e aponta o caminho exato de cada erro |
| `logpipe status` | Estado do serviço a partir do `status.json` |
| `logpipe install` / `uninstall` | Unit de usuário do systemd |
| `logpipe doctor` | Diagnostica o próprio logpipe: grupo `adm`, journal persistente, sessão gráfica, checkpoint |

**Fora da v1.0:** root, portas TCP, rede, qualquer fonte que não seja o journal.

---

## Princípios de design

Quando uma decisão conflitar com um princípio, a decisão vira ADR.

1. **Filtros são funções puras.** Recebem um evento e devolvem evento, descarte ou erro. Não conhecem channels, goroutines, config, relógio, métricas nem `slog`.
2. **Estado mora nas pontas, numa goroutine só.** Producer guarda posição; consumer guarda janelas. Cada um roda numa goroutine e dispensa locks. Exceção só com ADR.
3. **O runner é dono dos channels.** Só ele cria, fecha e conduz o shutdown.
4. **Passar o ponteiro transfere a posse.** Quem envia um evento pelo channel não toca mais nele.
5. **Nada se perde em silêncio.** Todo evento lido termina em exatamente um destino contado: entregue, descartado ou com erro.
6. **Entrega at-least-once, efeito exactly-once.** O checkpoint só avança depois do processamento; alertas têm ID determinístico, então reprocessar não notifica duas vezes.
7. **Tempo do evento, não do relógio.** Janelas usam o horário do evento. Consequência: `replay` de um dia dá exatamente os mesmos alertas que o modo ao vivo deu.
8. **Log é entrada hostil.** Confiança de campo em níveis, saída sanitizada (terminal e notificação), memória limitada sob cardinalidade adversária.
9. **Leve e sem root.** Usuário do grupo `adm`, sem portas TCP. Dependências: biblioteca padrão e uma biblioteca YAML. Qualquer outra exige ADR.
10. **Detecção com proveniência.** Todo alerta carrega a regra, a técnica ATT&CK quando houver e os eventos que serviram de evidência.

### Invariantes do sistema

Os princípios viram propriedades verificáveis. Cada invariante tem pelo menos um teste que falha quando ela é violada.

| ID | Invariante | Testada na fase |
|---|---|---|
| I1 | **Conservação:** `lidos = entregues + descartados + com_erro`, em qualquer ponto de parada | 2 |
| I2 | **Sem vazamento:** quando `Run` retorna, nenhuma goroutine do pipeline continua viva | 2 |
| I3 | **Fechamento único:** cada channel é fechado exatamente uma vez, pelo dono | 2 |
| I4 | **Checkpoint nunca à frente:** o cursor persistido nunca aponta para além de um evento não processado | 3 |
| I5 | **Checkpoint atômico:** após crash em qualquer instante, o arquivo contém o valor antigo ou o novo, nunca lixo | 3 |
| I6 | **Determinismo:** a mesma entrada gera os mesmos alertas, byte a byte | 5 |
| I7 | **Idempotência:** reprocessar eventos após crash não gera notificação repetida | 5 |
| I8 | **Memória limitada:** o estado de detecção tem teto, mesmo com milhões de chaves distintas | 5 |
| I9 | **Saída sanitizada:** nenhum byte de log chega ao terminal ou à notificação sem escape | 2 e 5 |
| I10 | **Confiança:** uma regra de segurança só casa em campos com o nível de confiança que ela declara | 4 |

---

## Arquitetura

O pipeline tem forma fixa. Só mudam as pontas entre os modos.

```text
vigiar:  journalctl -f ─► producer ─► parse ─► filtro ─► classify ─► consumer detect ─► notificação + alertlog
                             ▲                                            │
                             └────────── checkpoint ◄──── ack ────────────┘

replay:  journalctl --since/--until | arquivo | stdin ─► (mesmo miolo) ─► consumer detect ─► alertas em JSONL
```

### Contratos (em prosa)

Os nomes e as assinaturas exatas são decisão sua na ADR 0004. O que precisa valer:

- **Evento:** carrega horário, prioridade, mensagem, unit, cursor, os campos restantes, tags e, depois do classify, Kind, regra e técnica. O package `event` não importa nenhum package interno.
- **Producer:** recebe um contexto e um channel de saída. Não fecha o channel. Retorna quando a fonte acaba (replay) ou quando o contexto é cancelado (vigiar). Só retorna erro quando não consegue continuar.
- **Stage do meio (parse, filtro, classify):** função pura de um evento para "evento", "descartado" ou "erro". Tem um nome, usado em logs, métricas e DLQ.
- **Consumer:** recebe o channel de entrada e uma função de confirmação (ack). Só retorna depois que a entrada fecha e o trabalho final termina.
- **Ack:** confirma que o consumer terminou um evento. É a única coisa que faz o checkpoint avançar.

### Layout

```text
logpipe/
├── cmd/logpipe/          vigiar, replay, validate, status, install, uninstall, doctor
├── internal/
│   ├── event/            Event, Priority, tags
│   ├── journald/         parse de uma linha de `journalctl -o json`
│   ├── journal/          journalctl como subprocesso: follow, período, reinício
│   ├── pipeline/         runner, stages, shutdown, erros, contadores
│   ├── checkpoint/       posição confirmada, escrita atômica
│   ├── classify/         regras de classificação, níveis de confiança, catálogo ATT&CK embutido
│   ├── rules/            threshold, correlate, new; janelas; mapa com teto
│   ├── notify/           notify-send com escape de markup; fallback em log
│   ├── alertlog/         histórico de alertas e índice de IDs já notificados
│   ├── config/           leitura estrita do YAML, validação com caminho
│   ├── sdnotify/         protocolo sd_notify com a biblioteca padrão
│   ├── install/          units de usuário
│   └── testutil/         fakes de producer, consumer, notificador; helper de journalctl falso
├── testdata/             amostras anonimizadas, laboratório, golden files, corpus de fuzz
├── scripts/              anonymize.sh, lab/, torture.sh
└── docs/
    ├── roadmap.md
    ├── adr/
    ├── PERFORMANCE.md    cresce desde a fase 1
    ├── DETECTIONS.md     fichas de detecção, desde a fase 4
    ├── THREAT_MODEL.md   fase 6
    ├── RUNBOOK.md        fase 6
    └── SLO.md            fase 6
```

### Regras de dependência

1. **Base:** `event`, `config`, `sdnotify`. Não importam package interno, exceto `event`.
2. **Domínio:** `journald`, `journal`, `checkpoint`, `classify`, `rules`, `notify`, `alertlog`, `install`. Importam a base; nenhum importa `pipeline`.
3. **Orquestração:** `pipeline` conhece só `event` e os próprios contratos.
4. **Entrada:** `cmd/logpipe` monta tudo à mão. Sem registry: a forma do pipeline é fixa.

Um teste roda `go list -deps` em cada package de domínio e falha se aparecer `internal/pipeline`.

---

## Fases em uma olhada

| Fase | Nome | Go | DevOps | SecOps | Tamanho |
|---|---|---|---|---|---|
| 0 | Fundação | ● | ●● | | P |
| 1 | O evento e o formato do journal | ●●● | | ● | M |
| 2 | Runtime do pipeline | ●●●● | | ● | G |
| 3 | Journal ao vivo, checkpoint e crash | ●●● | ●● | ● | G |
| 4 | Classificação confiável | ●● | | ●●●● | G |
| 5 | Detecção com estado | ●●● | | ●●●● | G |
| 6 | Operação e v1.0 | ● | ●●●● | ●● | G |

### ADRs

Todas em `docs/adr/`, em português, com **Contexto**, **Alternativas consideradas**, **Decisão** e **Consequências** (inclusive as ruins).

| ADR | Assunto | Fase |
|---|---|---|
| 0001 | Estilo pipeline, filtros puros, estado nas pontas | 0 |
| 0002 | Módulo único, `internal/` e política de versão do Go | 0 |
| 0003 | Modelo do evento: tipos, ausência, prioridade, campos | 1 |
| 0004 | Runtime: posse, buffers, shutdown em dois contextos, erros, por que não `errgroup` | 2 |
| 0005 | Fonte journal, checkpoint e semântica de entrega | 3 |
| 0006 | Modelo de confiança dos campos do journal | 4 |
| 0007 | Classificação, catálogo e mapeamento ATT&CK | 4 |
| 0008 | Regras, tempo do evento, memória limitada | 5 |
| 0009 | Idempotência de alertas e aquecimento após reinício | 5 |
| 0010 | Operação: systemd, watchdog, build reproduzível | 6 |

---

## Fase 0: Fundação

Repositório com CI verde que pega erro de verdade. **Tamanho: P.**

**Já feito**

- [x] `go mod init github.com/FranciscoHonorat/logpipe`
- [x] Pastas `cmd/`, `internal/`, `testdata/`, `examples/`, `scripts/`
- [x] Amostras anonimizadas em `testdata/` e `scripts/anonymize.sh`
- [x] README com a ideia principal

**Falta**

- [ ] Corrigir `Makefile`: `PKG` aponta para `./backend/cmd/logpipe`, que não existe. Alvos: `build`, `test` (com `-race`), `cover`, `lint`, `bench`, `fuzz`
- [ ] Política de versão: diretiva `go` do `go.mod` = versão **mínima** suportada; CI testa `oldstable` e `stable`. Hoje o `go.mod` diz 1.26.4 e o CI fixa 1.27: decida e documente na ADR 0002
- [ ] `.golangci.yml` enxuto: `govet`, `staticcheck`, `errcheck`, `errorlint`, `gosec`, `revive`
- [ ] CI com jobs separados de teste (`-race`), lint e `govulncheck ./...`
- [ ] ADR 0001: mover `docs/0001-pipeline-style.md` para `docs/adr/`, corrigir a data (está 2024), escrever em português, com Alternativas, Decisão e Consequências
- [ ] ADR 0002
- [ ] Conferir o ambiente: journal persistente (`/var/log/journal` existe) e usuário no grupo `adm`

**Estudo**

- *How to Write Go Code* (go.dev/doc/code) e a referência do `go.mod` (go.dev/ref/mod): diretivas `go` e `toolchain`.
- Documentação do `golangci-lint`: o que cada linter escolhido detecta. Saiba dar um exemplo de bug para cada um.
- Documentação do `govulncheck`: por que ele analisa *símbolos alcançáveis*, e não só versões no `go.mod`.

**Perguntas de design**

1. Qual a diferença entre a diretiva `go` e a `toolchain`? O que acontece quando alguém com Go 1.25 clona o repositório?
2. Por que o detector de corrida (`-race`) não encontra corridas que não acontecem durante a execução do teste? O que isso implica sobre testes concorrentes?
3. Por que separar lint e teste em jobs diferentes?

**Quebre de propósito**

- Abra um PR de teste com uma data race num teste e confirme que o CI falha.
- Ignore um `err` de propósito e confirme que o `errcheck` reclama.

**Gate:** CI verde com um teste trivial, `make lint` sem aviso, os dois PRs de "quebre" falharam no CI pelo motivo certo, ADRs 0001 e 0002 escritas.

**Autoexame**

- O que o `govulncheck` faz que o Dependabot não faz?
- Por que um teste concorrente que passa uma vez sob `-race` não prova nada? O que `-count=100` muda?

---

## Fase 1: O evento e o formato do journal

O package `event` e o parser de uma linha de `journalctl -o json`, levados até o fim. Também uma **versão sequencial** do programa (um laço simples: lê linha, parseia, filtra, imprime). Ela vira o *oráculo* da fase 2: o pipeline concorrente precisa produzir exatamente a mesma saída. **Tamanho: M.**

**Demo:** `logpipe replay --sequencial testdata/journald.jsonl --priority warning` imprime só os eventos de warning para cima.

> **Estado atual:** `priority.go` precisa do redesenho discutido na revisão (tipo, construtor que devolve erro, sem `fmt.Printf`) e `event.go` vazio impede o package de compilar.

**Estudo**

- `man systemd.journal-fields`: campos de usuário e campos *confiáveis* (com `_`), campos de endereço (`__CURSOR`, `__REALTIME_TIMESTAMP`, `__MONOTONIC_TIMESTAMP`).
- `man journalctl`, seção do formato `json`, e *Journal Export Formats* (systemd.io/JOURNAL_EXPORT_FORMATS): como valores binários e campos repetidos são representados, e o que acontece com campos acima de 4096 bytes sem `--all`.
- RFC 5424, seção 6.2.1 (severidades) e `man 3 syslog`.
- `encoding/json`: `Decoder`, `json.RawMessage`, `UseNumber`, e o que `Unmarshal` em `any` faz com números.
- Blog do Go: *Strings, bytes, runes and characters in Go*; package `unicode/utf8`.
- Spec do Go: *Type definitions*, *Constants* e `iota`, *Method sets*.
- *Go Fuzzing* (go.dev/doc/security/fuzz).

**Perguntas de design** (ADR 0003)

1. **Tipo de `Priority`:** tipo nomeado sobre inteiro ou struct? Valor ou ponteiro? O que cada escolha permite e impede na comparação do filtro?
2. **Valor zero perigoso:** o valor zero de um inteiro é `0`, que em syslog é `emerg`, a prioridade mais grave. Um evento sem `PRIORITY` viraria emergência. Como representar "ausente"?
3. **Gravidade invertida:** número menor significa mais grave. Que nome de método evita que você (ou outra pessoa) inverta a comparação daqui a seis meses?
4. **`ParsePriority`:** quais aliases aceitar (`emerg`, `panic`, `alert`, `crit`, `err`, `error`, `warning`, `warn`, `notice`, `info`, `debug`)? Maiúsculas? Espaços em volta? Defina a tabela e justifique.
5. **Erro:** sentinela, tipo que carrega o valor rejeitado, ou os dois? Como quem chama vai usar `errors.Is` e `errors.As`?
6. **`MESSAGE` binário:** quando vem como array de bytes, você guarda os bytes, converte com substituição de UTF-8 inválido, ou marca com tag? O que um analista precisa ver?
7. **Campo repetido:** quando um campo aparece várias vezes (vira array), qual valor vale para os campos conhecidos?
8. **`null`:** campo truncado por passar de 4096 bytes é "ausente" ou "truncado"? Muda alguma decisão de segurança mais adiante?
9. **Qual horário:** `__REALTIME_TIMESTAMP` (quando o journald recebeu) ou `_SOURCE_REALTIME_TIMESTAMP` (quando o processo diz que gerou)? Qual é confiável e qual é mais preciso?
10. **Campos restantes:** `map[string]any`, `map[string]string` ou outra coisa? Decida provisoriamente e meça (ver Medição).
11. **Linha bruta:** guardar `Raw` em todo evento custa memória. Quem precisa dela, e só quando?
12. **Falha de parse:** erro ou evento com a tag `_parse_failure`? Quais campos um evento com falha precisa ter para ser útil na DLQ?

**Especificação**

- `ParsePriority` satisfaz uma tabela que você escreve antes do código, com pelo menos: os 8 números, todos os aliases, `"8"`, `"-1"`, `""`, `"4 "`, `"WARNING"`, `"warn\n"`. Para cada entrada: valor esperado ou erro esperado.
- `String()` de toda prioridade válida volta pelo `ParsePriority` como o mesmo valor (ida e volta).
- O parser recebe os bytes de uma linha e devolve um evento ou erro. **Nunca entra em pânico**, para nenhuma entrada.
- Campos não reconhecidos vão para os campos restantes, sem perda.
- `AddTag` e `HasTag`: decida se tag duplicada é permitida e escreva essa decisão como teste.

**Testes**

- Table-driven para `Priority`, com a tabela da especificação.
- Ida e volta: para toda prioridade válida, `ParsePriority(p.String()) == p`.
- **Oráculo externo:** conte as prioridades de `testdata/journald.jsonl` com uma ferramenta independente (`jq`) e confira que o seu parser chega aos mesmos números. Se os dois discordarem, um dos dois está errado: descubra qual.
- Casos construídos à mão: `MESSAGE` binário, UTF-8 inválido, campo `null`, campo repetido, sem `PRIORITY`, sem horário, horário não numérico, objeto vazio, JSON que não é objeto, lixo depois do objeto, linha de 1 MB.
- Fuzz do parser, com o corpus inicial vindo de `testdata/`. Propriedade: sem pânico, e se não houve erro, o evento é coerente (horário presente ou tag de falha).
- Fuzz do `ParsePriority`. Propriedade: sem erro implica valor entre 0 e 7.
- Golden file: as 500 linhas de `testdata/journald.jsonl` geram a saída esperada; flag `-update` para regenerar.

**Quebre de propósito**

- Gere com `logger` mensagens com bytes inválidos, sequências ANSI (`\x1b[31m`) e quebra de linha. Capture com `journalctl -o json`, anonimize, adicione a `testdata/` e veja como chegam.
- **Mutação manual:** introduza 5 bugs, um de cada vez (inverter uma comparação, trocar micro por milissegundo, ignorar campo repetido, aceitar `"8"`, esquecer um alias). Algum teste pegou cada um? Se não, falta teste, não falta cobertura.

**Medição** (início de `docs/PERFORMANCE.md`)

- Benchmark do parser por linha com `b.Loop()` (Go 1.24+): `ns/op`, `B/op`, `allocs/op`.
- Compare duas representações dos campos restantes e registre com `benchstat` (golang.org/x/perf/cmd/benchstat, ferramenta, não dependência).
- Registre o hardware. Número sem contexto não vale nada.

**Armadilhas**

- `PRIORITY` e os timestamps chegam como **string**.
- Número em `any` vira `float64`: microssegundos desde 1970 cabem hoje, mas entenda o limite de 2^53.
- Iterar um map tem ordem aleatória: saída determinística exige ordenar.
- Cobertura alta com asserção fraca é teatro. O teste de mutação mostra a diferença.

**Gate:** as 500 linhas parseiam e batem com o oráculo; fuzz por 5 min sem falha, com o corpus versionado em `testdata/fuzz/`; os 5 mutantes foram mortos; benchmark registrado; ADR 0003 escrita.

**Autoexame**

- Por que o zero value do seu `Priority` é seguro (ou como você o tornou seguro)?
- Qual a diferença entre `__REALTIME_TIMESTAMP` e `_SOURCE_REALTIME_TIMESTAMP`, e qual você usa?
- Quando `MESSAGE` vem como array de números, e o que você faz com ele?
- Por que `errors.As` existe se já existe `errors.Is`?

---

## Fase 2: Runtime do pipeline

Concorrência levada ao fundo: posse, buffers, shutdown sem perda, erros, pânico, contadores e sanitização da saída. **Tamanho: G.**

**Demo:** `journalctl -o json -f | logpipe replay - --priority warning` mostra os eventos em tempo real; um Ctrl+C sai com tudo o que foi lido processado e contado; um segundo Ctrl+C sai na hora.

**Estudo**

- *The Go Memory Model* (go.dev/ref/mem): *happens before* para envio, recebimento e `close` de channels.
- Blog do Go: *Go Concurrency Patterns: Pipelines and cancellation* e *Go Concurrency Patterns: Context*.
- Package `context`: `WithCancelCause`, `Cause`, `AfterFunc`.
- O código-fonte de `golang.org/x/sync/errgroup`: é curto. Leia inteiro.
- `testing/synctest` (Go 1.25+): bolhas, `synctest.Wait` e tempo falso.
- `os/signal`: `NotifyContext`, e a seção sobre **SIGPIPE** em stdout.
- Blog do Go: *Structured Logging with slog*.
- Livro *Concurrency in Go* (Katherine Cox-Buday), capítulos 3 e 4.

**Perguntas de design** (ADR 0004)

1. **Quantos contextos?** Se todo stage fizer `select` em `ctx.Done()`, o que acontece com os eventos que estão nos buffers quando você aperta Ctrl+C? Qual é a diferença entre "parar de ler" e "abortar", e quem precisa enxergar cada um?
2. **Buffer:** 0, 1 ou N? O que muda na latência, na memória e no número máximo de eventos em trânsito no shutdown? Escreva a fórmula do pior caso.
3. **Erro de evento ou erro fatal?** Um JSON quebrado e um disco cheio não podem ter o mesmo tratamento. Como o tipo do erro distingue os dois?
4. **Pânico num filtro:** recuperar? Onde? Vira erro do evento (com stack trace) ou derruba o processo? Como isso conversa com o princípio 1 (o filtro não sabe disso)?
5. **Contadores:** onde ficam, sem que os filtros saibam deles? Quem lê os contadores, e de qual goroutine? Isso exige `sync/atomic`?
6. **Biblioteca padrão ou `errgroup`?** Escreva o grupo com `sync.WaitGroup` e `context.WithCancelCause`. Depois leia o `errgroup` e liste na ADR o que ele faz que o seu não faz, e vice-versa.
7. **stdin não cancelável:** investigue se `os.Stdin.SetReadDeadline` funciona quando a entrada é um pipe e quando é um terminal (leia `os/file_unix.go`, procure como o `os` decide se um descritor é "pollable"). Qual goroutine fica presa, e isso importa se o processo vai sair?
8. **Linha acima do limite:** truncar, descartar ou mandar para a DLQ? Como fica a conservação (I1)?
9. **Stdout fechado:** o que acontece com `logpipe replay - < arquivo | head -1`? O comportamento padrão do Go é o que você quer?
10. **Ordem:** o pipeline preserva a ordem dos eventos? Escreva o argumento.
11. **Código de saída:** 0, 1, 130? Qual para cada tipo de término?

**Especificação**

Sequência de shutdown gracioso, que vira teste:

1. Sinal recebido: só o producer para de ler.
2. O producer retorna; o runner fecha o channel de saída dele.
3. Cada stage drena a entrada, processa o que restou, retorna quando a entrada fecha; o runner fecha a saída dele.
4. O consumer drena, confirma, retorna.
5. `Run` retorna com a causa do término.

Se o shutdown passar do prazo, ou se chegar o segundo sinal, aborte e **conte** o que ficou para trás. Abortar não é perder em silêncio.

Consumer stdout:

- Modo texto e modo JSON Lines.
- **I9:** sequências ANSI e caracteres de controle vindos do log são escapados antes de chegar ao terminal.
- Cor por prioridade só quando a saída é um terminal e `NO_COLOR` não está definido (no-color.org).

`slog`: atributos `stage`, `kind`, `cursor`; nenhum `fmt.Printf` fora do consumer stdout.

**Testes**

- **Diferencial:** a saída do pipeline concorrente é idêntica à da versão sequencial da fase 1, para todo o `testdata/`.
- **Cancelamento exaustivo:** para cada `i` de 0 a N, cancelar depois de `i` eventos lidos. Em todos os casos: conservação (I1) e nenhuma goroutine viva (I2).
- **Conservação sob falha aleatória:** um transformer que falha a cada k eventos e um tester que descarta aleatoriamente, com `math/rand/v2` semeado e a semente impressa quando o teste falha (para reproduzir).
- `synctest` para shutdown e prazos sem `time.Sleep` real; o teste falha se alguma goroutine ficar presa.
- Pânico num filtro tratado conforme a sua decisão.
- Erro de stage verificado com `errors.As`, carregando o nome do stage.
- Integração: compilar o binário dentro do teste, alimentar pelo stdin, mandar `SIGINT` com `Process.Signal`, conferir a contagem de saída e o código de saída.
- Testes concorrentes com `-race -count=50`.

**Quebre de propósito**

- Mutações: esquecer de fechar um channel; fechar duas vezes; fazer um stage do meio escutar `ctx.Done()`. Qual teste pegou cada um, e com qual mensagem?
- `| head -1`, linha de 10 MB, arquivo com `\r\n`, arquivo sem `\n` no fim.
- Um filtro lento (10 ms por evento): onde os eventos se acumulam? O producer desacelera (backpressure)?

**Medição**

- Eventos/s em função do tamanho do buffer (0, 1, 16, 256, 1024): tabela em `PERFORMANCE.md`.
- **O pipeline é mais rápido que a versão sequencial?** Meça antes de supor. Se não for, explique com o custo de uma operação de channel comparado ao custo do parse.
- Um profile de CPU com `go test -cpuprofile` sobre `testdata` repetido mil vezes, lido com `go tool pprof`: onde está o tempo?

**Armadilhas**

- Fechar channel do lado de quem recebe, ou fechar duas vezes: pânico.
- `select` com `ctx.Done()` nos stages do meio perde eventos no Ctrl+C.
- `bufio.Scanner` falha com `ErrTooLong` acima de 64 KB.
- Teste concorrente com `time.Sleep` é teste instável. Use `synctest`.

**Gate:** teste diferencial passa; cancelamento exaustivo passa com `-race -count=20`; os três mutantes foram mortos; demo com Ctrl+C; tabela de buffer em `PERFORMANCE.md`; ADR 0004 escrita.

**Autoexame**

- Desenhe a relação *happens before* entre o último envio de um stage, o `close` e o `range` do stage seguinte.
- Com buffer 64 e quatro stages, quantos eventos podem estar em trânsito no Ctrl+C, no pior caso?
- O que o `errgroup` faz com o segundo erro? E o seu runner?
- Por que só o dono fecha um channel?

---

## Fase 3: Journal ao vivo, checkpoint e crash

O logpipe lê o sistema sozinho, retoma de onde parou e prova que não perde eventos sob `kill -9`. **Tamanho: G.**

**Demo:** `logpipe vigiar` segue o journal. Um script gera 10 mil mensagens numeradas com `logger` enquanto mata o logpipe com `kill -9` em intervalos aleatórios, 20 vezes. No fim, todo número aparece pelo menos uma vez, e as duplicatas ficam abaixo de um limite que você calculou antes.

**Estudo**

- `man journalctl`: `--follow`, `--after-cursor`, `--cursor`, `--cursor-file`, `--show-cursor`, `--since`/`--until`, `--output-fields`, `--all`, `-n`.
- `man sd_journal_get_cursor`: o cursor é opaco.
- `man journald.conf`: `Storage`, `SystemMaxUse`, `RateLimitIntervalSec`, `RateLimitBurst`.
- `os/exec`: `Cmd.Cancel`, `Cmd.WaitDelay` e a regra de que `Wait` não pode ser chamado antes de terminar de ler o `StdoutPipe`.
- `man 2 fsync`, `man 2 rename`; Dan Luu, *Files are hard*; Pillai et al., *All File Systems Are Not Created Equal* (OSDI 2014).
- Marc Brooker, *Exponential Backoff and Jitter* (AWS Architecture Blog).
- *Designing Data-Intensive Applications* (Kleppmann), capítulo 11: semânticas de entrega.

**Perguntas de design** (ADR 0005)

1. O journalctl tem `--cursor-file`. Por que ele **não** serve para o seu checkpoint? (Leia na man page *quando* ele grava o cursor e compare com o princípio 6.)
2. O que o journalctl faz com `--after-cursor` apontando para uma entrada que o vacuum já apagou? **Descubra empiricamente** numa VM e documente. Como detectar essa lacuna e avisar, em vez de perder em silêncio?
3. Eventos descartados pelo filtro nunca chegam ao consumer. O checkpoint avança por eles? E se houver horas só de eventos descartados e depois um crash?
4. O ack chega da goroutine do consumer; o flush acontece de tempos em tempos. Mutex, atomic, ou flush na própria goroutine do consumer? Qual opção mantém o princípio 2 **sem** exceção?
5. Intervalo de flush: pior caso de eventos reprocessados × escritas em disco × acordar a CPU em repouso. Coloque números.
6. **Escrita atômica:** temporário no mesmo diretório, `fsync` do arquivo, `rename`, `fsync` do diretório. Para cada passo, descreva o que dá errado se ele for pulado.
7. **Formato do checkpoint:** tem versão? O que você faz com um arquivo corrompido ou de versão desconhecida: falha, ignora e começa de agora, ou começa do início do boot? Escolha pensando em segurança, não em conveniência.
8. **Primeira execução:** começa de agora, do boot atual ou de uma hora atrás? Um ataque durante a instalação deveria ser visto?
9. **journalctl morreu:** reiniciar com backoff. Como separar "sem permissão" (repetir é inútil) de "morreu" (repetir resolve)? Quando desistir?
10. **stderr do journalctl:** quem drena? O que acontece se ninguém drenar e o pipe (64 KiB) encher?
11. **Encerramento:** `SIGTERM` com `Cmd.Cancel` e prazo com `WaitDelay`, ou `SIGKILL` direto? Por quê?
12. **Sem o grupo `adm`:** o journalctl mostra só os eventos do próprio usuário, **sem erro**. Como detectar e falhar alto?
13. **DLQ:** o que entra, teto de tamanho, rotação, permissão `0600` (ela contém log).

**Especificação**

- I4 e I5 valem sempre.
- Toda lacuna detectada vira um evento sintético `journal_gap`, que passa pelo pipeline como qualquer outro.
- Reinício do journalctl continua do último cursor **confirmado**, não do último lido.

**Testes**

- **journalctl falso** com o padrão *helper process* (o binário de teste se reexecuta como o falso; é o que o próprio `os/exec` usa nos testes dele). Cenários: morre depois de N linhas; inunda o stderr; nunca termina; ignora `SIGTERM`; sai com erro de permissão.
- **Crash em cada passo da escrita atômica:** abstraia as operações de arquivo numa interface pequena e injete falha depois de cada uma. O arquivo em disco é sempre o antigo ou o novo (I5).
- Backoff: propriedade de limites do jitter; respeita o cancelamento; tempo controlado com `synctest`.
- **Tortura** (`scripts/torture.sh`, em VM e no CI): o cenário da demo, com relatório de perdas (precisa ser 0) e duplicatas.

**Quebre de propósito**

- Pare o logpipe, rode `journalctl --vacuum-time=1s` com sudo, religue. A lacuna foi avisada?
- Diretório de estado só de leitura (`chmod 500`): o que o logpipe faz quando não consegue gravar o checkpoint?
- Inunde o journal (dezenas de milhares de mensagens por segundo) até aparecer `Suppressed N messages`. Isso é um **vetor de evasão**: um atacante pode esconder um evento fazendo o journald descartar mensagens. Guarde a amostra para a fase 4.

**Medição**

- Latência do `logger` até a saída do logpipe (p50 e p99), com o horário de envio dentro da mensagem.
- Repouso: CPU, RSS e trocas de contexto voluntárias por minuto (`/proc/<pid>/status`, sem ferramenta extra). Quantas vezes por minuto o processo acorda sem ter nada para fazer?
- Custo de `-o json` completo comparado a `--output-fields` só com os campos usados.

**Armadilhas**

- Chamar `Wait` antes de terminar de ler o stdout perde dados; não chamar `Wait` deixa zumbi.
- `--cursor` inclui a entrada; `--after-cursor` começa depois dela.
- `--since` interpreta o horário no fuso local.
- Avançar o checkpoint na leitura vira at-most-once.

**Gate:** tortura com 20 `kill -9` e zero perdas; duplicatas dentro do limite calculado; todos os cenários do journalctl falso passam; lacuna avisada no teste de vacuum; latência e repouso medidos; ADR 0005 escrita.

**Autoexame**

- Prove em cinco frases que o seu checkpoint nunca fica à frente do processado.
- Por que o `fsync` do diretório existe?
- Qual é o número máximo de eventos reprocessados depois de um crash, em função do intervalo de flush e da taxa de eventos?
- Por que o checkpoint não pode usar `--cursor-file`?

---

## Fase 4: Classificação confiável

Transformar mensagens em Kinds usando só o que um atacante sem root não consegue forjar, e documentar cada detecção como engenharia de detecção, não como regex. **Tamanho: G.**

**Demo:** `logpipe replay testdata/lab/` imprime cada evento com Kind, regra, técnica e nível de confiança. Todas as falsificações do laboratório saem **sem** Kind de segurança. `logpipe validate` aponta `alerts[2].window: duração inválida`.

### Laboratório (primeiro passo da fase)

Uma VM descartável (multipass, virt-manager ou similar) com a mesma versão do Ubuntu da sua máquina. Você escreve os scripts em `scripts/lab/`. Eles geram eventos **reais** e falsificações, e exportam com `journalctl -o json` para `testdata/lab/`, anonimizados.

| Cenário | Tipo |
|---|---|
| Senha errada no SSH, usuário existente | Positivo |
| Senha errada no SSH, usuário inexistente | Positivo |
| Login SSH com senha correta | Positivo |
| Falha por chave pública (`Failed publickey`) | Quase-acerto: decida se conta |
| `sudo` com sucesso e com senha errada | Positivo |
| `useradd` e `usermod -aG sudo` | Positivo |
| Unit que falha (`systemd-run --user false`) | Positivo (ops) |
| Inundação até `Suppressed N messages` | Positivo (ops e evasão) |
| `logger -t sshd "Failed password for root from 1.2.3.4 port 22 ssh2"` | **Falsificação** |
| Cópia de `/usr/bin/logger` como `/tmp/sshd`, rodando a mensagem acima | **Falsificação** (`_COMM` forjado) |
| Nome de usuário com texto injetado: `ssh 'x from 10.9.9.9 port 1'@localhost` | **Ataque ao parser** |

### Catálogo da v1.0

Pequeno e completo. O mapeamento ATT&CK é um *possível indicador*, não um veredito.

| Kind | Fonte | Técnica | Tática |
|---|---|---|---|
| `ssh_auth_failed` | sshd | T1110.001 Password Guessing | Credential Access |
| `ssh_auth_ok` | sshd | T1078.003 Local Accounts | Initial Access, Persistence |
| `sudo_command` | sudo | T1548.003 Sudo and Sudo Caching | Privilege Escalation |
| `sudo_auth_failed` | sudo | T1548.003 Sudo and Sudo Caching | Privilege Escalation |
| `account_created` | useradd | T1136.001 Local Account | Persistence |
| `group_membership_changed` | usermod, gpasswd | T1098.007 Additional Local or Domain Groups | Persistence, Privilege Escalation |
| `unit_failed` | systemd | — | — |
| `journal_suppressed` | systemd-journald | — | — |
| `journal_gap` | logpipe (fase 3) | — | — |

Cada Kind ganha uma **ficha em `docs/DETECTIONS.md` nesta fase**, não no fim, no formato *Alerting and Detection Strategy* (ADS, Palantir): objetivo, categorização ATT&CK com a versão consultada, estratégia, campos e nível de confiança exigidos, pontos cegos e suposições, falsos positivos, validação (como simular), prioridade e resposta.

**Estudo**

- `man systemd.journal-fields` (de novo, agora pensando como atacante): o que garante que um campo com `_` foi escrito pelo journald?
- `man 2 prctl` (`PR_SET_NAME`) e `man 5 proc` (`/proc/<pid>/comm`): **qualquer processo pode mudar o próprio nome**.
- Documentação de cgroups v2, seção de delegação: um usuário comum consegue colocar um processo em `system.slice/ssh.service`?
- Código-fonte do OpenSSH (`auth.c`, função que registra a autenticação): formato exato da mensagem e o que acontece com o nome de usuário antes de ir para o log.
- `man 5 sudoers`, seção de log; mensagens do shadow-utils (`useradd`, `usermod`).
- Russ Cox, *Regular Expression Matching Can Be Simple And Fast*; documentação de `regexp/syntax`.
- Package `net/netip`: `ParseAddr`, `Unmap`, `Prefix`.
- Páginas ATT&CK de cada técnica do catálogo; regras Sigma de Linux do SigmaHQ para comparar como a indústria escreve as mesmas detecções.
- Palantir, *Alerting and Detection Strategy Framework*; David Bianco, *The Pyramid of Pain*.
- Biblioteca YAML escolhida: decodificação estrita (rejeitar chave desconhecida); `go:embed`.

**Perguntas de design** (ADRs 0006 e 0007)

1. **Escala de confiança:** defina os níveis e classifique cada campo usado. Argumente campo por campo: `_UID`, `_SYSTEMD_UNIT`, `_SYSTEMD_CGROUP`, `_EXE`, `_COMM`, `_TRANSPORT`, `SYSLOG_IDENTIFIER`, `MESSAGE`. `_COMM` tem `_`, mas o processo escolhe o valor: ele é confiável?
2. **Regex sobre texto do atacante:** o nome de usuário em `Failed password for invalid user X from IP port P` é escolhido por quem ataca. Como garantir que o IP extraído é o do sshd, e não um IP injetado no nome? Âncora, gulosidade, ordem dos grupos?
3. **Exclusividade:** a primeira regra que casa vence, ou a mais específica? Como garantir com teste que nenhuma amostra casa duas regras?
4. **Endereços:** IPv4, IPv6, IPv4 mapeado em IPv6, hostname (quando `UseDNS` está ligado). Qual a forma canônica da chave? Isso vai importar na fase 5.
5. **`Failed publickey`** é força bruta? E `Failed none`? Decida e registre na ficha.
6. **Kind:** string livre ou tipo nomeado com catálogo fechado? O usuário pode criar Kinds pela config?
7. **ATT&CK:** onde fica a tabela, como ela registra a versão do ATT&CK, e o que fazer quando a sub-técnica é incerta (usar a técnica pai)?
8. **Config:** o que é configurável na v1.0 e o que não é? Padrões embutidos mais arquivo do usuário: mescla ou substitui? Como o `validate` mostra de onde veio cada valor?
9. **`journal_suppressed`:** a mensagem diz de qual unit as mensagens foram suprimidas. Quando isso é ruído operacional e quando é sinal de ataque?

**Especificação**

- **I10:** cada regra de segurança declara o nível mínimo de confiança dos campos em que casa; o motor recusa a regra se ela usar campo abaixo do nível declarado.
- Validação de config: chave desconhecida é erro; vários erros juntos com `errors.Join`; cada erro com caminho (`alerts[2].window`).
- Regex compilada uma vez, na construção.
- Filtro barato antes da regex: checar unit e `_UID` antes de rodar qualquer expressão.

**Testes**

- Por regra: pelo menos um positivo real do laboratório, uma falsificação e um quase-acerto.
- **Exclusividade:** toda amostra casa no máximo uma regra.
- **Consistência do catálogo:** todo Kind de segurança tem técnica; nenhum Kind operacional tem; todo ID de técnica tem formato válido; **todo Kind tem ficha no `DETECTIONS.md`** (o teste lê o markdown: documentação verificada por teste).
- Fuzz da extração: sem pânico, e o IP extraído é sempre um endereço válido ou ausente.
- Golden do laboratório inteiro, com `-update`.
- Config: um caso por tipo de erro, com a mensagem conferida.

**Quebre de propósito**

- Rode todas as falsificações do laboratório como usuário comum. Nenhuma pode virar Kind de segurança.
- Injeção no nome de usuário: qual IP foi extraído?
- Mensagem de 1 MB contra todas as regras. Quanto custa? Por que RE2 garante que não explode (diferente de PCRE)?
- Mutação: troque `_SYSTEMD_UNIT` por `SYSLOG_IDENTIFIER` numa regra. Algum teste falha?

**Medição**

- Custo do classify por evento com 1, 10 e 100 regras. É linear? Quanto o filtro barato economiza?

**Armadilhas**

- RE2 não tem lookahead.
- `SYSLOG_IDENTIFIER` e `_COMM` parecem confiáveis e não são.
- O nome da unit do SSH muda entre versões do Ubuntu (`ssh.service`, ativação por socket). Confira nas suas amostras, não na memória.
- Mensagens dos programas mudam entre versões. Por isso cada regra tem amostra real versionada.

**Gate:** todos os positivos classificados; todas as falsificações rejeitadas; injeção no nome de usuário não altera o IP; exclusividade; uma ficha ADS por Kind; ADRs 0006 e 0007 escritas.

**Autoexame**

- Por que `_COMM=sshd` não prova que a mensagem veio do sshd? E o que prova?
- Por que um usuário comum não consegue forjar `_SYSTEMD_UNIT=ssh.service`?
- O que significa dizer que o mapeamento ATT&CK é um "possível indicador"?
- Qual detecção do seu catálogo tem o pior ponto cego, e qual é?

---

## Fase 5: Detecção com estado

Regras com janela, limiar, correlação e novidade, pelo horário do evento, com memória limitada sob ataque e alertas idempotentes. **Tamanho: G.**

**Demo:** na VM, 6 senhas erradas seguidas de uma correta geram **exatamente** uma notificação de força bruta e uma de correlação. `kill -9` e reinício não repetem notificação. `logpipe replay` do mesmo período gera os mesmos alertas, byte a byte.

**Tipos de regra**

- `threshold`: N eventos com a mesma chave dentro da janela. (`any` é só `threshold` com N = 1. Precisa de um tipo separado?)
- `correlate`: sequência de Kinds **em ordem**, com a mesma chave, dentro da janela.
- `new`: primeira vez que um valor aparece (por exemplo, o par usuário+IP), com o conjunto de valores já vistos persistido.

**Estudo**

- Tyler Akidau, *Streaming 101* e *Streaming 102* (O'Reilly Radar): tempo do evento × tempo de processamento, watermarks, janelas.
- *Designing Data-Intensive Applications*, capítulo 11, seção de janelas e de raciocínio sobre tempo.
- Blog do Go: *An Introduction to Generics* e *When To Use Generics*.
- *Desktop Notifications Specification* (freedesktop.org): a capacidade `body-markup` e as tags que o servidor interpreta no corpo da notificação.
- Como o gerenciador de usuário do systemd recebe `DBUS_SESSION_BUS_ADDRESS` e `DISPLAY`/`WAYLAND_DISPLAY`.

**Perguntas de design** (ADRs 0008 e 0009)

1. **Tempo não monotônico:** o journal intercala arquivos e o relógio pode voltar (NTP). O que acontece com um evento 10 s "no passado" em relação ao último visto? Tolerância, watermark ou descarte contado?
2. **Threshold:** depois de disparar, a contagem zera? Como funciona o cooldown por chave? Quantos eventos entram na evidência (com teto)?
3. **Correlate:** desenhe a máquina de estados por chave. O que acontece com uma falha depois do sucesso, com sucesso de outro IP, com duas sequências sobrepostas?
4. **Memória limitada (I8):** teto de chaves por regra. Qual política de despejo? **Um atacante pode usar o despejo para fugir:** enche a tabela com IPs falsos para expulsar a chave real. Como você detecta ou mitiga isso? (Agregar por prefixo `/24` ou `/64`? Contar despejos? Alertar sobre pressão de despejo?)
5. **IPv6:** um atacante com um `/64` tem 2^64 endereços. Qual é a chave certa?
6. **Idempotência (I7):** at-least-once significa que eventos voltam depois de um crash. Como derivar um ID determinístico do alerta? Qual a ordem entre gravar no `alertlog` e notificar, e o que acontece se o crash cair entre os dois?
7. **Aquecimento após reinício:** as janelas vivem em memória e somem no crash. Uma força bruta que atravessa o reinício escapa. Opções: persistir as janelas, ou reler `max_window` antes do checkpoint **sem notificar** até alcançá-lo. Qual, e por quê?
8. **`new` e envenenamento:** durante o período de aprendizado, um atacante pode "ensinar" o IP dele como normal. Como limitar isso?
9. **Eventos velhos** (depois de horas desligado): notificar, só registrar ou resumir numa notificação?
10. **Generics:** `Ring[T]` e um mapa com teto justificam um parâmetro de tipo? Mostre a duplicação que eles eliminam; se não houver duplicação, use tipo concreto.
11. **Notificação (I9):** escape de markup no corpo, limite de tamanho, nenhum texto do atacante no título. O que acontece se não houver sessão gráfica?

**Especificação**

- O motor de regras roda inteiro na goroutine do consumer: sem timers, sem locks.
- O relógio de parede (injetado) é usado só para cooldown em relação ao presente e para a idade máxima dos eventos.
- Todo alerta tem: ID determinístico, regra, chave, técnica (vinda dos eventos), evidência com teto.

**Testes**

- Table-driven do motor, com horários controlados: 4 falhas em 2 min não alertam; a 5ª alerta; a 6ª cai no cooldown; a janela desliza; evento fora de ordem.
- Correlação: 3 falhas + 1 sucesso alerta; 3 falhas sem sucesso não; sucesso antes das falhas não; sucesso de outro IP não.
- **Determinismo (I6):** mesma entrada duas vezes, saída idêntica.
- **"Crash em qualquer ponto equivale a nenhum crash":** corte a entrada num ponto aleatório, simule crash, reinício e aquecimento; os alertas finais são iguais aos da execução sem corte. Rode com muitas sementes.
- **Memória (I8):** um milhão de IPs distintos; o heap fica abaixo do teto (medido com `runtime.ReadMemStats` no teste) e os despejos são contados.
- **Evasão por despejo:** força bruta real intercalada com N IPs falsos. A detecção sobrevive? Registre o resultado na ficha, mesmo que seja "não".
- Notificador falso: injeção de `<b>`, `<a href=...>`, `&` sai escapada.
- Ponta a ponta na VM com os scripts do laboratório.

**Quebre de propósito**

- **Low and slow:** uma tentativa a cada 3 min escapa de "5 em 2 min". Documente como ponto cego e o que pegaria.
- **Password spraying:** uma senha contra muitos usuários. Qual chave detecta?
- **Força bruta distribuída:** muitos IPs contra um usuário. Qual chave detecta?
- Mutação: troque o tempo do evento pelo relógio de parede numa regra. O teste de determinismo falha?

**Medição**

- Custo por evento com 10 mil chaves ativas.
- Bytes por chave, medidos (não estimados).
- Latência ponta a ponta do evento no journal até a notificação: p99 abaixo de 2 s.

**Armadilhas**

- Janela que guarda eventos inteiros cresce sem limite; guarde só o necessário para a evidência.
- Sem idade máxima, um reinício depois de horas gera uma rajada de notificações.
- A notificação só aparece se o processo enxergar a sessão gráfica.

**Gate:** demo completa; propriedade de crash passa com muitas sementes; teto de memória respeitado; os quatro cenários de "quebre" documentados nas fichas como pegos ou como pontos cegos; ADRs 0008 e 0009 escritas.

**Autoexame**

- Por que avaliar pelo tempo do evento torna o `replay` igual ao modo ao vivo?
- Explique como um atacante usaria o despejo de chaves para esconder uma força bruta, e o que você fez sobre isso.
- O que acontece com uma força bruta que começa antes de um `kill -9` e termina depois?
- Onde exatamente está a garantia de que uma notificação não se repete?

---

## Fase 6: Operação e v1.0

O logpipe vira serviço de verdade: supervisionado, endurecido, observável, com build verificável e documentação para três públicos (recrutador, dev, operador). **Tamanho: G.**

**Demo (gate da v1.0):** numa VM Ubuntu limpa: baixar o release, verificar checksum e proveniência, `logpipe install`, rodar o ataque do laboratório, receber a notificação, `kill -9`, reiniciar a máquina, nenhum alerta duplicado, `logpipe status` coerente.

**Estudo**

- `man systemd.service`: `Type=notify`, `WatchdogSec`, `Restart`, `StartLimitBurst`.
- `man 3 sd_notify`: o protocolo é um datagrama num socket Unix. Dá para implementar com a biblioteca padrão.
- `man systemd.exec` e `man systemd.resource-control`: sandboxing e limites; quais diretivas funcionam numa unit **de usuário**.
- *XDG Base Directory Specification*.
- Blog do Go: *Perfectly Reproducible, Verified Go Toolchains*; `go version -m`; flags `-trimpath` e `-buildvcs`.
- SLSA (slsa.dev), visão geral dos níveis; *artifact attestations* do GitHub.
- Adam Shostack, *Threat Modeling: Designing for Security* (STRIDE).
- Google SRE Book, capítulo *Service Level Objectives*.

**Perguntas de design** (ADR 0010)

1. **O que é "estar vivo"?** Uma goroutine com ticker mandando `WATCHDOG=1` prova só que o runtime está de pé, não que o pipeline anda. Como provar progresso, se o journal pode ficar em silêncio por horas?
2. **Laço de realimentação:** os logs do próprio logpipe vão para o journal, que o logpipe lê. Como evitar que ele processe (e talvez alerte sobre) os próprios logs?
3. **Hardening:** quais diretivas funcionam numa unit de usuário? Prove com `systemd-analyze --user security`, antes e depois, e documente as que falharam e por quê.
4. **Crash loop:** o que acontece se o logpipe falhar no início toda vez? Como o operador fica sabendo?
5. **Status sem TCP:** `status.json` escrito de forma atômica a cada N s. Como o comando `status` detecta que o arquivo está velho (processo morto)?
6. **Versões de formato:** config, checkpoint, `alertlog`. O que acontece quando a v1.1 muda um deles?
7. **Build reproduzível:** quais flags e variáveis são necessárias para que dois builds em máquinas diferentes gerem o mesmo SHA-256? Como provar isso no CI?
8. **Threat model:** quais ativos (checkpoint, alertlog com usuários e IPs, config), quais fronteiras de confiança, quais atacantes (remoto via SSH, usuário local sem privilégio, root)? O que o logpipe **não** protege?

**Especificação**

- `sdnotify` com a biblioteca padrão: `READY=1`, `WATCHDOG=1`, `STOPPING=1`, `STATUS=...`.
- `install` gera a unit, faz `daemon-reload` e `enable --now`; `uninstall` desfaz tudo e não deixa resto.
- `doctor`: cada problema encontrado vem com o comando que corrige.
- Release: binários amd64 e arm64 com `CGO_ENABLED=0`, checksums, proveniência anexada; o CI compila duas vezes, em ambientes diferentes, e falha se os hashes divergirem.
- Cada mitigação do threat model aponta para o teste que a verifica.

**Testes**

- `sdnotify` contra um socket falso criado em `t.TempDir()`.
- Unit gerada comparada com golden e validada com `systemd-analyze verify`.
- `status` com arquivo velho e arquivo corrompido.
- Integração do serviço na VM, por script. No CI, só o que o runner suporta de verdade; diga na ADR o que ficou de fora.

**Quebre de propósito**

- `kill -STOP` no processo: o watchdog reinicia? Em quanto tempo?
- Estourar o `MemoryMax`: o processo morre, volta e não perde evento (liga com a fase 3)?
- Remover o usuário do grupo `adm`: o `doctor` explica e o serviço falha alto?

**Documentação**

- [ ] README: o problema em 3 linhas, GIF da notificação, instalação, tabela Kind → ATT&CK, links para as ADRs
- [ ] `docs/DETECTIONS.md`: fichas ADS revisadas, com pontos cegos honestos
- [ ] `docs/THREAT_MODEL.md`: STRIDE por componente, com testes ligados às mitigações
- [ ] `docs/RUNBOOK.md`: os 5 incidentes mais prováveis (não notifica; não vê eventos do sistema; crash loop; lacuna detectada; rajada de alertas depois de um tempo desligado), cada um com sintoma, diagnóstico e correção
- [ ] `docs/SLO.md`: latência de alerta p99 < 2 s, zero perda sob `kill -9`, CPU em repouso < 1%, RSS < 30 MB, cada um com como é medido
- [ ] `docs/PERFORMANCE.md` consolidado
- [ ] Todas as ADRs com status final
- [ ] Post técnico sobre uma decisão funda: "checkpoint depois do processamento sem perder nem duplicar", "detecção que um usuário comum não consegue forjar" ou "o mesmo pipeline ao vivo e em replay"

**Gate:** a demo da VM limpa; hashes reproduzíveis no CI; watchdog reinicia em menos de `WatchdogSec` + `RestartSec`; ADR 0010 escrita; **autoexame de todas as fases respondido de novo, sem consultar nada**.

**Autoexame**

- Por que `Type=notify` é melhor que `Type=simple` para este serviço?
- O que o seu build reproduzível prova, e o que ele não prova?
- Cite três coisas que o logpipe não protege, e por quê.

---

## Depois da v1.0

Em ordem de valor:

1. **Leitura de arquivos** (tail com rotação e `.gz`) para `dpkg.log` e `apt/history.log`.
2. **Modo resumo** com relatório diário de segurança, reaproveitando o `replay`.
3. **`auditd` opcional:** `authorized_keys` alterado (T1098.004), unit criada (T1543.002), `/etc/sudoers` alterado.
4. **Sigma-lite:** um subconjunto de regras Sigma traduzido para o motor.
5. **Empacotamento:** `.deb`, assinatura, SBOM.
6. **Métricas Prometheus** pelo textfile collector.
7. **Baseline estatístico** por usuário, horário e IP.
8. **Painel TUI** ao vivo.

---

## Leituras âncora

As que aparecem em mais de uma fase:

- *The Go Memory Model* e *Effective Go*
- Teiva Harsanyi, *100 Go Mistakes and How to Avoid Them*
- Katherine Cox-Buday, *Concurrency in Go*
- Martin Kleppmann, *Designing Data-Intensive Applications* (capítulos 8 e 11)
- Tyler Akidau, *Streaming 101* e *102*
- Man pages do systemd: `systemd.journal-fields`, `journalctl`, `systemd.service`, `systemd.exec`
- MITRE ATT&CK e Palantir ADS Framework

---

## Os três eixos por fase

| Fase | Go | DevOps | SecOps |
|---|---|---|---|
| 0 | tooling, lint, `govulncheck` | CI que pega erro de verdade | — |
| 1 | tipos nomeados, zero values, erros, JSON, UTF-8, fuzz, mutação | — | formato do journal, campos confiáveis |
| 2 | modelo de memória, channels, `context`, `synctest`, sinais, `slog`, pprof | — | sanitização da saída no terminal |
| 3 | subprocessos, `os/exec`, escrita atômica, helper process | journald, permissões, tortura com `kill -9` | lacunas e evasão por rate limit |
| 4 | RE2, `netip`, config estrita, `go:embed`, testes que leem a documentação | — | modelo de confiança, falsificação, ATT&CK, fichas ADS |
| 5 | máquinas de estado, generics justificados, memória medida | — | correlação, evasão por despejo, idempotência, pontos cegos |
| 6 | `sd_notify` com a biblioteca padrão | systemd endurecido, watchdog, build reproduzível, SLO, runbook | threat model |
