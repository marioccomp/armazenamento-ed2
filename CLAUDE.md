# ED2 — Storage Engine (contexto para o Claude Code)

Trabalho de Estrutura de Dados II (UFRRJ), feito em grupo de 3. Construímos um
**storage engine chave-valor persistente** em Go.

**O enunciado mudou para uma entrega única.** O que vale agora:

- **Entrega:** segunda, 7/12/2026, às 23h59 (horário de Brasília). Código congelado às 18h.
- **Apresentação:** terça, 8/12/2026, em sala. Cada integrante explica a própria parte.
- **Submissão:** `.zip` + link do GitHub. O enunciado se contradiz (Moodle na seção 7,
  Discord na seção 9); confirmar com o professor e, na dúvida, enviar pelos dois.
- **Correção:** testes automatizados em Linux, via
  `run.sh --data-dir CAMINHO --input CAMINHO --output CAMINHO` e o verificador da disciplina.
  Dois workloads públicos rodam **em sequência no mesmo diretório de dados**.
- **Sem Docker, sem SCAN, sem crash recovery, sem benchmarks completos.**

| Critério                                          | Peso |
| ------------------------------------------------- | ---- |
| Correção de PUT, GET e DELETE                     | 40%  |
| Persistência, reinicialização e integridade (VERIFY) | 25%  |
| Arquitetura, organização do código e README       | 20%  |
| Testes e relatório curto                          | 15%  |

Documentos:

- `docs/ENUNCIADO.md` — ⚠️ ainda é o enunciado **antigo** (3 entregas). O enunciado novo vence.
- `docs/SPEC.md` — especificação técnica escrita para a E1 antiga. Continua válida para o
  formato em disco (§4), a recuperação (§7) e os cuidados com JSONL (§9). **Ignorar**:
  Dockerfile, crashtest, bench/experimentos (§10.3, §11), E2/E3 e o checklist de 13 passos (§13),
  que foi substituído pelo plano abaixo.
- `docs/DECISIONS.md` — ADRs. Toda decisão não óbvia vira uma entrada (contexto → decisão →
  alternativas → consequências); o grupo precisa defender as escolhas na apresentação.

## Arquitetura (mantida)

Log append-only (`data.log`) + índice hash em memória, estilo Bitcask (ADR-001).
Os valores ficam só no disco; na RAM fica apenas `chave → (offset, tamanho)`.
Isso atende à regra de não manter o dataset inteiro em RAM. Índice em memória
secundária e compactação ficam como "limitações e trabalhos futuros" no relatório.

## Escopo da entrega única

**Pronto** (commit `f1efa97`): `internal/record` (registro com CRC32-C) e `internal/storage`
(Init atômico, Open com recuperação, Put/Get/Delete/Close), com testes.

**Falta (obrigatório):**

- `internal/protocol` + `engine run`, incluindo a operação `verify` dentro do JSONL.
- `engine verify` na CLI (reaproveita o `scanLog`).
- `run.sh` na raiz, no contrato da disciplina.
- `tests/` com workloads do grupo + respostas esperadas + `tests/run_tests.sh`.
- `README.md`, relatório de 2 a 4 páginas (com nota de uso de IA) e atualização de `docs/DECISIONS.md`.

**Simplificado:** política de fsync (medir com `SyncAlways`; se ficar lento, só `Sync()` no
`Close` ou fsync por lote — decisão da Pessoa B, registrada na ADR-005); oracle e gerador
de workloads em versão curta.

**Fora:** crashtest com `kill -9`, Dockerfile, bench completo, SCAN, compactação.

**Prioridade se algo atrasar:** workloads públicos passando > `run.sh` e README >
testes do grupo > relatório > oracle e fsync por lote.

## Divisão do trabalho

Cada pessoa é dona de uma frente com fronteira clara no código. Uma branch por pessoa
(`protocolo`, `storage`, `entrega`); merge na `main` só com `make check` passando.

- **Pessoa A — Mario — protocolo e `engine run`** (`internal/protocol`, `cmdRun` em `cmd/engine/main.go`).
  JSONL lido com `bufio.Reader` + `ReadBytes('\n')`; struct tipada com `Key uint64`;
  respostas com structs + `omitempty` + `SetEscapeHTML(false)`, na ordem das operações;
  erros (linha malformada, op desconhecida, chave ausente) viram resposta `error` sem
  derrubar o programa, ecoando o `id` sempre que ele for legível; testes de ida e volta
  (Unicode, `\n`, `\"`, `""`, valores de vários MB, chaves `0` e `18446744073709551615`).
- **Pessoa B — storage:** `Engine.Verify()`, `storage.VerifyDir(dir)` + `cmdVerify`,
  política de fsync, oracle + teste diferencial, teste de memória com valores grandes,
  ADR-004 (escopo da entrega única) e ADR-005 (fsync).
- **Pessoa C — integração e entrega:** ler a especificação formal JSONL, o workload público
  e o verificador e anotar em `docs/SPEC.md` §12; `run.sh`; binário Linux estático no zip;
  `.gitattributes` (`*.sh text eol=lf`) + `chmod +x run.sh`; `tests/`; README; montar
  relatório e zip.

## Contratos entre as partes

```go
// internal/storage (Pessoa B) — já existe
func Open(dir string, opts Options) (*Engine, error)
func (e *Engine) Put(key uint64, value []byte) error
func (e *Engine) Get(key uint64) ([]byte, bool, error)
func (e *Engine) Delete(key uint64) (bool, error)
func (e *Engine) Close() error

// internal/storage (Pessoa B) — novo
type VerifyReport struct {
    OK               bool
    Records          int
    LiveKeys         int
    ValidBytes       int64
    FileBytes        int64
    TailGarbageBytes int64
    Err              string
}
func (e *Engine) Verify() (VerifyReport, error) // engine já aberto (op verify no JSONL)
func VerifyDir(dir string) (VerifyReport, error) // somente leitura (engine verify)

// internal/protocol (Pessoa A) — novo
func Run(e *storage.Engine, in io.Reader, out io.Writer) error
```

Enquanto o `Verify` real não fica pronto, o protocolo usa um stub que devolve `OK: true`.

## Regras inegociáveis

1. **Proibido** usar DBMS ou storage pronto (SQLite, BoltDB, Badger, Pebble, LevelDB, RocksDB...).
   O formato de disco é nosso. Só biblioteca padrão do Go, salvo decisão registrada em `docs/DECISIONS.md`.
2. **Correção vem antes de desempenho.**
3. **Persistência após encerramento normal é obrigatória:** tudo que foi respondido como `ok`
   precisa estar no disco quando o processo termina, e o segundo workload precisa enxergar o primeiro.
   Nunca limpar ou reinicializar o `--data-dir` no `run.sh` (o `init` já é idempotente).
4. A chave é `uint64` em toda a pilha. **Nunca** deixar o JSON decodificar a chave como `float64`
   (chaves acima de 2^53 perdem precisão).
5. O `internal/storage` não importa `internal/protocol`: o engine não sabe nada de JSON.
6. Os formatos ainda não confirmados pela especificação formal (resposta de `verify`, `delete`
   de chave inexistente, formato de erro) ficam isolados em um único arquivo do protocolo.
7. **Commits sem nenhuma menção ao Claude ou a IA**: sem `Co-Authored-By`, sem trailer, sem
   assinatura. O autor é o integrante que está commitando. O uso de IA é declarado no relatório.

## Convenções

- Go ≥ 1.22. Módulo `github.com/ed2-ufrrj/ed2-engine` (placeholder; pode virar
  `github.com/marioccomp/armazenamento-ed2`).
- Identificadores em inglês; comentários, docs e mensagens de commit em **português**.
- `make check` (gofmt + vet + testes) passando antes de qualquer commit.
- Commits pequenos e descritivos. Teste novo para todo bug corrigido.
- O grupo programa no Windows, mas a correção é em Linux: scripts com LF e testados no WSL.

## Comandos úteis

```bash
make check                          # gofmt, vet e testes
go build -o bin/engine ./cmd/engine
./run.sh --data-dir data --input in.jsonl --output out.jsonl   # quando existir
```

## Cronograma

1. **Qui (3/12) à noite:** alinhamento dos contratos; C lê a especificação formal.
2. **Sex (4/12):** `engine run` com put/get/delete, `engine verify`, `run.sh`.
3. **Sáb (5/12):** op `verify` no JSONL, erros, workloads públicos passando no verificador, testes do grupo.
   **Código completo no sábado à noite.**
4. **Dom (6/12):** correções, ADRs, README, relatório completo.
5. **Seg (7/12):** código congelado às 18h, teste do zip num Linux limpo, envio até 23h59.

## Estado atual

Mantenha esta seção atualizada ao fim de cada sessão de trabalho.

- [x] Núcleo do storage pronto e testado (passos 1–4 da SPEC antiga)
- [x] CLAUDE.md atualizado para a entrega única
- [x] Especificação formal, workload público e verificador no repositório (C, 4/12):
  guia em `docs/guia-submissao-validacao.pdf`, workload em `workloads/public/`, verificador em
  `scripts/check_results.py`; resumo em `docs/SPEC.md` §12. **Workload público: PASS 8/8 e 5/5.**
  - ⚠️ **Erro oficial usa `"message"`, não `"error"`** (o verificador compara o objeto inteiro).
    Correção da A5: em `format.go`, `json:"error,omitempty"` → `json:"message,omitempty"`
    (renomear o campo `Error` para `Message`) e atualizar os testes de `format_test.go`,
    `roundtrip_test.go` e `run_test.go`. Testado numa cópia: com isso, o caso `09-erros` passa
  - Submissão **pelo Moodle**, zip `ED2_2026_2_grupo-XX.zip` com `README.md`, `run.sh`, código,
    `tests/` e `report.pdf` na raiz; **sem binários** (`run.sh` compila). `scripts/package.sh NN` monta
- [ ] `internal/protocol` + `engine run` (A) — na `main` desde 4/12; falta só a A5
  - [x] A1: `format.go` (respostas; hipóteses de formato isoladas aqui), `decode.go`
    (decodificação em duas fases, chave `uint64` sem float64), `verify.go`
    (interface `verifier` + stub; `VerifyReport` local provisório até o da Pessoa B)
  - [x] A2: `run.go` — `protocol.Run` (leitura com `ReadBytes`, aceita `\r\n` e última
    linha sem `\n`, pula linhas em branco, flush em todo caminho de saída; erro de linha ou
    `ErrValueTooLarge` vira resposta `error` e segue, erro de E/S para o `Run` com o número
    da linha). Internamente usa as interfaces `store`/`verifier`, para os testes simularem falhas
  - [x] A3: `engine run` em `cmd/engine/main.go` — abre o input primeiro (input inexistente
    não cria nada), `Open` e, se `ErrNotInitialized`, `Init` + `Open` (nunca apaga dados);
    `os.Create` no output; engine e output sempre fechados, erros juntados com `errors.Join`.
    `--sync`: `always`/`batch` → `SyncAlways` (batch ainda não existe), `none` → `SyncNone`;
    padrão `batch` até a ADR-005. Exit 0 com respostas `error`; ≠0 só em erro fatal
  - [x] A4: `roundtrip_test.go` — put/get pelo `Run` com Unicode, emoji, CJK, controles,
    `\u0000`, `<>&`, U+2028, escrito de três jeitos (Go, ASCII estilo `json.dumps`, UTF-8 cru),
    500 strings aleatórias, valores de 8 MiB e 3 MiB (com reabertura) e ordem dos campos.
    **Decisão:** linha com bytes UTF-8 inválidos e `value` com surrogate `\uD800–\uDFFF` sem par
    viram resposta `error` (nada é gravado), em vez da troca silenciosa por U+FFFD do Go;
    pares de surrogates são aceitos. Detalhes em `decode.go`
  - [x] A6 adiantada: ADR-006 (protocolo) e ADR-007 (UTF-8) em `docs/DECISIONS.md`;
    ADR-004/005 seguem reservadas para a Pessoa B
  - [x] **Merge da `protocolo` na `main` em 4/12** (adiantado para B e C já testarem com o
    `engine run` real). A `protocolo` continua aberta para a A5; novo merge no final
  - [ ] A5 spec formal + Verify real (bloqueada: depende de B e C)
- ⚠️ Medido na A3 (Linux, 50 mil ops): `--sync always` ≈ 15 s, `--sync none` ≈ 0,25 s.
  Fsync por operação pode estourar o tempo do corretor; e hoje o `SyncNone` também pula o
  `Sync()` do `Close`. Decisão da Pessoa B (ADR-005)
- [ ] `Engine.Verify` / `VerifyDir` / `engine verify` (B)
- [x] `run.sh`, `.gitattributes`, `scripts/package.sh` (zip do guia via `git archive`) (C) —
  branch `entrega`. `run.sh` usa `bin/engine-linux-amd64` > `bin/engine` > `go build`, e nunca
  mexe no `--data-dir`. Sempre recompila com `go build` (evita binário desatualizado); sem Go,
  usa `bin/engine` se existir. Cria o `--data-dir` (inclusive pastas intermediárias)
- [x] `tests/` + `tests/run_tests.sh` (C) — 10 casos em `tests/cases/` (etapas no mesmo data-dir),
  o texto do `message` não é comparado. 9/10 passam; o `09-erros` falha até a correção do `message`
- ⚠️ A máquina da Pessoa C tem `core.autocrlf=true`: o `.gitattributes` força LF em tudo.
  Quem clonou antes dele e vê o `gofmt -l` acusar todos os arquivos: é CRLF no working tree;
  `git rm --cached -r . -q && git reset --hard` (sem mudanças locais!) regrava com LF
- Go no WSL da Pessoa C: `~/.local/go` (1.27.4), no PATH via `~/.bashrc`
- [ ] README, ADR-004/005, relatório (todos)
- Obs.: `go test -race` não roda na máquina Windows do grupo (MinGW 32-bit no PATH); rodar no WSL/Linux.
