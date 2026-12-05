#!/usr/bin/env bash
# tests/run_tests.sh — testes de ponta a ponta do grupo, pelo run.sh.
#
#   ./tests/run_tests.sh            # roda todos os casos
#   ./tests/run_tests.sh 07         # só os casos cujo nome contém "07"
#
# Cada caso é uma pasta em tests/cases/ com etapas numeradas:
#   input1.jsonl -> expected1.jsonl
#   input2.jsonl -> expected2.jsonl   (opcional)
#   ...
# Todas as etapas de um caso rodam em sequência NO MESMO --data-dir, em
# processos separados: é assim que testamos persistência após reiniciar,
# como nos workloads públicos.
#
# Comparação: a saída precisa bater byte a byte com o expected, com uma
# exceção: o texto do campo "message" é ignorado (só o status "error" e o id
# importam), para a mensagem poder melhorar sem quebrar os testes.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CASES="$ROOT/tests/cases"
FILTER="${1:-}"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# Remove ,"message":"..." de cada linha (respeitando aspas escapadas).
# O formato oficial de erro é {"id":N,"status":"error","message":"..."} (docs/SPEC.md §12).
normalize() {
	sed -E 's/,"message":"([^"\\]|\\.)*"//' "$1"
}

pass=0
fail=0
failed=()

for dir in "$CASES"/*/; do
	name="$(basename "$dir")"
	if [ -n "$FILTER" ] && [[ "$name" != *"$FILTER"* ]]; then
		continue
	fi

	data="$WORK/$name/data"
	mkdir -p "$WORK/$name"
	ok=1
	step=1
	while [ -f "$dir/input$step.jsonl" ]; do
		out="$WORK/$name/output$step.jsonl"
		err="$WORK/$name/stderr$step.txt"
		if ! "$ROOT/run.sh" --data-dir "$data" --input "$dir/input$step.jsonl" --output "$out" 2>"$err"; then
			echo "FALHOU $name (etapa $step): run.sh saiu com erro"
			sed 's/^/    /' "$err"
			ok=0
			break
		fi
		if ! diff -u <(normalize "$dir/expected$step.jsonl") <(normalize "$out") >"$WORK/$name/diff$step.txt"; then
			echo "FALHOU $name (etapa $step): saída diferente do esperado"
			# Corta linhas enormes (o caso 06 tem um valor de 100 KB).
			cut -c1-200 "$WORK/$name/diff$step.txt" | head -40 | sed 's/^/    /'
			ok=0
			break
		fi
		step=$((step + 1))
	done

	if [ "$step" -eq 1 ] && [ "$ok" -eq 1 ]; then
		echo "FALHOU $name: nenhum input1.jsonl"
		ok=0
	fi

	if [ "$ok" -eq 1 ]; then
		echo "ok     $name ($((step - 1)) etapa(s))"
		pass=$((pass + 1))
	else
		fail=$((fail + 1))
		failed+=("$name")
	fi
done

echo
echo "$pass passaram, $fail falharam"
if [ "$fail" -gt 0 ]; then
	printf '  - %s\n' "${failed[@]}"
	exit 1
fi
