#!/usr/bin/env bash
# Remove dados pessoais das amostras de log antes do commit.
# Uso: scripts/anonymize.sh [diretório]   (padrão: testdata)

# -e: para no primeiro erro; -u: erro se usar variável não definida;
# -o pipefail: um pipe falha se qualquer comando dele falhar.
set -euo pipefail

DIR="${1:-testdata}"

# Lidos da própria máquina, então o script funciona em qualquer computador.
HOST="$(hostname)"
USER_NAME="$(whoami)"
MACHINE_ID="$(cat /etc/machine-id)"
ZERO_ID="00000000000000000000000000000000"

for file in "$DIR"/*; do
    [ -f "$file" ] || continue

    # A ordem importa: o hostname contém o nome do usuário,
    # então ele precisa ser trocado primeiro.
    sed -i -E \
        -e "s/${HOST}/host/g" \
        -e "s/${USER_NAME}/user/g" \
        -e "s/${MACHINE_ID}/${ZERO_ID}/g" \
        -e "s/\"_BOOT_ID\":\"[0-9a-f]{32}\"/\"_BOOT_ID\":\"${ZERO_ID}\"/g" \
        -e "s/b=[0-9a-f]{32}/b=${ZERO_ID}/g" \
        "$file"

    # Logs de pacotes não têm IPs, e versões como 1.12.1.2 parecem IPs
    # para a regex. Por isso a troca de IP pula esses arquivos.
    case "$(basename "$file")" in
        dpkg*|apt*) ;;
        *) sed -i -E "s/\b[0-9]{1,3}(\.[0-9]{1,3}){3}\b/192.0.2.1/g" "$file" ;;
    esac

    echo "anonimizado: $file"
done

# Conferência final: falha se sobrou algum dado pessoal.
if grep -rqiE "${USER_NAME}|${HOST}|${MACHINE_ID}" "$DIR"; then
    echo "ERRO: ainda há dados pessoais em $DIR" >&2
    exit 1
fi
echo "ok: nenhum dado pessoal encontrado"
