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

O texto do campo `error` não é comparado, só o `id` e o `status`.

Formatos ainda **não confirmados** pela especificação formal da disciplina
(ajustar os `expected` se ela disser outra coisa): DELETE de chave inexistente
(`not_found`), `id` de linha ilegível (`null`) e resposta de VERIFY (`ok`).
