#!/usr/bin/env bash
# scripts/package.sh — monta o zip de entrega.
#
#   ./scripts/package.sh [saida.zip]
#
# Rodar no Linux/WSL, a partir de um commit limpo. O zip contém:
#   - todos os arquivos versionados no HEAD (git archive preserva o
#     bit de execução do run.sh e os finais de linha LF do .gitattributes);
#   - bin/engine-linux-amd64, binário estático, para a máquina de correção
#     não precisar de Go;
#   - docs/RELATORIO.pdf, se existir (mesmo sem estar versionado).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${1:-$ROOT/entrega-ed2.zip}"
cd "$ROOT"

if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
	echo "package.sh: há mudanças não commitadas; o zip usa só o HEAD." >&2
	echo "package.sh: commit antes de empacotar." >&2
	exit 1
fi

echo "package.sh: compilando binário estático linux/amd64..." >&2
mkdir -p bin
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" \
	-o bin/engine-linux-amd64 ./cmd/engine
chmod +x bin/engine-linux-amd64

extra=(--add-file=bin/engine-linux-amd64)
# --add-file grava o arquivo na raiz do prefixo; os prefixos abaixo o colocam
# de volta em bin/ e docs/ dentro do zip.
args=(--format=zip --prefix=armazenamento-ed2/bin/ "${extra[@]}")
if [ -f docs/RELATORIO.pdf ]; then
	args+=(--prefix=armazenamento-ed2/docs/ --add-file=docs/RELATORIO.pdf)
fi
args+=(--prefix=armazenamento-ed2/)

rm -f "$OUT"
git archive "${args[@]}" -o "$OUT" HEAD
echo "package.sh: gerado $OUT" >&2
echo "package.sh: teste antes de enviar: extraia numa pasta nova e siga o README." >&2
