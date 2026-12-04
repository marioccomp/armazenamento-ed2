#!/usr/bin/env bash
# run.sh — contrato de execução da disciplina:
#
#   ./run.sh --data-dir CAMINHO --input CAMINHO --output CAMINHO
#
# Repassa os argumentos para `engine run`. Qual binário é usado, em ordem:
#   1. bin/engine-linux-amd64  (binário estático que vai no zip; não precisa de Go)
#   2. bin/engine              (compilado localmente)
#   3. compila bin/engine com `go build`, se o Go estiver instalado
#
# Regras importantes:
#   - NUNCA apaga nem reinicializa o --data-dir: o segundo workload precisa
#     enxergar os dados do primeiro. O engine inicializa o diretório sozinho
#     se ele ainda não existir (init idempotente).
#   - Mensagens do script vão para stderr; o exit code é o do engine.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PREBUILT="$ROOT/bin/engine-linux-amd64"
LOCAL="$ROOT/bin/engine"

die() {
	echo "run.sh: $*" >&2
	exit 1
}

if [ "$#" -eq 0 ]; then
	echo "uso: ./run.sh --data-dir CAMINHO --input CAMINHO --output CAMINHO" >&2
	exit 2
fi

ENGINE=""
if [ "$(uname -s)" = "Linux" ] && [ "$(uname -m)" = "x86_64" ] && [ -f "$PREBUILT" ]; then
	# O zip pode perder o bit de execução dependendo de como foi extraído.
	[ -x "$PREBUILT" ] || chmod +x "$PREBUILT" 2>/dev/null || true
	[ -x "$PREBUILT" ] && ENGINE="$PREBUILT"
fi

if [ -z "$ENGINE" ] && [ -x "$LOCAL" ]; then
	ENGINE="$LOCAL"
fi

if [ -z "$ENGINE" ]; then
	command -v go >/dev/null 2>&1 ||
		die "nenhum binário em bin/ e o Go não está instalado (precisa de Go 1.22+ para compilar)"
	echo "run.sh: compilando bin/engine..." >&2
	(cd "$ROOT" && go build -o "$LOCAL" ./cmd/engine) || die "falha ao compilar o engine"
	ENGINE="$LOCAL"
fi

exec "$ENGINE" run "$@"
