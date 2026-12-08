# ED2 Engine — storage engine chave-valor persistente

Trabalho semestral de Estrutura de Dados II (UFRRJ, 2026.2), *Adaptive Storage Engine
Challenge*. Um engine chave-valor persistente: chaves `uint64`, valores string de tamanho
variável, operações PUT, GET, DELETE e VERIFY recebidas em JSON Lines.

**Repositório:** <https://github.com/marioccomp/armazenamento-ed2>

## Integrantes

| Integrante | Parte no trabalho |
| --- | --- |
| Mario Pereira de Carvalho Junior | Protocolo JSONL (`internal/protocol`) e `engine run` |
| Matheus Constantino | Storage (`internal/storage`), VERIFY, política de fsync, oracle |
| Fernando William | Integração e entrega: `run.sh`, testes do grupo (`tests/`), empacotamento |

## Linguagem, versão e pré-requisitos

- **Go 1.22 ou mais novo** (testado com Go 1.24 e 1.27, Linux amd64). Só a biblioteca
  padrão: nenhuma dependência externa, nenhum download na compilação.
- **Bash**, para o `run.sh` e o `tests/run_tests.sh`.
- **Python 3** só para o verificador da disciplina (`scripts/check_results.py`) e para o
  script opcional de medição dos workloads do relatório.

Instalação do Go no Linux, se ainda não houver: <https://go.dev/doc/install> (ex.: baixar
`go1.22+.linux-amd64.tar.gz`, extrair em `/usr/local` e pôr `/usr/local/go/bin` no `PATH`).
Conferir com `go version`.

## Como executar

```bash
./run.sh --data-dir CAMINHO --input CAMINHO --output CAMINHO
```

**O `run.sh` compila o projeto antes de executar** (`go build -o bin/engine ./cmd/engine`, a
partir da raiz do repositório). A primeira execução leva alguns segundos; as seguintes usam o
cache do Go e levam menos de um segundo. Depois ele executa `bin/engine run` com os mesmos
argumentos. Sem Go instalado, usa um `bin/engine` já existente, se houver.

- O `--data-dir` é criado se não existir, e **nunca é apagado nem reinicializado**: rodar de
  novo com o mesmo diretório continua de onde a execução anterior parou.
- Caminhos relativos são relativos à pasta de onde o `run.sh` é chamado.
- O output tem exatamente uma resposta JSON por operação, na ordem da entrada e com o mesmo
  `id`. Falhas de uma linha viram `{"id": ..., "status": "error", "message": "..."}` e o
  processamento continua; o exit code é 0 sempre que o workload foi processado.

### Validação pública (guia da disciplina)

```bash
./run.sh --data-dir ./data-publica --input workloads/public/persistence-setup.jsonl --output setup-results.jsonl
python3 scripts/check_results.py workloads/public/persistence-setup.expected.jsonl setup-results.jsonl

# Novo processo, mesmo ./data-publica
./run.sh --data-dir ./data-publica --input workloads/public/persistence-restart.jsonl --output restart-results.jsonl
python3 scripts/check_results.py workloads/public/persistence-restart.expected.jsonl restart-results.jsonl
```

Os dois terminam com `PASS`.

### Testes do grupo

```bash
./tests/run_tests.sh             # 10 casos de ponta a ponta pelo run.sh (ver tests/README.md)
make check                       # gofmt + go vet + testes unitários (menos o TestThroughput)
go test -race ./...              # os mesmos testes com o detector de corridas
python3 scripts/workloads_relatorio.py   # os dois workloads da seção de resultados do relatório
```

`make check` pula o `TestThroughput` (100 mil `Put` por modo de sync, que no modo `always` leva
vários minutos em disco lento ou no WSL). Para rodá-lo: `go test -run TestThroughput -v ./internal/storage/`.

### Outros comandos do binário

```bash
bin/engine verify --data-dir DIR   # confere o data.log sem modificar nada; exit 0 se íntegro, 1 se não
bin/engine describe                # descrição do engine em JSON
bin/engine run ... --sync always   # fsync a cada escrita (o padrão é --sync batch)
```

## Formato do protocolo

Entrada, uma operação por linha:

```json
{"id": 1, "op": "put", "key": 91, "value": "abc"}
{"id": 2, "op": "get", "key": 91}
{"id": 3, "op": "delete", "key": 91}
{"id": 4, "op": "verify"}
```

Saída:

```json
{"id": 1, "status": "ok"}
{"id": 2, "status": "ok", "value": "abc"}
{"id": 3, "status": "ok"}
{"id": 4, "status": "ok"}
```

`get` ou `delete` de chave inexistente → `{"id": N, "status": "not_found"}`. Linha
ilegível (sem `id` legível) → erro com `"id": null`. Linhas em branco são ignoradas.

## Arquitetura

Log estruturado *append-only* com índice hash em memória, no modelo **Bitcask** (ADR-001).

```
JSONL → internal/protocol → internal/storage → data.log
          (decodifica,        (índice em RAM:
           valida, responde)   chave → offset, tamanho)
```

- **`cmd/engine`**: a CLI (`run`, `verify`, `init`, `describe`).
- **`internal/protocol`**: lê o JSONL com `bufio.Reader` (sem limite de tamanho de linha),
  decodifica em duas fases para sempre ecoar o `id`, lê a chave direto como `uint64` (nunca
  passa por `float64`) e escreve as respostas (ADR-006, ADR-007).
- **`internal/storage`**: o engine. PUT e DELETE acrescentam um registro no fim do `data.log`;
  GET consulta o índice em memória e lê o valor do disco. Ao abrir, percorre o log e
  reconstrói o índice.
- **`internal/record`**: codificação e validação de um registro, com CRC32-C.
- **`internal/oracle`**: modelo em memória usado só no teste diferencial do storage.

Só o índice fica na RAM; os valores ficam no disco. Nos workloads do relatório, o engine usa
13 MiB de memória com 4,7 MB de dados e até 41 MiB com 163 MB de dados.

## Formato dos arquivos persistentes

O diretório de dados tem um único arquivo, `data.log`. Inteiros em little-endian.

**Cabeçalho do arquivo** (16 bytes, offset 0): `magic` `"ED2KVLOG"` (8 B) · `version` = 1
(uint32) · `header_crc` (CRC32-C dos 12 bytes anteriores). Criado de forma atômica (arquivo
temporário + `fsync` + `rename` + `fsync` do diretório).

**Registro** (17 bytes de cabeçalho + valor):

```
| crc u32 | key u64 | type u8 | vlen u32 | value [vlen] |
```

- `crc`: CRC32-C (Castagnoli) de `key‖type‖vlen‖value`.
- `type`: `1` = PUT, `2` = DELETE (lápide, `vlen = 0`).
- `value`: os bytes UTF-8 da string recebida, até 64 MiB. `""` é um valor válido.

A versão mais recente de uma chave é a que vale; DELETE grava uma lápide e nada é apagado
fisicamente. Detalhes em `docs/SPEC.md` §4.

## Persistência e integridade

- **Durabilidade** (ADR-005): o padrão `--sync batch` faz `fsync` em lote, e o protocolo chama
  `Engine.Sync()` antes de escrever qualquer resposta no output. Toda operação respondida já
  está no disco. O `Close` faz o `fsync` final.
- **Recuperação ao abrir** (SPEC §7): um registro incompleto no fim do arquivo (o que uma
  escrita interrompida deixa) é descartado. Qualquer outro registro inválido (CRC divergente,
  tipo ou tamanho inválido) é tratado como corrupção: **nada é apagado**, o engine abre em modo
  corrompido e `put`, `get`, `delete` e `verify` respondem erro com o offset e o motivo.
- **VERIFY** (ADR-008): confere o cabeçalho, o CRC e os tamanhos de todos os registros, a
  ausência de lixo no fim e, no engine aberto, o índice em memória contra o log. Depois do
  primeiro `verify` com sucesso, os seguintes conferem só o trecho novo do log.

## Limitações conhecidas

- **Índice inteiro em RAM**: uma entrada por chave viva. Com muitas chaves distintas sob um
  limite de memória baixo, o índice estoura antes do disco.
- **Sem compactação**: o log só cresce; versões antigas e lápides continuam ocupando espaço.
- **Recuperação linear**: abrir relê o log inteiro; o tempo cresce com o tamanho do arquivo.
- **Sem lock entre processos**: dois `engine run` no mesmo diretório ao mesmo tempo
  corromperiam o log.
- **Corrupção bloqueia o diretório**: depois de detectada, o engine recusa operações em vez
  de arriscar uma resposta errada; não há reparo automático.
- **O VERIFY não detecta tudo**: um registro inteiro removido do log, ou o arquivo cortado
  exatamente entre dois registros, continuam parecendo válidos (ADR-008).
- **Texto**: linhas com bytes que não são UTF-8 válido e valores com surrogate UTF-16 sem par
  são recusados com erro, em vez de alterados em silêncio (ADR-007).
- **Valores de até 64 MiB**; cada valor é copiado algumas vezes na decodificação do JSON.

## Documentação

- `report.pdf` — relatório do trabalho.
- `docs/DECISIONS.md` — decisões de projeto (ADRs), com alternativas e consequências.
- `docs/SPEC.md` — especificação técnica: formato em disco, durabilidade, recuperação, protocolo.
- `docs/guia-submissao-validacao.pdf` — guia oficial da disciplina.
- `tests/README.md` — como os testes do grupo funcionam.
