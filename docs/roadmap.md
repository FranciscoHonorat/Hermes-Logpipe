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
| Prometheus, Grafana, Loki, OpenTelemetry **na v1.0** | Exportar métricas antes de ter o que medir | Equação de conservação e benchmarks em **toda** fase; a telemetria volta na [fase 7](#fase-7-observabilidade-com-opentelemetry), depois da v1.0, quando já existe o que medir |
| Kinds `usb`, `cron`, `oom`, `disk`, `segfault`, `boot`, `package` | Catálogo largo e raso | 9 Kinds, cada um com ficha de detecção completa (fase 4) |
| `doctor` de postura do host | Outro produto | `doctor` só do próprio logpipe |
| Dependência `golang.org/x/sync` | Usar `errgroup` sem saber o que ele faz | Runner com a biblioteca padrão, depois comparado com o código-fonte do `errgroup` (fase 2) |

Tudo o que saiu e não voltou na fase 7 está em [Depois da v1.1](#depois-da-v11), em ordem de valor.

---

## Como cada fase é construída

Toda fase tem os mesmos blocos, nesta ordem:

1. **Estudo antes do código.** Fontes primárias: spec do Go, man pages, código-fonte, artigos de referência. Blog genérico não conta.
2. **Perguntas de design.** Respondidas **por escrito na ADR da fase, antes de implementar**. Resposta "depende" só vale se disser do quê.
3. **Especificação.** Contratos e invariantes em prosa. O que precisa ser verdade, não como. Quando o comportamento é visível para quem usa (uma detecção, um comando), a especificação também vira **cenário BDD**.
4. **Testes em camadas, escritos com TDD.** Unidade (table-driven), propriedade/invariante, fuzz, `-race`, injeção de falha, **arquitetura**, **contrato**, integração, **BDD** e **e2e**. Ver [Estratégia de testes](#estratégia-de-testes): o que cada camada prova e quando ela entra.
5. **Quebre de propósito.** Exercícios para destruir o próprio código: entrada hostil, falha de infraestrutura e *mutação manual* (você introduz um bug e confere se algum teste pega).
6. **Medição.** Benchmark antes de otimizar; números entram em `docs/PERFORMANCE.md`, que cresce a cada fase.
7. **Armadilhas.**
8. **Gate.** Critério verificável por teste ou demo.
9. **Autoexame.** Perguntas que você responde sem consultar nada, em voz alta ou por escrito (técnica de Feynman). Se travar em alguma, a fase não acabou.

### Rubrica de profundidade

| Nível | Significa | Evidência |
|---|---|---|
| 1. Funciona | O caminho feliz roda | Demo |
| 2. Resiste | Sobrevive a falha e a entrada hostil, e a estrutura não se degrada | Testes de falha, fuzz, `-race`, mutação manual, testes de arquitetura e de contrato verdes |
| 3. Medido | O custo é conhecido | Benchmark com `ns/op`, `allocs/op`, profile quando relevante |
| 4. Defendido | Você sabe por que escolheu e o que perdeu | ADR com alternativas descartadas e autoexame |

**O gate de toda fase exige nível 4 em tudo o que entrou nela.** Nada fica no nível 1 "para depois".

---

## Estratégia de testes

TDD é o **ritmo**; as outras camadas são **tipos de pergunta** que um teste responde. Cada camada pega uma classe de bug que as outras deixam passar. Decisões gerais (ferramentas, build tags, o que roda no CI e o que roda só na VM) ficam na ADR 0003.

### TDD: o ritmo de toda fase

- **Red → green → refactor, um teste por vez.** O teste nasce antes do código e precisa falhar **pelo motivo certo**: leia a mensagem antes de escrever a implementação.
- **De fora para dentro quando há comportamento visível** (cenário BDD ou e2e falhando primeiro, depois os testes de unidade que o fazem passar); **de dentro para fora quando é núcleo puro** (parser, `Priority`, janelas).
- O refactor só acontece com tudo verde. Teste de arquitetura vermelho durante o refactor significa que o desenho mudou: isso vira ADR, não um `//nolint`.
- A **mutação manual** de cada fase é o teste do TDD: se um mutante sobrevive, faltou um ciclo red.

### As camadas

| Camada | Pergunta que responde | Onde mora | Quando roda |
|---|---|---|---|
| Unidade (table-driven, propriedade, fuzz) | Esta função faz o que a tabela diz, para qualquer entrada? | `_test.go` ao lado do código | Sempre (`make test`) |
| **Arquitetura** | O código ainda respeita as regras de dependência e os princípios? | `internal/archtest/` | Sempre; job próprio no CI |
| **Contrato** | Toda implementação de um contrato (e todo falso que o imita) se comporta igual? O formato externo do qual dependo ainda é o mesmo? | Suítes reutilizáveis em `internal/<contrato>test/` | Sempre; contra o sistema real no CI e na VM |
| Integração | Duas partes reais funcionam juntas (binário + sinais, checkpoint + disco)? | `_test.go` com binário compilado no teste | Sempre |
| **BDD** | O comportamento que o usuário e o analista esperam está descrito e verificado em linguagem do domínio? | `features/*.feature` + steps em `internal/bdd/` | Sempre (`make bdd`) |
| **E2E** | O binário instalado, num Linux de verdade, com journald de verdade, faz o que a demo promete? | `e2e/`, com build tag `e2e` | `make e2e` na VM e num job separado do CI |

**Pirâmide:** muitos testes de unidade, poucos e2e. Um bug pego no e2e que não tem teste de unidade correspondente é **dívida**: escreva o teste de baixo antes de corrigir.

### Testes de arquitetura

As [regras de dependência](#regras-de-dependência) e os [princípios](#princípios-de-design) viram testes executáveis, com `go list -deps -json` e `go/parser`/`go/ast` da biblioteca padrão. Exemplos do que verificar (a lista cresce a cada fase):

- Nenhum package de domínio importa `internal/pipeline`; `event` não importa package interno.
- **Princípio 1:** os stages do meio (`journald`, `classify`) não importam `context`, `time` (exceto tipos), `log/slog`, `sync` nem `os`.
- **Princípio 3:** `close(` sobre channel do pipeline só aparece em `internal/pipeline`.
- `fmt.Print*` só no consumer stdout e em `cmd/`.
- Só `cmd/logpipe` importa todos os packages; nada importa `cmd/`.
- **Princípio 9:** o `go.mod` só tem dependências listadas numa allowlist versionada; dependência nova exige atualizar a allowlist **e** a ADR.

Cada regra tem uma mensagem de erro que diz **qual princípio** foi violado e onde está a ADR.

### Testes de contrato

Os [contratos em prosa](#contratos-em-prosa) viram **suítes reutilizáveis**, no estilo de `testing/fstest.TestFS` e `golang.org/x/net/nettest.TestConn`: uma função que recebe uma fábrica e roda a mesma bateria contra qualquer implementação.

- **Internos:** `producertest`, `stagetest`, `consumertest`, `checkpointtest`. Toda implementação real **e todo falso de `testutil/`** passam pela mesma suíte. Um falso que não cumpre o contrato faz os outros testes mentirem.
- **Externos (consumer-driven):** o logpipe depende de formatos que não controla: `journalctl -o json`, as mensagens do sshd/sudo/shadow-utils, o protocolo `sd_notify`, a spec de notificações. Cada dependência externa tem um teste que roda contra o **sistema real** (CI e VM) e falha quando o formato muda, antes que a detecção quebre em silêncio.
- **Publicados:** o que outros programas consomem do logpipe é contrato **dele**: JSON Lines do `replay`, `alertlog`, `status.json`, checkpoint, config e, na fase 7, nomes e labels das métricas. Cada um tem versão de schema, golden e teste de compatibilidade (a versão N lê o que a N-1 escreveu).

### BDD

Cenários **Dado / Quando / Então** escritos **antes** do código, na linguagem de quem opera o detector. É onde as fichas ADS de `DETECTIONS.md` deixam de ser texto e passam a ser verificadas.

- Um arquivo `.feature` por Kind e por regra. O campo *validação* da ficha aponta para o cenário.
- Cenários usam o `replay` como motor: entrada controlada, horário do evento controlado, saída determinística (I6).
- Ferramenta: `godog` (dependência só de teste, exige ADR pelo princípio 9) ou um mini-runner de Given/When/Then escrito com a biblioteca padrão. Decida na ADR 0003.
- **Pontos cegos também viram cenário**, marcados com `@ponto-cego`: o teste prova que o ponto cego existe. Se um dia ele parar de existir, o cenário falha e a ficha precisa ser atualizada.

### E2E

O binário real, compilado com as mesmas flags do release, num Ubuntu real (VM do laboratório ou runner do CI), com journald, systemd de usuário e `logger` de verdade.

- O notificador real é trocado por um `notify-send` falso no `PATH` que grava o que recebeu: é a única substituição permitida, e ela também passa pela suíte de contrato do notificador.
- Cada demo de fase vira um teste e2e. **A demo não é feita à mão duas vezes.**
- E2E instável é bug: sem `sleep` fixo; espere por condição (linha no `alertlog`, `READY=1`) com prazo.

### Camadas por fase

| Fase | TDD (alvo principal) | Arquitetura | Contrato | BDD | E2E |
|---|---|---|---|---|---|
| 0 | Teste trivial red → green no CI | Esqueleto do `archtest` + allowlist do `go.mod` | — | Decidir ferramenta (ADR 0003) | Decidir onde roda (ADR 0003) |
| 1 | `Priority`, parser | `event` sem imports internos | `journalctl -o json` real × parser | — | `replay --sequencial` no binário |
| 2 | Runner, shutdown | Princípios 1 e 3 | `producertest`, `stagetest`, `consumertest` | — | Ctrl+C e `\| head -1` no binário |
| 3 | Checkpoint, backoff | Só `journal` executa subprocesso | journalctl falso × real; `checkpointtest`; formato do checkpoint | — | Tortura com `kill -9` |
| 4 | Regras de classificação | `classify` não conhece `rules` | Mensagens reais do sshd/sudo/shadow-utils; schema da config | Um `.feature` por Kind | Laboratório: falsificações não viram Kind |
| 5 | Motor de regras | Motor sem `time.Now` nem locks | Notificador; `alertlog`; JSONL do `replay` | Um `.feature` por regra, pontos cegos com `@ponto-cego` | Ataque → uma notificação, sem repetir após `kill -9` |
| 6 | `sdnotify`, `status`, `install` | `cmd/` como único ponto de montagem | `sd_notify`; `status.json`; compatibilidade N-1 | Cenários do `doctor` | Demo da v1.0 em VM limpa |
| 7 | Instrumentação | Só `telemetry` e `pipeline` importam OpenTelemetry | Nomes, labels e unidades das métricas | Cenários de "o operador vê no Grafana" | Stack local: ataque → série no Prometheus, log no Loki, painel no Grafana |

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

**Fora da v1.0:** root, portas TCP, rede, qualquer fonte que não seja o journal, exportação de telemetria (fica para a fase 7, como v1.1).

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
9. **Leve e sem root.** Usuário do grupo `adm`, sem portas TCP. Dependências: biblioteca padrão e uma biblioteca YAML. Qualquer outra exige ADR e entra na allowlist verificada pelo teste de arquitetura. A fase 7 abre a única exceção prevista (OpenTelemetry, telemetria desligada por padrão), defendida na ADR 0012.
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
| I11 | **Arquitetura:** nenhuma regra de dependência ou princípio verificável é violado | 0 em diante |
| I12 | **Contrato:** toda implementação e todo falso de um contrato passam pela mesma suíte | 2 em diante |
| I13 | **Telemetria inofensiva:** com o coletor fora do ar, lento ou hostil, o pipeline não bloqueia, a memória fica limitada e I1 continua valendo | 7 |
| I14 | **Cardinalidade limitada:** nenhum valor escolhido pelo atacante (IP, usuário, mensagem) vira label de métrica ou de log | 7 |

---

## Arquitetura

O pipeline tem forma fixa. Só mudam as pontas entre os modos.

```text
vigiar:  journalctl -f ─► producer ─► parse ─► filtro ─► classify ─► consumer detect ─► notificação + alertlog
                             ▲                                            │
                             └────────── checkpoint ◄──── ack ────────────┘

replay:  journalctl --since/--until | arquivo | stdin ─► (mesmo miolo) ─► consumer detect ─► alertas em JSONL

fase 7 (opcional, desligado por padrão):
         runner (contadores, spans) ─► telemetry ─OTLP─► OTel Collector ─┬─► Prometheus ─┐
         slog do logpipe ─────────────────────────────────────────────────┴─► Loki ───────┴─► Grafana
```

### Contratos (em prosa)

Os nomes e as assinaturas exatas são decisão sua na ADR 0005. O que precisa valer:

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
│   ├── telemetry/        fase 7: OpenTelemetry, métricas, traces, ponte do slog
│   ├── testutil/         fakes de producer, consumer, notificador; helper de journalctl falso
│   ├── archtest/         testes de arquitetura: dependências, princípios, allowlist do go.mod
│   ├── *test/            suítes de contrato: producertest, stagetest, consumertest, checkpointtest
│   └── bdd/              steps dos cenários BDD
├── features/             cenários BDD (.feature), um por Kind e por regra
├── e2e/                  testes ponta a ponta com build tag `e2e`
├── deploy/observability/ fase 7: compose com Collector, Prometheus, Loki, Grafana; dashboards e alertas como código
├── testdata/             amostras anonimizadas, laboratório, golden files, corpus de fuzz
├── scripts/              anonymize.sh, lab/, torture.sh
└── docs/
    ├── roadmap.md
    ├── adr/
    ├── PERFORMANCE.md    cresce desde a fase 1
    ├── DETECTIONS.md     fichas de detecção, desde a fase 4
    ├── THREAT_MODEL.md   fase 6
    ├── RUNBOOK.md        fase 6, ganha painéis e queries na fase 7
    ├── SLO.md            fase 6, medido por Prometheus na fase 7
    └── OBSERVABILITY.md  fase 7: sinais, nomes, cardinalidade, custo
```

### Regras de dependência

1. **Base:** `event`, `config`, `sdnotify`. Não importam package interno, exceto `event`.
2. **Domínio:** `journald`, `journal`, `checkpoint`, `classify`, `rules`, `notify`, `alertlog`, `install`. Importam a base; nenhum importa `pipeline`.
3. **Orquestração:** `pipeline` conhece só `event` e os próprios contratos. Na fase 7, recebe a telemetria por uma interface pequena; quem importa o SDK do OpenTelemetry é só `telemetry`.
4. **Entrada:** `cmd/logpipe` monta tudo à mão. Sem registry: a forma do pipeline é fixa.

Essas regras são verificadas por `internal/archtest` (ver [Testes de arquitetura](#testes-de-arquitetura)), não por revisão.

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
| 7 | Observabilidade com OpenTelemetry (v1.1) | ●● | ●●●● | ●● | G |

### ADRs

Todas em `docs/adr/`, em português, com **Contexto**, **Alternativas consideradas**, **Decisão** e **Consequências** (inclusive as ruins).

| ADR | Assunto | Fase |
|---|---|---|
| 0001 | Estilo pipeline, filtros puros, estado nas pontas | 0 |
| 0002 | Módulo único, `internal/` e política de versão do Go | 0 |
| 0003 | Estratégia de testes: TDD, arquitetura, contrato, BDD, e2e; o que roda onde | 0 |
| 0004 | Modelo do evento: tipos, ausência, prioridade, campos | 1 |
| 0005 | Runtime: posse, buffers, shutdown em dois contextos, erros, por que não `errgroup` | 2 |
| 0006 | Fonte journal, checkpoint e semântica de entrega | 3 |
| 0007 | Modelo de confiança dos campos do journal | 4 |
| 0008 | Classificação, catálogo e mapeamento ATT&CK | 4 |
| 0009 | Regras, tempo do evento, memória limitada | 5 |
| 0010 | Idempotência de alertas e aquecimento após reinício | 5 |
| 0011 | Operação: systemd, watchdog, build reproduzível | 6 |
| 0012 | Observabilidade: OpenTelemetry, sinais exportados, cardinalidade, privacidade, custo | 7 |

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
- [x] Política de versão: `go 1.27` no `go.mod` (piso obrigatório) e CI só com `stable`. Quando o Go 1.28 sair, o 1.27 vira `oldstable` e a matriz `oldstable` + `stable` passa a fazer sentido. Justificativa na ADR 0002
- [x] `Makefile` com o `PKG` corrigido
- [ ] `.golangci.yml` enxuto: `govet`, `staticcheck`, `errcheck`, `errorlint`, `gosec`, `revive`
- [ ] CI com jobs separados de teste (`-race`), lint e `govulncheck ./...`
- [ ] ADR 0001: mover `docs/0001-pipeline-style.md` para `docs/adr/`, corrigir a data (está 2024), escrever em português, com Alternativas, Decisão e Consequências
- [ ] ADR 0002
- [ ] ADR 0003: estratégia de testes (camadas, ferramenta de BDD, build tag do e2e, o que roda no CI e o que roda só na VM)
- [ ] Primeiro ciclo de TDD registrado no histórico do git: um commit com o teste vermelho, outro com o verde
- [ ] `internal/archtest` com a primeira regra (nenhum package de domínio importa `internal/pipeline`) e a allowlist do `go.mod`
- [ ] Alvos novos no `Makefile`: `test-arch`, `test-contract`, `bdd`, `e2e`
- [ ] CI: job de arquitetura junto do lint; job de e2e separado (pode começar vazio, mas existe)
- [ ] Conferir o ambiente: journal persistente (`/var/log/journal` existe) e usuário no grupo `adm`

**Estudo**

- *How to Write Go Code* (go.dev/doc/code) e a referência do `go.mod` (go.dev/ref/mod): diretivas `go` e `toolchain`.
- Documentação do `golangci-lint`: o que cada linter escolhido detecta. Saiba dar um exemplo de bug para cada um.
- Documentação do `govulncheck`: por que ele analisa *símbolos alcançáveis*, e não só versões no `go.mod`.
- Kent Beck, *Test-Driven Development: By Example*, parte I (o ciclo e os passos pequenos).
- Martin Fowler, *The Practical Test Pyramid*; *Contract Test* e *Consumer-Driven Contracts* (martinfowler.com).
- Neal Ford, Rebecca Parsons e Patrick Kua, *Building Evolutionary Architectures*, capítulo sobre *fitness functions*: é isso que o teste de arquitetura é.
- Dan North, *Introducing BDD*; documentação do Gherkin (cucumber.io/docs/gherkin).
- `go help buildconstraint` e `go help list` (campos do `-json`).

**Perguntas de design** (ADRs 0002 e 0003)

1. Qual a diferença entre a diretiva `go` e a `toolchain`? O que acontece quando alguém com Go 1.25 clona o repositório?
2. Por que o detector de corrida (`-race`) não encontra corridas que não acontecem durante a execução do teste? O que isso implica sobre testes concorrentes?
3. Por que separar lint e teste em jobs diferentes?
4. **Teste de arquitetura × linter:** o `depguard` do golangci-lint faz parte do trabalho. O que um teste em Go escrito por você consegue verificar que um linter configurado não consegue? E o contrário?
5. **BDD:** `godog` (dependência de teste, mais uma linguagem, o Gherkin) ou Given/When/Then em Go puro? Quem lê os cenários além de você? Se ninguém, o Gherkin se paga?
6. **E2E no CI:** o runner do GitHub tem journald, mas não tem sessão gráfica nem systemd de usuário completo. O que roda lá, o que roda só na VM, e como você garante que o que roda só na VM não apodrece?
7. **TDD e concorrência:** como escrever primeiro um teste que falha para um bug que só aparece sob `-race`?

**Quebre de propósito**

- Abra um PR de teste com uma data race num teste e confirme que o CI falha.
- Ignore um `err` de propósito e confirme que o `errcheck` reclama.
- Faça um package de domínio importar `internal/pipeline` e confirme que o teste de arquitetura falha **com a mensagem citando o princípio**.
- Adicione uma dependência qualquer ao `go.mod` e confirme que a allowlist reclama.

**Gate:** CI verde com um teste trivial, `make lint` e `make test-arch` sem aviso, os quatro PRs de "quebre" falharam no CI pelo motivo certo, ADRs 0001, 0002 e 0003 escritas.

**Autoexame**

- O que o `govulncheck` faz que o Dependabot não faz?
- Por que um teste concorrente que passa uma vez sob `-race` não prova nada? O que `-count=100` muda?
- Qual bug um teste de contrato pega que um teste de unidade com falso não pega?
- Por que a pirâmide tem poucos e2e, e o que acontece com um projeto que a inverte?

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

**Perguntas de design** (ADR 0004)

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

- **TDD:** a tabela da especificação entra uma linha por vez. Cada linha nova começa vermelha.
- Table-driven para `Priority`, com a tabela da especificação.
- Ida e volta: para toda prioridade válida, `ParsePriority(p.String()) == p`.
- **Oráculo externo:** conte as prioridades de `testdata/journald.jsonl` com uma ferramenta independente (`jq`) e confira que o seu parser chega aos mesmos números. Se os dois discordarem, um dos dois está errado: descubra qual.
- Casos construídos à mão: `MESSAGE` binário, UTF-8 inválido, campo `null`, campo repetido, sem `PRIORITY`, sem horário, horário não numérico, objeto vazio, JSON que não é objeto, lixo depois do objeto, linha de 1 MB.
- Fuzz do parser, com o corpus inicial vindo de `testdata/`. Propriedade: sem pânico, e se não houve erro, o evento é coerente (horário presente ou tag de falha).
- Fuzz do `ParsePriority`. Propriedade: sem erro implica valor entre 0 e 7.
- Golden file: as 500 linhas de `testdata/journald.jsonl` geram a saída esperada; flag `-update` para regenerar.
- **Arquitetura:** `event` não importa nenhum package interno; `journald` importa só `event`.
- **Contrato externo:** um teste roda `journalctl -o json -n 200` no sistema real (CI e VM), passa cada linha pelo parser e falha se aparecer campo de endereço, tipo de valor ou forma (binário, repetido, `null`) que a especificação não prevê. É o alarme de que o formato do journal mudou.
- **E2E:** compilar o binário e rodar a demo (`replay --sequencial`) contra `testdata/`, comparando com golden.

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

**Gate:** as 500 linhas parseiam e batem com o oráculo; fuzz por 5 min sem falha, com o corpus versionado em `testdata/fuzz/`; os 5 mutantes foram mortos; contrato com o `journalctl` real verde no CI; e2e da demo verde; benchmark registrado; ADR 0004 escrita.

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

**Perguntas de design** (ADR 0005)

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
- **TDD do shutdown:** cada passo da sequência de shutdown gracioso entra como um teste vermelho antes do código que o implementa.
- **Contrato (I12):** `producertest`, `stagetest` e `consumertest` codificam o que a seção [Contratos](#contratos-em-prosa) diz em prosa (o producer não fecha o channel; retorna no cancelamento; o stage é puro e determinístico; o consumer só retorna depois de drenar). Os falsos de `testutil/` e o producer de stdin passam por elas.
- **Arquitetura:** princípio 1 (stages sem `context`, `slog`, `sync`, `os`), princípio 3 (`close` de channel só em `pipeline`), `fmt.Print*` só no consumer stdout.
- **E2E:** a demo inteira com o binário: Ctrl+C único, duplo Ctrl+C, `| head -1`, código de saída de cada caso.

**Quebre de propósito**

- Mutações: esquecer de fechar um channel; fechar duas vezes; fazer um stage do meio escutar `ctx.Done()`. Qual teste pegou cada um, e com qual mensagem? (O terceiro deveria ser pego **duas vezes**: pelo teste de arquitetura e pelo de cancelamento.)
- Faça um falso de `testutil/` fechar o channel de saída. A suíte de contrato pega? Quantos outros testes passavam por causa desse falso errado?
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

**Gate:** teste diferencial passa; cancelamento exaustivo passa com `-race -count=20`; os três mutantes foram mortos; suítes de contrato passam para toda implementação e todo falso; regras de arquitetura dos princípios 1 e 3 verdes; demo com Ctrl+C automatizada como e2e; tabela de buffer em `PERFORMANCE.md`; ADR 0005 escrita.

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

**Perguntas de design** (ADR 0006)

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
- **Tortura** (`scripts/torture.sh`, em VM e no CI): o cenário da demo, com relatório de perdas (precisa ser 0) e duplicatas. É o **e2e** da fase, chamado por `make e2e`.
- **Contrato do journalctl:** a mesma suíte roda contra o journalctl **falso** e o **real** (`--after-cursor`, `--cursor` inclusivo, saída com erro de permissão, comportamento sem o grupo `adm`). Se o falso passa e o real não, o falso mente: corrija o falso antes de qualquer outra coisa.
- **`checkpointtest`:** suíte de contrato para qualquer implementação do armazenamento de checkpoint (disco real, disco com falha injetada, memória). O formato do arquivo tem versão e golden.
- **Arquitetura:** só `journal` importa `os/exec`; `checkpoint` não conhece `journal`.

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

**Gate:** tortura com 20 `kill -9` e zero perdas; duplicatas dentro do limite calculado; todos os cenários do journalctl falso passam, e a suíte de contrato passa contra o falso **e** contra o real; lacuna avisada no teste de vacuum; latência e repouso medidos; ADR 0006 escrita.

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

A seção **validação** da ficha aponta para `features/<kind>.feature`. O cenário BDD é escrito **antes** da regra (fora para dentro): ele fica vermelho, a regra de classificação nasce em ciclos de TDD até ele ficar verde. Exemplo de forma, não de conteúdo:

```gherkin
# language: pt
Funcionalidade: ssh_auth_failed
  Cenário: falsificação com logger não vira Kind de segurança
    Dado uma linha do journal com SYSLOG_IDENTIFIER "sshd" e _SYSTEMD_UNIT "user@1000.service"
    Quando o logpipe classifica a linha
    Então o evento não tem Kind de segurança
```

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

**Perguntas de design** (ADRs 0007 e 0008)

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
- **BDD:** um `.feature` por Kind, com positivo, falsificação e quase-acerto. Um teste falha se existir Kind sem `.feature` ou ficha cuja *validação* aponte para cenário inexistente.
- **Contrato externo:** as mensagens reais do sshd, sudo e shadow-utils geradas na VM ficam versionadas por versão do Ubuntu; um teste no CI gera as mesmas mensagens no runner e confere que ainda casam. Quando o upstream mudar o formato, este é o teste que avisa.
- **Contrato publicado:** schema da config com versão; a config de exemplo da versão anterior continua válida ou falha com mensagem de migração.
- **Arquitetura:** `classify` não importa `rules`; nenhuma regra de segurança referencia `_COMM` ou `SYSLOG_IDENTIFIER` como campo de confiança alta (I10 verificado também estaticamente).
- **E2E:** os scripts do laboratório rodam na VM contra o binário real; o JSONL do `replay` é comparado com o golden.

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

**Gate:** todos os positivos classificados; todas as falsificações rejeitadas; injeção no nome de usuário não altera o IP; exclusividade; uma ficha ADS **e um `.feature` verde** por Kind; contrato das mensagens reais verde no CI; ADRs 0007 e 0008 escritas.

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

**Perguntas de design** (ADRs 0009 e 0010)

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
- **BDD:** um `.feature` por regra, escrito antes do motor. Os cenários de "Quebre de propósito" (low and slow, spraying, distribuída, evasão por despejo) entram como cenários; os que não são pegos levam a tag `@ponto-cego` e provam que o ponto cego existe.
- **Contrato do notificador:** o falso e o `notify-send` real (na VM) passam pela mesma suíte: escape de markup, limite de tamanho, comportamento sem sessão gráfica.
- **Contrato publicado:** JSON Lines do `replay` e formato do `alertlog` com versão de schema e golden; ID do alerta estável entre versões (mudar a derivação do ID quebra a idempotência de quem atualiza).
- **Arquitetura:** o motor de regras não chama `time.Now` nem importa `sync` (relógio injetado, princípio 2).
- **E2E** na VM com os scripts do laboratório: ataque → exatamente uma notificação no `notify-send` falso do `PATH`; `kill -9`; reinício; nenhuma notificação nova; `replay` do período igual byte a byte.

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

**Gate:** demo completa e automatizada como e2e; propriedade de crash passa com muitas sementes; teto de memória respeitado; os quatro cenários de "quebre" escritos como `.feature` e documentados nas fichas como pegos ou como pontos cegos; contratos do `alertlog` e do JSONL versionados; ADRs 0009 e 0010 escritas.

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

**Perguntas de design** (ADR 0011)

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
- **Contrato:** `sdnotify` contra o protocolo real (`systemd-notify --ready` como oráculo, num socket de teste); `status.json` com versão de schema; **compatibilidade N-1**: checkpoint, `alertlog` e config escritos pela versão anterior (golden guardado em `testdata/compat/`) são lidos pela atual.
- **BDD:** cenários do `doctor` ("Dado um usuário fora do grupo `adm`, Quando rodo `logpipe doctor`, Então vejo o comando que corrige").
- **Arquitetura:** `cmd/logpipe` é o único que importa todos os packages; nenhum package importa `cmd/`; allowlist do `go.mod` revisada para a v1.0.
- **E2E:** a demo da v1.0 inteira como script idempotente numa VM criada do zero a cada execução (cloud-init ou multipass), rodando antes de cada tag de release.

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

**Gate:** a demo da VM limpa, automatizada como e2e; contratos N-1 verdes; hashes reproduzíveis no CI; watchdog reinicia em menos de `WatchdogSec` + `RestartSec`; ADR 0011 escrita; **autoexame de todas as fases respondido de novo, sem consultar nada**.

**Autoexame**

- Por que `Type=notify` é melhor que `Type=simple` para este serviço?
- O que o seu build reproduzível prova, e o que ele não prova?
- Cite três coisas que o logpipe não protege, e por quê.

---

## Fase 7: Observabilidade com OpenTelemetry

Depois da v1.0 (vira a v1.1). O logpipe já tem contadores (fase 2), latências medidas (fases 3 e 5), SLOs escritos (fase 6) e logs estruturados com `slog`. Agora existe o que medir: esta fase exporta isso com **OpenTelemetry**, coleta com o **OTel Collector**, guarda métricas no **Prometheus** e logs no **Loki**, e mostra tudo no **Grafana**. Tudo opcional, desligado por padrão, e sem violar nenhum invariante da v1.0. **Tamanho: G.**

**Demo:** `make observability-up` sobe a stack local (`deploy/observability/`: Collector, Prometheus, Loki e Grafana). Com a telemetria ligada na config, o ataque do laboratório aparece no Grafana: o painel de conservação (I1) fecha a conta, a latência p99 do alerta aparece contra o SLO, e um clique leva do pico de `ssh_auth_failed` para os logs do logpipe no Loki naquele intervalo. Depois, `docker compose stop otel-collector`: o logpipe continua notificando, sem crescer memória, e conta o que deixou de exportar.

**Estudo**

- Especificação do OpenTelemetry (opentelemetry.io/docs/specs): sinais (traces, metrics, logs), *Resource*, *Instrumentation Scope*, *Semantic Conventions*.
- OpenTelemetry Go: SDK de métricas (instrumentos síncronos e assíncronos, *views*, *temporality*), SDK de traces (*sampler*, *batch span processor*), ponte `otelslog` para o `slog`.
- OTel Collector: *receivers*, *processors* (`batch`, `memory_limiter`, `attributes`/`redaction`), *exporters*; o receiver `journald` do collector-contrib.
- Prometheus: modelo de dados, tipos de métrica, *naming best practices*, a seção sobre **cardinalidade**; recebimento via OTLP; PromQL (`rate`, `histogram_quantile`); *recording rules* e *alerting rules*.
- Loki: labels × conteúdo da linha, *best practices* de labels, LogQL.
- Grafana: provisionamento de datasources e dashboards como código; correlação métrica → log.
- Google SRE Workbook, capítulo *Alerting on SLOs* (burn rate, múltiplas janelas).
- Cindy Sridharan, *Distributed Systems Observability*; Charity Majors et al., *Observability Engineering*, capítulos sobre eventos estruturados e cardinalidade.

**Perguntas de design** (ADR 0012)

1. **Por que agora e não na v1.0?** Escreva o argumento. O que a fase 2 (contadores internos) e a fase 6 (SLO) precisavam existir antes?
2. **Dependência:** o SDK do OpenTelemetry traz muitas dependências transitivas. Compare: (a) SDK do OTel com OTLP, (b) `prometheus/client_golang` com endpoint `/metrics`, (c) formato de exposição do Prometheus escrito à mão com a biblioteca padrão (como o `sdnotify` da fase 6), (d) textfile collector do node_exporter. Meça o tamanho do binário e o `govulncheck` de cada uma. Qual troca vale para um detector de segurança?
3. **Portas TCP (princípio 9):** OTLP para o Collector em `localhost`, socket Unix, ou endpoint `/metrics` que o Prometheus raspa? Quem pode se conectar em cada opção, e o que ele vê?
4. **Quais métricas?** Parta da equação de conservação e dos SLOs, não do que o SDK oferece. Para cada métrica: nome, tipo (counter, gauge, histogram), unidade, labels permitidos e a pergunta operacional que ela responde. Métrica sem pergunta não entra.
5. **Cardinalidade (I14):** IP, usuário e mensagem são escolhidos pelo atacante. Um label com IP é o mesmo ataque de despejo da fase 5, agora contra o Prometheus. Quais labels são seguros (Kind, regra, stage, motivo do descarte) e como o teste garante que só eles existem?
6. **Privacidade:** o `alertlog` tem usuários e IPs. O que pode sair do processo para a telemetria? Onde fica a redação: no logpipe ou no processor do Collector? Por que confiar só no Collector é frágil?
7. **Logs para o Loki:** ponte `otelslog` → OTLP → Collector → Loki, ou deixar o `slog` no journal e o Collector ler com o receiver `journald`? Como isso conversa com o laço de realimentação da fase 6 (o logpipe lê os próprios logs)?
8. **Traces:** um span por evento custa caro e ensina pouco. Faz sentido um trace por **alerta**, com links para os eventos de evidência? Qual sampler? Sem um backend de traces (Tempo, Jaeger), o que você ganha? Decida se traces entram nesta fase ou ficam registrados como "fora".
9. **Contexto e princípio 1:** os filtros não conhecem métricas nem contexto. Onde nasce cada span e cada medição sem que `journald` e `classify` importem o OpenTelemetry?
10. **Coletor fora do ar (I13):** exportador com fila limitada, descarte contado, `Shutdown` com prazo. O que acontece no `kill -9` com o que estava na fila? A telemetria pode atrasar o shutdown da fase 2?
11. **Exemplars e correlação:** como ir do histograma de latência para o log do evento lento sem colocar o cursor do journal como label?
12. **SLO e alertas:** traduza o `SLO.md` em *recording rules* e alertas de *burn rate*. Quem recebe o alerta de que o detector de alertas está quebrado?
13. **`replay` emite telemetria?** Se sim, como evitar que um `replay` de um mês polua os gráficos do modo ao vivo?

**Especificação**

- Telemetria **desligada por padrão**; ligada só pela config, validada pelo `validate` como qualquer outra chave.
- Com a telemetria desligada, o binário não abre socket nem goroutine de exportação. O teste de arquitetura e um teste de integração provam isso.
- **I1 como métrica:** `lidos`, `entregues`, `descartados` e `com_erro` exportados de forma que uma regra do Prometheus verifique a equação e alerte quando ela não fechar.
- **I13:** coletor ausente, lento ou respondendo lixo não bloqueia o pipeline; a fila de exportação tem teto; o que foi descartado é contado e aparece no `status` e no `doctor`.
- **I14:** a lista de labels permitidos é fechada, versionada e verificada por teste.
- Métricas mínimas: eventos por stage e destino; latência journal → alerta (histograma); idade do checkpoint; lag em relação ao fim do journal; despejos de chave por regra (pressão de evasão da fase 5); reinícios do journalctl; lacunas detectadas; notificações enviadas e falhas; telemetria descartada.
- Grafana provisionado por arquivo: datasources, um dashboard de **saúde do pipeline** (conservação, latência, lag, despejo) e um de **segurança** (alertas por Kind e técnica ATT&CK, sem dados pessoais). Dashboards e regras de alerta versionados em `deploy/observability/`.
- `docs/OBSERVABILITY.md`: tabela de cada sinal com nome, tipo, unidade, labels, pergunta que responde e painel onde aparece.

**Testes**

- **TDD** da instrumentação com o *ManualReader* do SDK de métricas e o *in-memory exporter* de spans: o teste lê as medições sem rede.
- **Contrato publicado:** golden dos nomes, tipos, unidades e labels de todas as métricas. Renomear uma métrica quebra dashboards e alertas de quem usa; o teste falha e obriga a decisão a ser explícita.
- **Contrato externo:** as queries PromQL e LogQL dos dashboards e dos alertas são validadas contra Prometheus e Loki reais (`promtool check rules`, `promtool test rules` com séries sintéticas).
- **Arquitetura:** só `telemetry` importa `go.opentelemetry.io/...`; `pipeline` usa uma interface própria; `journald`, `classify` e `rules` não sabem que a telemetria existe.
- **Propriedade I14:** alimente o pipeline com um milhão de IPs e usuários distintos; o número de séries exportadas continua igual.
- **I13 com coletor falso:** coletor que recusa, que demora 30 s, que responde lixo, que fecha a conexão no meio. Em todos: conservação (I1), memória limitada, shutdown dentro do prazo.
- **BDD:** cenários do ponto de vista do operador ("Dado o logpipe rodando com telemetria, Quando o journalctl morre três vezes, Então o painel mostra três reinícios e o alerta de burn rate não dispara").
- **E2E:** `make observability-up`, roda o ataque do laboratório, consulta as APIs HTTP do Prometheus e do Loki e confere as séries e as linhas esperadas; depois derruba o Collector e confere I13.

**Quebre de propósito**

- Coloque o IP como label numa métrica. Qual teste pega? Rode o teste de propriedade sem esse teste e veja o número de séries no Prometheus.
- Mande um usuário com nome `"} 1\nfake_metric{a="` e um nome com sequência ANSI: chega intacto em algum lugar da stack?
- Derrube o Collector por 10 min com o ataque rodando. Algum alerta deixou de ser notificado? Quanta telemetria foi perdida, e isso está contado?
- Mutação: troque um counter por gauge na métrica de eventos lidos. O golden pega? O painel ainda faz sentido?
- Faça a regra de conservação do Prometheus disparar de propósito (pule a contagem de um descarte). O alerta chega?

**Medição**

- Custo por evento com telemetria desligada × ligada (`benchstat`). Meta: definida por você **antes** de medir, registrada na ADR.
- Tamanho do binário e número de dependências antes e depois.
- CPU e RSS em repouso com a telemetria ligada: o SLO de repouso da fase 6 ainda vale?
- Número de séries ativas no Prometheus depois do ataque do laboratório.

**Armadilhas**

- Label de alta cardinalidade derruba o Prometheus e o Loki, e o atacante controla a cardinalidade.
- Histograma com buckets errados esconde o p99. Escolha os buckets a partir das medições das fases 3 e 5.
- `rate` sobre counter que reinicia com o processo: entenda como o Prometheus trata resets.
- Exportador sem `Shutdown` perde o último lote; `Shutdown` sem prazo trava o encerramento.
- Telemetria que loga o próprio erro no journal realimenta o laço da fase 6.
- O Loki não é um banco de busca de texto: label demais é pior que label de menos.

**Gate:** a demo; I13 e I14 provados por teste; golden das métricas versionado; regras do Prometheus passando no `promtool test rules`; dashboards e alertas provisionados como código; e2e da stack verde; custo medido e dentro da meta; `OBSERVABILITY.md` e ADR 0012 escritos; `RUNBOOK.md` atualizado com o painel e a query de cada incidente.

**Autoexame**

- Por que um label com o IP do atacante é uma vulnerabilidade, e não só um problema de custo?
- Qual a diferença entre o que o OpenTelemetry padroniza e o que o Prometheus e o Loki armazenam?
- Como você provaria que a telemetria nunca derruba a detecção?
- Por que o detector precisa de um alerta sobre ele mesmo, e quem recebe esse alerta?
- O que você perdeu ao adicionar o SDK do OpenTelemetry, e por que valeu (ou não valeu)?

---

## Depois da v1.1

Em ordem de valor:

1. **Leitura de arquivos** (tail com rotação e `.gz`) para `dpkg.log` e `apt/history.log`.
2. **Modo resumo** com relatório diário de segurança, reaproveitando o `replay`.
3. **`auditd` opcional:** `authorized_keys` alterado (T1098.004), unit criada (T1543.002), `/etc/sudoers` alterado.
4. **Sigma-lite:** um subconjunto de regras Sigma traduzido para o motor.
5. **Empacotamento:** `.deb`, assinatura, SBOM.
6. **Traces com Tempo**, se a fase 7 os deixou de fora.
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
- Kent Beck, *Test-Driven Development: By Example*; Martin Fowler, *The Practical Test Pyramid*
- Neal Ford et al., *Building Evolutionary Architectures* (fitness functions)
- Especificação do OpenTelemetry e Google SRE Workbook (*Alerting on SLOs*)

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
| 7 | SDK do OpenTelemetry, instrumentação sem vazar para o domínio | OTel Collector, Prometheus, Loki, Grafana como código, alertas de burn rate | cardinalidade controlada pelo atacante, privacidade na telemetria |

As camadas de teste (TDD, arquitetura, contrato, BDD, e2e) atravessam todas as fases; ver [Camadas por fase](#camadas-por-fase).
