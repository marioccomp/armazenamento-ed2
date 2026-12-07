#!/usr/bin/env bash
# scripts/package.sh — monta o zip de entrega no formato do guia da disciplina
# (docs/guia-submissao-validacao.pdf, resumido em docs/SPEC.md §12.3).
#
#   ./scripts/package.sh IDENTIFICADOR_DO_GRUPO
#   ./scripts/package.sh 07                        # gera ED2_2026_2_grupo-07.zip
#   ./scripts/package.sh mario-matheus-fernando    # sem número: o professor liberou usar os nomes
#
# Rodar no Linux/WSL, a partir de um commit limpo. O zip tem, NA RAIZ:
#   README.md, run.sh, cmd/ + internal/ (código-fonte), tests/, report.pdf
# e o resto dos arquivos versionados (docs/, scripts/, workloads/, Makefile...).
#
# Não vai binário: o guia pede para não enviar binários nem arquivos gerados,
# e o run.sh compila com `go build` na primeira execução (documentado no README).
# git archive preserva o bit de execução do run.sh e os finais de linha LF.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

if [ "$#" -ne 1 ] || ! [[ "$1" =~ ^[A-Za-z0-9-]+$ ]]; then
	echo "uso: ./scripts/package.sh IDENTIFICADOR   (ex.: 07 ou mario-matheus-fernando; letras, números e -)" >&2
	exit 2
fi
OUT="$ROOT/ED2_2026_2_grupo-$1.zip"

die() {
	echo "package.sh: $*" >&2
	exit 1
}

if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
	die "há mudanças não commitadas; o zip usa só o HEAD. Faça commit antes de empacotar."
fi

for f in README.md run.sh tests/run_tests.sh report.pdf; do
	git cat-file -e "HEAD:$f" 2>/dev/null || die "falta $f no commit atual (obrigatório no zip)"
done

# Confere que o que vai no zip compila e passa nos testes antes de empacotar.
echo "package.sh: conferindo build e testes do grupo..." >&2
rm -rf bin
./tests/run_tests.sh >/dev/null || die "tests/run_tests.sh falhou; rode-o para ver os detalhes"
rm -rf bin

rm -f "$OUT"
git archive --format=zip -o "$OUT" HEAD
echo "package.sh: gerado $OUT" >&2
echo "package.sh: antes de enviar, extraia numa pasta nova e siga o README." >&2
