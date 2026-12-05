# Especificação técnica — Entrega 1 (Persistent Storage Engine)

Este documento define **o que** o engine da E1 faz e **como** ele grava os dados.
Quando algo aqui conflitar com o enunciado (`docs/ENUNCIADO.md`), o enunciado vence;
registre o conflito em `docs/DECISIONS.md`.

---

## 1. Visão geral da arquitetura

**Log estruturado append-only + índice hash em memória** (modelo "Bitcask").

- Todos os dados ficam em um arquivo de log (`data.log`) onde **só se escreve no final**.
- PUT acrescenta um registro com o valor novo. A versão mais recente de uma chave é a que vale.
- DELETE acrescenta uma **lápide** (tombstone). Nada é apagado fisicamente.
- Na RAM fica só o índice `map[uint64]location` (onde está o valor no arquivo). Os valores nunca ficam inteiros em memória.
- Ao abrir, o engine percorre o log, reconstrói o índice e **trunca o fim do arquivo no primeiro registro inválido**, que é a sobra de um crash.

**Por que essa arquitetura na E1** (registrar em `docs/DECISIONS.md` como ADR-001):

- É a forma mais simples de garantir atomicidade por registro e recuperação após crash. Nunca se sobrescreve dado válido, então um crash só pode corromper o _último_ registro.
- Escrita sequencial é o padrão mais rápido para disco.
- Evolui naturalmente para a E2: o log vira o WAL de uma LSM Tree (memtable + SSTables ordenadas → SCAN). A alternativa é manter o log e adicionar uma B+ Tree.

**Limitações conhecidas** (documentar, não resolver na E1):

- O índice inteiro em RAM ocupa ~16 B de payload por chave, mais o overhead do `map`. Isso não escala para datasets enormes sob limite de memória. A E2 resolve.
- O arquivo só cresce: versões antigas e lápides ocupam espaço. A compactação fica para a E2/E3.
- O tempo de recuperação é proporcional ao tamanho do log. Um checkpoint ou _hint file_ fica para depois.

---

## 2. Estrutura do repositório

```
ed2-engine/
├── CLAUDE.md
├── README.md                  # como compilar, rodar, testar (para o professor)
├── go.mod
├── Dockerfile                 # multi-stage; binário estático em /engine
├── Makefile                   # build, test, crashtest, bench, docker
├── cmd/
│   ├── engine/main.go         # CLI: init | run | verify | describe
│   └── gen/main.go            # gerador de workloads JSONL (seed reprodutível)
├── internal/
│   ├── record/                # codificação/decodificação do registro + CRC
│   ├── storage/               # Engine: Open, Put, Get, Delete, Close, recuperação, verify
│   ├── protocol/              # leitura do workload JSONL e escrita das respostas
│   └── oracle/                # implementação de referência em memória (só para testes)
├── scripts/
│   ├── crashtest.sh           # loop: roda, kill -9 em tempo aleatório, verifica
│   └── bench.sh               # roda benchmarks e gera CSV em results/
├── results/                   # CSVs dos experimentos (versionados)
└── docs/
    ├── ENUNCIADO.md
    ├── SPEC.md                # este arquivo
    ├── ARCHITECTURE.md        # explicação para humanos, com diagrama do formato de disco
    ├── DECISIONS.md           # ADRs numerados
    ├── EXPERIMENTS.md         # metodologia, tabelas, gráficos, análise
    ├── ROADMAP.md             # ideias para E2 e E3
    └── AI_ASSISTED.md         # seção "AI-Assisted Engineering" (exigida na entrega final)
```

Mantenha `internal/storage` sem dependência de `protocol`: o engine não sabe nada de JSON.

---

## 3. Interface de linha de comando

Seguir o formato de referência do enunciado:

```
engine init     --data-dir DIR
engine run      --data-dir DIR --input FILE --output FILE [--sync batch|always|none] [--batch-size N]
engine verify   --data-dir DIR
engine describe
```

| Comando    | Comportamento                                                                                                                                                         | Saída / exit code                                                             |
| ---------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| `init`     | Cria `DIR` se não existir e um `data.log` vazio com cabeçalho. Se já existir um diretório válido, não apaga nada (idempotente).                                       | 0 sucesso; ≠0 erro                                                            |
| `run`      | Abre o engine (com recuperação), processa o workload em ordem e escreve uma resposta por operação, **na mesma ordem**. Se `DIR` não estiver inicializado, inicializa. | 0 sucesso; ≠0 erro fatal de E/S                                               |
| `verify`   | **Somente leitura.** Percorre o log, checa cabeçalho, CRCs e tamanhos, e reporta. Não trunca nada.                                                                    | Imprime JSON com o resultado (ver §7); 0 se íntegro, 1 se encontrou corrupção |
| `describe` | Imprime JSON descrevendo o engine (ver §8).                                                                                                                           | 0                                                                             |

Logs e diagnósticos vão para **stderr**. O stdout e o arquivo de output são só para o protocolo.

---

## 4. Formato em disco

### 4.1 Diretório de dados

```
DIR/
└── data.log
```

Na E1 existe um único arquivo. Se algum dia houver mais (E2+), crie um `MANIFEST`.

### 4.2 Cabeçalho do arquivo (16 bytes, no offset 0)

| Offset | Tamanho | Campo      | Valor                   |
| ------ | ------- | ---------- | ----------------------- |
| 0      | 8       | magic      | `"ED2KVLOG"` (ASCII)    |
| 8      | 4       | version    | `1` (uint32 LE)         |
| 12     | 4       | header_crc | CRC32-C dos bytes 0..11 |

`init` grava o cabeçalho num arquivo temporário, faz `fsync` e `rename` para `data.log`,
e por fim `fsync` do diretório. Assim, ou o arquivo existe completo ou não existe.
Um cabeçalho inválido é erro fatal: **não** truncar nem recriar automaticamente.

### 4.3 Registro

Todos os inteiros em **little-endian**.

```
+---------+---------+--------+-----------+-----------------+
| crc u32 | key u64 | type u8| vlen u32  | value [vlen]    |
+---------+---------+--------+-----------+-----------------+
  4 B       8 B       1 B      4 B         vlen B
  └──────────── cabeçalho do registro: 17 B ──────────────┘
```

- `crc` = **CRC32-C (Castagnoli)** de `key‖type‖vlen‖value`. Use `hash/crc32` com `crc32.MakeTable(crc32.Castagnoli)`, que tem aceleração por hardware.
- `type`: `1` = PUT, `2` = DELETE (lápide, `vlen = 0`). Qualquer outro valor é registro inválido.
- `vlen ≤ MaxValueSize` (constante, ex.: 64 MiB; documentar). Um valor acima disso é tratado como corrupção.
- `value`: bytes UTF-8 da string recebida no JSON, exatamente como recebidos. **Valor vazio (`""`) é válido** e diferente de "não existe".

### 4.4 Índice em memória

```go
type location struct {
    offset int64  // posição do primeiro byte do value
    size   uint32 // vlen
}
index map[uint64]location
```

---

## 5. Semântica das operações

| Operação                           | Efeito                                                                                  | Resposta                                                                  |
| ---------------------------------- | --------------------------------------------------------------------------------------- | ------------------------------------------------------------------------- |
| `put(k, v)`                        | Acrescenta um registro PUT e atualiza o índice. Sobrescreve se `k` existir.             | `{"id":N,"status":"ok"}`                                                  |
| `get(k)`                           | Lê o valor via índice.                                                                  | `{"id":N,"status":"ok","value":"..."}` ou `{"id":N,"status":"not_found"}` |
| `delete(k)`                        | Se `k` existe: acrescenta a lápide e remove do índice. Se não existe: não escreve nada. | `{"id":N,"status":"ok"}` ou `{"id":N,"status":"not_found"}` ⚠️            |
| `scan`                             | Fora do escopo da E1.                                                                   | `{"id":N,"status":"error","error":"scan not supported"}` ⚠️               |
| op desconhecida / linha malformada | Não altera estado.                                                                      | `{"id":N,"status":"error","error":"..."}` (se o id for legível)           |

⚠️ = **pendente de confirmação** com a especificação formal do professor (ver §12).
Isole essas escolhas em um único lugar no código para trocar fácil.

---

## 6. Política de durabilidade (crítico)

**Invariante:** uma resposta só é escrita no arquivo de output depois que todos os registros
das operações até ela estão em disco com `fsync`.

**Modo usado pelo `engine run`: `SyncBatch`** (padrão `--sync batch`, ver ADR-005). O
`protocol.Run` escreve as respostas através de um escritor que chama `Engine.Sync()` antes de
repassar qualquer byte ao output, então a invariante acima vale. `--sync always` vira `SyncAlways`
e `--sync none` vira `SyncNone`. Medido no Linux, 49 mil operações pelo `engine run`: ~6,3 s com
`always` e ~0,27 s com `batch`, com saída e `data.log` idênticos. No Windows, 100 mil `Put` de
100 B: ~1 min 57 s com `SyncAlways` e ~180 ms com `SyncBatch`.

Modos do storage (`storage.Options.Sync`):

- `SyncAlways` (padrão de `storage.Options{}`): `fsync` a cada escrita, antes de o `Put`/`Delete`
  retornar. `Sync()` não faz nada.
- `SyncBatch` (group commit, usado pelo `engine run`): as escritas
  passam por um `bufio.Writer` de 1 MiB. A cada `Options.BatchSize` escritas (padrão 1024), em
  `Engine.Sync()` e em `Close`, o engine faz flush do buffer + `fsync` do log.
  Um `Put`/`Delete` que retornou sucesso **não está necessariamente durável**: por isso o
  `protocol.Run` chama `Engine.Sync()` antes de cada escrita no arquivo de output.
- `SyncNone`: sem `fsync`, nem no `Close` (só para medir; **nunca** o padrão).

**Leituras e buffer (`SyncBatch`):** um `GET` enxerga escritas que ainda estão no buffer. Se o valor da chave
termina depois do fim já entregue ao sistema operacional, o `Get` faz flush do buffer (sem `fsync`)
e lê com `ReadAt`, como sempre. Valores maiores que o buffer vão direto para o arquivo, então o
buffer nunca segura valores grandes em RAM.

---

## 7. Recuperação e verificação

### Recuperação (em todo `Open`)

1. Validar o cabeçalho do arquivo.
2. Percorrer os registros sequencialmente a partir do offset 16:
   - cabeçalho do registro incompleto → parar;
   - `type` inválido ou `vlen > MaxValueSize` → parar;
   - valor incompleto → parar;
   - CRC divergente → parar;
   - caso contrário, aplicar no índice (PUT insere/atualiza, DELETE remove).
3. Se sobrar algo depois do último registro válido:
   - **registro incompleto** (cabeçalho ou valor termina depois do fim do arquivo), que é o que um crash
     deixa: logar em stderr quantos bytes foram descartados, `Truncate` para o fim válido e `fsync`;
   - **qualquer outro registro inválido** (CRC divergente, `type` inválido, `vlen > MaxValueSize`): é
     corrupção, não crash. Nada é truncado. O engine abre em **modo corrompido**: `Put`, `Get` e
     `Delete` devolvem `storage.ErrCorrupted` (com offset e motivo), o protocolo responde `error` para
     essas ops e para o `verify`, e o `engine verify` continua apontando o problema (ADR-008).

> Decisão consciente: parar no **primeiro** registro inválido. A versão anterior truncava em qualquer
> caso, e um byte trocado no meio do arquivo apagava registros válidos posteriores e fazia o `get`
> devolver valores antigos (achado da Pessoa C em 5/12). Como o índice só conhece o que vem antes do
> problema, o modo corrompido prefere recusar a responder a arriscar uma resposta errada.

### `verify` (somente leitura)

Mesma varredura, sem modificar nada (nunca trunca). Ver ADR-008. Duas entradas, mesmo relatório:

- `storage.VerifyDir(dir)`: abre `data.log` somente para leitura. Usado por `engine verify`, que
  imprime o relatório indentado no stdout e sai com 0 se `ok`, 1 se não (erro de E/S ou diretório
  não inicializado: mensagem em stderr, exit 1).
- `(*Engine).Verify()`: engine já aberto, usado pela operação `verify` do protocolo JSONL. Em
  `SyncBatch` faz flush do buffer antes de ler. Além do log, confere o índice em memória: a
  varredura termina em `e.end`, o número de chaves vivas é `len(index)` e cada chave aponta para o
  offset e o tamanho do último PUT dela. A primeira chamada do processo percorre o log inteiro; as
  seguintes, depois de um resultado OK, leem só o trecho escrito desde a anterior (ADR-008).

```json
{
  "ok": true,
  "records": 12345,
  "live_keys": 9876,
  "valid_bytes": 1048576,
  "file_bytes": 1048576,
  "tail_garbage_bytes": 0
}
```

| Campo                | Significado                                                                |
| -------------------- | -------------------------------------------------------------------------- |
| `ok`                 | cabeçalho válido, todos os registros válidos, sem lixo no fim e (no engine aberto) índice consistente |
| `records`            | registros válidos (PUT + DELETE) até o primeiro inválido                   |
| `live_keys`          | chaves vivas segundo o log                                                 |
| `valid_bytes`        | offset logo após o último registro válido (inclui os 16 B do cabeçalho)   |
| `file_bytes`         | tamanho do arquivo                                                         |
| `tail_garbage_bytes` | `file_bytes - valid_bytes`                                                 |
| `error`              | motivo quando `ok` é `false`; omitido quando `ok` é `true`                 |

O `error` de retorno em Go é só para falha de E/S (e `ErrNotInitialized`/`ErrClosed`); corrupção
vai em `ok = false` + `error`.

---

## 8. `describe`

```json
{
  "name": "ed2-engine",
  "version": "1.0.0",
  "delivery": 1,
  "language": "go",
  "architecture": "append-only log + in-memory hash index (Bitcask-style)",
  "durability": "fsync per write before each response",
  "integrity": "CRC32-C per record",
  "operations": ["put", "get", "delete", "verify"]
}
```

---

## 9. Protocolo JSONL — cuidados de implementação

- Ler com `bufio.Reader` e `ReadBytes('\n')`, ou com `bufio.Scanner` com buffer grande.
  O `Scanner` padrão quebra em linhas maiores que 64 KiB, e valores grandes são uma família de teste.
- Decodificar `key`, `start` e `end` direto em `uint64` (struct tipada) ou com `UseNumber()`.
  **Nunca** via `interface{}`/`float64`.
- Não escrever respostas com `map[string]any`: a ordem dos campos fica aleatória e é mais lento.
  Use structs com tags `json:",omitempty"`.
- `encoder.SetEscapeHTML(false)`, para que `<`, `>` e `&` saiam literais.
- Escrever as respostas com `bufio.Writer` respeitando a invariante do §6.
- Strings com caracteres não-ASCII e escapes (`\n`, `\"`, `é`) devem sair idênticas
  semanticamente ao que entrou. Faça teste de ida e volta.

---

## 10. Testes (critérios de aceite)

### 10.1 Unitários (`internal/record`, `internal/storage`)

- Encode/decode de registro: ida e volta; CRC detecta 1 bit trocado em qualquer posição.
- Engine: put/get/delete/sobrescrita/valor vazio/valor de vários MB/chave `0` e `math.MaxUint64`.
- Reabrir após `Close` preserva o estado.
- Recuperação: para **cada** offset de truncamento possível em um log pequeno, reabrir e conferir que o estado
  é igual ao de algum prefixo das operações (teste exaustivo por offset).
- Lixo aleatório no fim é descartado; lixo no cabeçalho do arquivo dá erro fatal.

### 10.2 Teste diferencial contra o oracle

- `internal/oracle`: um `map[uint64]string` simples.
- Gerar N operações aleatórias (seed fixa), aplicar no engine e no oracle, e comparar toda resposta.
  Fechar e reabrir o engine em pontos aleatórios no meio da sequência.

### 10.3 Teste de crash (`scripts/crashtest.sh`)

Loop com X iterações:

1. gerar um workload com seed `i`;
2. iniciar `engine run` em background e dar `kill -9` após um tempo aleatório;
3. rodar `engine verify` (deve dar exit 0 depois que um `Open` recuperar) e um workload de GETs de todas as chaves tocadas;
4. **critério:** o estado final corresponde ao de um prefixo `P` do workload, com `P` ≥ número de respostas
   já gravadas no output antes do kill. Nada confirmado pode sumir, e nada pode aparecer pela metade.

### 10.4 Race detector

- `go test -race ./...` limpo.

---

## 11. Experimentos (para `docs/EXPERIMENTS.md`)

Gerar os workloads com `cmd/gen` (seed, nº de ops, nº de chaves, distribuição `uniform|sequential|zipf`,
tamanho de valor fixo ou faixa, proporção put/get/delete). Os resultados vão em CSV em `results/`.

Medições mínimas para a E1:

1. **Throughput** (ops/s) de put-only, get-only e misto 50/50, para valores de 100 B, 1 KiB e 64 KiB.
2. **Custo do fsync**: `--sync always` vs `batch` (vários `--batch-size`) vs `none`.
3. **Tempo de recuperação** em função do tamanho do log (ex.: 10 MB, 100 MB, 1 GB).
4. **Amplificação de espaço**: tamanho do log ÷ tamanho dos dados vivos, em workloads com muitas sobrescritas.
5. **Pico de memória** (RSS) em função do número de chaves.

Para cada experimento, registrar: máquina, versão do Go, comando exato, seed, média de ≥3 execuções.
A análise deve ligar os números às decisões de arquitetura (ex.: "a amplificação cresce linearmente com as
sobrescritas porque não há compactação, o que motiva a compactação na E2").

---

## 12. Respostas do professor (entrega única)

Fontes: `docs/guia-submissao-validacao.pdf` (guia de submissão e validação) e o workload
público em `workloads/public/` + `scripts/check_results.py` (verificador oficial).
Anotado pela Pessoa C em 4/12. Em caso de dúvida, prevalecem os comunicados do Moodle.

### 12.1 Protocolo — confirmado

| Caso | Resposta oficial | Nosso engine (main em 4/12) |
| ---- | ---------------- | --------------------------- |
| put | `{"id":N,"status":"ok"}` | igual |
| get existente | `{"id":N,"status":"ok","value":"..."}` | igual |
| get inexistente | `{"id":N,"status":"not_found"}` | igual |
| delete existente | `{"id":N,"status":"ok"}` | igual |
| verify íntegro | `{"id":N,"status":"ok"}` — **sem campos extras** | igual |
| op de verify na entrada | `{"id":N,"op":"verify"}` (sem `key`) | igual |
| **erro** | `{"id":N,"status":"error","message":"..."}` | ⚠️ **usa `"error"` no lugar de `"message"`** |

- Uma resposta por operação de entrada, na mesma ordem, ecoando o mesmo `id`.
- O verificador compara **o objeto JSON inteiro** (`dict == dict`): campo extra ou com outro
  nome reprova a linha. Ordem dos campos e espaços não importam.
- **Ainda não especificado:** `delete` de chave inexistente (mantemos `not_found`, coerente com
  o `get`) e o `id` de linha ilegível (mantemos `null`). Não aparecem no workload público.

### 12.2 Execução e validação

- Contrato: `./run.sh --data-dir CAMINHO --input CAMINHO --output CAMINHO`.
  O script deve **criar o diretório de dados** quando necessário e **pode compilar** o projeto,
  desde que o README documente a etapa e as versões das ferramentas. Ambiente de referência: Linux.
- Validação pública: `persistence-setup.jsonl` e depois `persistence-restart.jsonl`, em processos
  separados e no mesmo `--data-dir`; cada um conferido com
  `python scripts/check_results.py ESPERADO.jsonl RESULTADO.jsonl`, que precisa imprimir `PASS`.
  Resultado em 4/12: **PASS 8/8 e PASS 5/5**.

### 12.3 Submissão

- **Pelo Moodle** (resolve a contradição Moodle × Discord do enunciado). Vale a última versão
  enviada antes de 7/12 às 23h59.
- Um único zip **`ED2_2026_2_grupo-XX.zip`** (XX = número do grupo), contendo **na raiz**:
  `README.md`, `run.sh`, código-fonte (`src/` ou equivalente: para nós, `cmd/` + `internal/`),
  `tests/` e **`report.pdf`** (2 a 4 páginas).
- **Não enviar** datasets grandes, dependências baixadas, binários temporários, arquivos gerados
  ou pastas de IDE. Por isso o zip não leva binário: o `run.sh` compila com `go build`.
- README deve ter: integrantes, linguagem e versão, pré-requisitos, comandos do `run.sh` e dos
  testes, formato dos arquivos persistentes, arquitetura e limitações.
- report.pdf: arquitetura, formato dos arquivos, persistência, limitações, resultados de dois
  workloads simples, contribuição de cada integrante e nota sobre uso de IA.

### 12.4 Itens antigos que deixaram de existir

Docker, caminho `/engine`, ED2Bench e teste de crash não fazem parte da entrega única.

---

## 13. Checklist de implementação (ordem sugerida)

Cada item = um commit, com testes passando.

1. [x] Esqueleto: `go.mod`, layout de pastas, `Makefile`, `cmd/engine` com os 4 subcomandos vazios, `describe` funcionando.
2. [x] `internal/record`: encode/decode + CRC32-C + testes de ida e volta e de bit flip.
3. [x] `internal/storage`: `init` atômico, cabeçalho do arquivo, `Open` com recuperação, `Put`/`Get`/`Delete`/`Close` com `--sync always`.
4. [x] Testes de storage: reabrir, truncamento exaustivo por offset, lixo no fim.
5. [x] `internal/oracle` + teste diferencial com reaberturas aleatórias.
6. [ ] `internal/protocol` + `engine run` completo; teste de ida e volta com strings Unicode/escapes e valores grandes.
7. [x] Group commit no storage (`SyncBatch` + `Engine.Sync()`, com o GET enxergando o buffer). O `engine run` continua em `SyncAlways` até o protocolo chamar `Sync()` antes de escrever as respostas (ADR-005).
8. [x] `engine verify` + `Engine.Verify()` para a operação `verify` do protocolo.
9. [ ] `cmd/gen` (gerador de workloads).
10. [ ] `scripts/crashtest.sh` rodando ≥100 iterações sem falha.
11. [ ] `Dockerfile` multi-stage (binário estático, `CGO_ENABLED=0`) com o executável em `/engine`.
12. [ ] `scripts/bench.sh` + experimentos do §11 + `docs/EXPERIMENTS.md`.
13. [ ] `docs/ARCHITECTURE.md`, `docs/DECISIONS.md`, `README.md` finais.
