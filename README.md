# logpipe

Processador de logs local para Linux, escrito em Go no estilo pipeline: lê os logs do próprio computador, entende o que aconteceu e avisa.

> Em desenvolvimento. O roadmap completo, as fases e as decisões de design estão em [`docs/roadmap.md`](docs/roadmap.md).

## Ideia principal

O Ubuntu registra tudo que importa (logins, sudo, serviços que caem, falta de memória, erros de disco, pacotes instalados), mas ninguém lê o `journalctl` no dia a dia. Os sinais existem e passam despercebidos.

O logpipe é um binário único, rodando como serviço do usuário, que monta dois pipelines a partir da mesma configuração. O miolo (parse, `drop_if`, classify) é igual nos dois; só mudam as pontas:

- **Vigiar:** acompanha o journal em tempo real e dispara uma notificação no desktop quando algo importante acontece.
- **Resumo:** uma vez por dia, processa o journal do dia anterior e gera um relatório em HTML e Markdown.

Tudo fica na máquina: sem root, sem portas abertas, sem enviar logs para fora.

## Modo vigiar

O producer segue o journal sem parar. O cursor só vira checkpoint depois que o consumer de alertas confirma o evento (ack), então nada se perde num restart.

```mermaid
flowchart LR
    J[("journald<br/>journalctl -f")] --> P["Producer<br/>journald contínuo"]

    subgraph M["miolo (definido no YAML)"]
        direction LR
        T1["parse"] --> T2["drop_if"] --> T3["classify"]
    end

    P --> T1
    T3 --> C["Consumer alert<br/>janelas · limiares · cooldown"]
    C --> N["notificação<br/>no desktop"]

    C -. ack .-> K[("checkpoint<br/>cursor do journal")]
    K -. retoma daqui .-> P
```

## Modo resumo

O producer lê um período fechado e termina sozinho. Quando o channel fecha, o consumer agrega o dia e escreve o relatório. Não há checkpoint: o período define o que ler.

```mermaid
flowchart LR
    J[("journald<br/>dia anterior")] --> P["Producer<br/>journald por período"]
    D[("dpkg.log<br/>apt/history.log")] --> P2["Producer<br/>arquivo"]

    subgraph M["miolo (definido no YAML)"]
        direction LR
        T1["parse"] --> T2["drop_if"] --> T3["classify"]
    end

    P --> T1
    P2 --> T1
    T3 --> C["Consumer summary<br/>agrega o dia"]
    C --> R1["relatório.html"]
    C --> R2["relatório.md"]
```

## Requisitos

- Linux com systemd
- Go 1.26 ou mais recente
- Usuário no grupo `adm` (para ler o journal do sistema)
