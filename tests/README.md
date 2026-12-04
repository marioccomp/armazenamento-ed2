# Testes do grupo

Testes de ponta a ponta: rodam o engine pelo `run.sh`, do mesmo jeito que o
corretor da disciplina, e comparam a saída com as respostas esperadas.

```bash
./tests/run_tests.sh        # todos os casos
./tests/run_tests.sh 07     # só um caso
```

Cada pasta em `cases/` tem etapas `inputN.jsonl` → `expectedN.jsonl`. As etapas
de um caso rodam em processos separados, **no mesmo `--data-dir`**, então toda
etapa depois da primeira testa persistência após reiniciar.

| Caso | O que testa |
| ---- | ----------- |
| `01-insercao` | PUT de chaves novas e GET de cada uma |
| `02-sobrescrita` | PUT na mesma chave três vezes (valor maior e menor); o último vale, inclusive após reiniciar |
| `03-inexistente` | GET e DELETE de chave que nunca existiu → `not_found` |
| `04-remocao` | DELETE, GET da chave removida, DELETE repetido; a remoção persiste |
| `05-reinsercao` | PUT após DELETE da mesma chave, antes e depois de reiniciar |
| `06-tamanhos` | valor vazio `""`, 1 byte, Unicode/emoji, escapes (`\"`, `\\`, `\n`, `\t`, `<>&`) e um valor de 100 000 bytes (maior que o limite de 64 KiB do `bufio.Scanner`) |
| `07-persistencia` | três execuções seguidas no mesmo diretório, como os dois workloads públicos |
| `08-verify` | VERIFY com o log vazio, depois de sobrescritas e remoções, e após reiniciar |
| `09-erros` | linha que não é JSON, op desconhecida, chave ausente, negativa, em string e acima de 2^64−1; o engine responde `error` e continua |
| `10-chaves-extremas` | chaves `0`, `18446744073709551615` e 2^53+1 (perde precisão se virar `float64`) |

Erros seguem o formato oficial `{"id":N,"status":"error","message":"..."}`
(`docs/SPEC.md` §12); o texto do `message` não é comparado, só o `id` e o `status`.

Ainda **não especificados** pela disciplina (mantidos por coerência com o GET):
DELETE de chave inexistente → `not_found` e `id` de linha ilegível → `null`.

## Workload público

Além destes casos, o workload público da disciplina está em `workloads/public/`,
com o verificador oficial em `scripts/check_results.py`:

```bash
./run.sh --data-dir ./data-publica --input workloads/public/persistence-setup.jsonl --output setup-results.jsonl
python3 scripts/check_results.py workloads/public/persistence-setup.expected.jsonl setup-results.jsonl
./run.sh --data-dir ./data-publica --input workloads/public/persistence-restart.jsonl --output restart-results.jsonl
python3 scripts/check_results.py workloads/public/persistence-restart.expected.jsonl restart-results.jsonl
```
