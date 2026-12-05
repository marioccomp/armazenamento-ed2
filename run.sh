#!/usr/bin/env bash
# run.sh — contrato de execução da disciplina:
#
#   ./run.sh --data-dir CAMINHO --input CAMINHO --output CAMINHO
#
# Compila o engine (go build, Go 1.22+) e repassa os argumentos para
# `engine run`. Com o cache do Go, a recompilação depois da primeira vez
# leva menos de um segundo, e garante que nunca roda um binário desatualizado.
# Sem Go instalado, usa um binário já existente em bin/, se houver.
#
# Regras importantes:
#   - NUNCA apaga nem reinicializa o --data-dir: o segundo workload precisa
#     enxergar os dados do primeiro. O engine cria e inicializa o diretório
#     sozinho quando ele ainda não existe (init idempotente).
#   - Mensagens do script vão para stderr; o exit code é o do engine.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENGINE="$ROOT/bin/engine"

die() {
	echo "run.sh: $*" >&2
	exit 1
}

if [ "$#" -eq 0 ]; then
	echo "uso: ./run.sh --data-dir CAMINHO --input CAMINHO --output CAMINHO" >&2
	exit 2
fi

if command -v go >/dev/null 2>&1; then
	(cd "$ROOT" && go build -o "$ENGINE" ./cmd/engine) || die "falha ao compilar o engine"
elif [ ! -x "$ENGINE" ]; then
	die "Go não encontrado e não há bin/engine; instale o Go 1.22+ (veja o README)"
fi

exec "$ENGINE" run "$@"
