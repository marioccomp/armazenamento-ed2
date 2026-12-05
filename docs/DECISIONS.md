# Registro de decisões de arquitetura (ADRs)

Formato: contexto → decisão → alternativas → consequências.

---

## ADR-001 — Log append-only + índice hash em memória (Bitcask)

**Contexto.** A E1 exige PUT/GET/DELETE persistentes e recuperação após crash.
Correção vem antes de desempenho.

**Decisão.** Um único `data.log` onde só se escreve no final; PUT e DELETE
(lápide) viram registros; o índice `map[uint64]location` fica em RAM e é
reconstruído percorrendo o log no `Open`.

**Alternativas.** B+ Tree em disco desde a E1 (mais complexa, exige páginas e
atualização in-place com cuidado de atomicidade); LSM Tree completa (prematuro).

**Consequências.** Nunca se sobrescreve dado válido, então um crash só corrompe
o último registro. Escrita sequencial é rápida. Em compensação: o índice inteiro
fica em RAM, o arquivo só cresce (sem compactação) e a recuperação é linear no
tamanho do log. O log evolui para o WAL de uma LSM na E2.

---

## ADR-002 — Formato do registro e validações no `internal/record`

**Contexto.** SPEC §4.3 define o layout (`crc|key|type|vlen|value`, LE, CRC32-C),
mas deixa em aberto o limite de valor e o que fazer com combinações estranhas.

**Decisão.**
- `MaxValueSize = 64 MiB`. Um `vlen` maior é tratado como corrupção, para que
  lixo no fim do arquivo não provoque uma alocação gigante.
- Uma lápide (`type = 2`) com `vlen != 0` é registro **inválido**
  (`ErrTombstoneValue`). Isso só pode acontecer por corrupção, então
  rejeitar torna a detecção mais rígida.
- O tipo, o `vlen` e a lápide são validados **antes** do CRC (`DecodeHeader`),
  para que o leitor nunca tente ler `vlen` bytes de um cabeçalho absurdo.
- A API tem duas etapas (`DecodeHeader` + `Header.Verify`), que servem à
  varredura do arquivo (lê 17 B e depois o valor), além do `Decode` sobre um
  buffer completo.
- `Decode` devolve o `Value` apontando para dentro do buffer, sem cópia. Quem
  guarda o valor precisa copiá-lo.

**Alternativas.** Limite menor (ex.: 16 MiB), que pode recusar um workload
legítimo de valores grandes; ou nenhum limite, o que deixaria um `vlen`
corrompido virar um `make([]byte, 4 GiB)`.

**Consequências.** Valores acima de 64 MiB são recusados no PUT. Se o professor
divulgar um limite diferente, basta trocar a constante. Os testes cobrem a troca
de 1 bit em qualquer posição, todos os prefixos truncados e um fuzz de `Decode`.

---

## ADR-003 — Engine da E1: escrita, falhas de E/S e `init`

**Contexto.** SPEC §4.2, §6 e §7. Passo 3 do checklist, com `--sync always`.

**Decisão.**
- A escrita usa `WriteAt(e.end)` e, em `SyncAlways`, `fsync` antes de
  retornar. O índice e `e.end` só avançam **depois** que a escrita (e o
  fsync) deram certo.
- **Erro de E/S é pegajoso.** Depois de uma falha de `write` ou `fsync`, o
  engine recusa todas as escritas seguintes. Após um fsync falho, o kernel pode
  ter descartado as páginas sujas ("fsyncgate"), e tentar de novo poderia
  confirmar uma operação que não está no disco. A recuperação correta é
  reabrir, e o `Open` então refaz o índice a partir do que está de fato no
  arquivo.
- Um valor maior que `MaxValueSize` **não** é falha de E/S: o `Put` devolve
  `ErrValueTooLarge` sem escrever nada, e o engine continua utilizável.
- `Get` lê com `ReadAt` sob `RLock`, então leituras concorrentes não se bloqueiam.
- `Close` faz `fsync`, exceto em `SyncNone`.
- `init` sobre um `data.log` existente apenas valida o cabeçalho. Se o
  cabeçalho for inválido, `init` falha (exit 1) e não recria nada, o mesmo
  comportamento do `Open`.
- O fsync do diretório no `init` é no-op no Windows (`syncdir_windows.go`):
  lá não dá para fazer `FlushFileBuffers` num diretório aberto com `os.Open`.
  No Linux (Docker, ambiente da entrega) ele é feito.

**Alternativas.** Usar `O_APPEND`, o que impediria reescrever sobre um
`write` parcial. Tentar de novo após um fsync falho, o que é incorreto pelo
motivo acima.

**Consequências.** Uma falha de disco derruba as escritas até reabrir, mas
nunca produz uma confirmação falsa. Não há lock entre processos: dois
`engine run` no mesmo diretório corromperiam o log. Isso fica fora do escopo
da E1.

---

## ADR-004 — Escopo da entrega única

**Contexto.** O enunciado mudou depois que a SPEC foi escrita: as três
entregas viraram uma entrega única (segunda-feira, 7/12), sem Docker, sem
crash recovery obrigatório, sem SCAN e sem benchmarks. VERIFY passou a ser
também uma operação do protocolo JSONL ("verifica a integridade básica dos
arquivos persistentes"). Os datasets podem ser maiores que a RAM. A avaliação
foca em correção e persistência, não em desempenho.

**Decisão.**
- Saem do escopo: `Dockerfile`, `scripts/crashtest.sh`, `scripts/bench.sh` e
  os experimentos do §11, SCAN e índice em memória secundária (antiga E2), e
  compactação do log. (Os stubs `scripts/crashtest.sh`, `scripts/bench.sh`,
  `cmd/gen` e `results/`, do esqueleto antigo, foram removidos em 4/12 para não
  irem no zip; os alvos `crashtest`, `bench` e `docker` saíram do `Makefile`.) Nenhum deles é cobrado, e cada um consumiria o pouco
  tempo que resta sem melhorar a nota em correção.
- A recuperação de crash que já existe (`Open` trunca no primeiro registro
  inválido, ADR-001/003) **foi mantida**: já está pronta e testada, e é o que
  garante que reabrir depois de um encerramento abrupto não devolve respostas
  erradas.
- VERIFY passa a existir em dois lugares com o mesmo relatório:
  `Engine.Verify()` (engine aberto, op `verify` do JSONL) e
  `storage.VerifyDir()` (subcomando `engine verify`). Ver ADR-008.
- Valores nunca ficam em RAM: só o índice `chave → (offset, tamanho)`.

**Alternativas.** Implementar SCAN com um índice ordenado e compactação
"por garantia", o que aumentaria a superfície de bugs às vésperas da entrega.

**Consequências.** O log só cresce (sobrescritas e deletes ocupam espaço até
o fim). A RAM usada é proporcional ao número de chaves distintas vivas
(~dezenas de bytes por chave no `map`), não ao tamanho dos valores: com 200
MiB de valores de 1 MiB, o heap fica em ~2,2 MiB (`TestLargeValuesNotInRAM`).
Um dataset com centenas de milhões de chaves distintas não caberia; isso fica
registrado como limitação.

---

## ADR-005 — Política de fsync: `SyncBatch` (group commit) no `engine run`, com `Sync()` antes das respostas

**Contexto.** Uma resposta `ok` só pode ir para o output quando a operação já
está no disco. `SyncAlways` garante isso com um `fsync` por escrita, mas é
lento. Medição (`go test -run TestThroughput -v ./internal/storage/`, 100 mil
`Put` de 100 B, tempo incluindo o `Close`):

| Modo                          | Windows 10     | ops/s    |
| ----------------------------- | -------------- | -------- |
| `SyncAlways`                  | ~1 min 57 s    | ~850     |
| `SyncBatch` (BatchSize 1024)  | ~180 ms        | ~540 mil |
| `SyncNone` (só referência)    | ~1,0 s         | ~100 mil |

No Linux a Pessoa A mediu o `engine run` inteiro com 50 mil operações:
`--sync always` ≈ 15 s e `--sync none` ≈ 0,25 s. (`SyncNone` fica mais lento
que `SyncBatch` no teste porque faz um `WriteAt` por operação, sem buffer.)

**Decisão.**
- O `engine run` usa **`SyncAlways`** (`--sync always` e `--sync batch` caem
  nele). O guia da disciplina avalia correção e persistência, não tempo, e
  não define limite de tempo por workload.
- O storage oferece **`SyncBatch`** (group commit), testado mas ainda não
  usado pelo `engine run`:
  - as escritas vão para um `bufio.Writer` de 1 MiB; a cada `BatchSize`
    escritas (padrão 1024), em `Engine.Sync()` e em `Close`, o engine faz
    flush + `fsync`;
  - um `Put`/`Delete` que retorna `nil` **não está necessariamente
    durável**: quem confirma operações para fora precisa chamar `Sync()`
    antes;
  - um `Get` de valor que ainda está no buffer faz flush (sem `fsync`) e lê
    com `ReadAt`, como qualquer outro `Get`; só nesse caso troca o `RLock`
    pelo `Lock`. `Verify` também faz flush antes de ler;
  - valores maiores que o buffer vão direto para o arquivo, então o buffer
    nunca segura valores grandes em RAM;
  - o erro de E/S continua pegajoso (ADR-003).
- `Options{}` continua `SyncAlways`.

**Por que o `run` não usa o `SyncBatch` ainda.** O `protocol.Run` escreve as
respostas num `bufio.Writer` de 64 KiB, que descarrega no arquivo sozinho
quando enche, sem chamar `Sync()`. Com `SyncBatch`, respostas `ok` poderiam
chegar ao output antes do `fsync` das operações. Para ligar o lote basta o
protocolo fazer `Sync()` antes de cada escrita no arquivo de output (por
exemplo, um `io.Writer` entre o `bufio.Writer` e o arquivo que chama
`e.Sync()` antes de repassar os bytes) e o `parseSyncMode` mapear `batch`
para `SyncBatch`. Essa mudança é no código da Pessoa A e fica a critério
dela.

**Alternativas.** Ligar o `SyncBatch` sem mexer no protocolo (viola a
regra 3); usar `SyncNone` com `fsync` só no `Close` (garante a persistência
após encerramento normal, mas não a ordem resposta × disco); fsync por
tempo (exigiria uma goroutine e tornaria o ponto de durabilidade não
determinístico).

**Consequências.** O `engine run` é correto e simples, mas faz ~850 ops/s no
Windows e ~3 mil ops/s no Linux medido. Um workload oculto com milhões de
escritas levaria minutos. Se isso virar problema, a troca descrita acima é
local e o `SyncBatch` já está testado (mesmos testes de put/get/delete/
reabrir/verify, teste diferencial e teste de valores grandes).

**Atualização (4/12, Pessoa A): o `engine run` passou a usar `SyncBatch`.**
Feita a troca descrita acima. O `protocol.Run` escreve as respostas por um
`syncWriter`, entre o `bufio.Writer` de 64 KiB e o arquivo de output, que
chama `Engine.Sync()` antes de repassar qualquer byte; se o `Sync` falhar,
nada é escrito e o `Run` para com erro. Como o buffer só descarrega quando
enche ou no fim, o custo é um `fsync` a cada ~64 KiB de respostas (e a cada
`--batch-size` escritas, no storage), não um por operação. `parseSyncMode`
mapeia `batch` (o padrão) para `SyncBatch` e repassa o `--batch-size`;
`always` continua disponível. Medido no Linux, 49 mil operações (60% put,
25% get, 13% delete) pelo `engine run`: `always` ≈ 6,3 s, `batch` ≈ 0,27 s,
com saída e `data.log` idênticos byte a byte. Teste novo
(`TestRunSyncBatchAnswersOnlyAfterSync`): com um lote enorme, para o engine
nunca fazer `fsync` sozinho, cada escrita no output confere por fora
(`VerifyDir`) que os puts já respondidos estão no `data.log`; sem o
`syncWriter`, 2.563 respostas chegariam ao output com 0 registros no arquivo.

---

## ADR-006 — Protocolo JSONL: leitura, decodificação e erros por linha

> Numeração: ADR-004 e ADR-005 ficam reservadas para a Pessoa B (escopo da entrega
> única e fsync).

**Contexto.** 40% da nota vem de PUT/GET/DELETE corretos pelo JSONL. A entrada
pode ter linhas enormes (valores de vários MB), chaves até 2^64−1, linhas
malformadas no meio do workload e `id` de tipo inesperado. O formato exato de
algumas respostas (erro, `delete` de inexistente, `verify`) ainda não foi
confirmado pela especificação formal.

**Decisão.**
- **Leitura** com `bufio.Reader` + `ReadBytes('\n')`, que não tem limite de
  tamanho de linha (o `bufio.Scanner` padrão para em 64 KiB). Aceita `\r\n`, a
  última linha sem `\n` e ignora linhas só com espaço em branco.
- **Decodificação em duas fases**: primeiro só o `id` (cru, `json.RawMessage`);
  depois `op`, `key` e `value`, também crus e validados à mão. Assim um erro em
  qualquer campo já sai com o `id` da linha, e as mensagens são nossas, não as
  do `encoding/json`.
- **Chave** convertida com `strconv.ParseUint` direto sobre o texto do JSON:
  nunca passa por `float64`. Negativa, fracionária, com expoente, string ou acima
  de 2^64−1 → erro.
- **`id` ecoado exatamente como veio** (número grande, string). Quando é
  ilegível (JSON inválido, linha que não é objeto, `id` ausente), sai `"id":null`.
- **Dois tipos de erro.** Erro da linha (JSON inválido, op desconhecida, campo
  ausente, chave inválida, valor acima de 64 MiB) vira resposta `error` e o
  workload segue, sem alterar o estado. Erro de E/S (engine, leitura do input,
  escrita do output) interrompe o `Run`, que antes descarrega as respostas já
  geradas; a CLI sai com código 1.
- **Saída** com structs na ordem `id, status, value, message`, `omitempty`,
  `value *string` (o `""` precisa aparecer no get) e `SetEscapeHTML(false)`,
  sobre um `bufio.Writer` com `Flush` em todo caminho de saída.
- Todas as escolhas de formato ficam em `internal/protocol/format.go`. O guia da
  disciplina confirmou o erro como `{"id":N,"status":"error","message":"..."}`
  (SPEC §12); `delete` de chave inexistente (`not_found`) e `id` ilegível (`null`)
  continuam sendo escolhas nossas.
- **`engine run`** abre o input primeiro (input inexistente não cria nada), faz
  `Open` e, se o diretório não estiver inicializado, `Init` + `Open` (nunca
  apaga dados), e sempre fecha engine e output, juntando os erros. Exit 0 mesmo
  com respostas `error`.

**Alternativas.** `bufio.Scanner` com buffer grande (exige escolher um teto);
decodificar numa struct com `Key uint64` (mensagens de erro do `encoding/json`
e perda do `id` quando outro campo falha); `map[string]any` na saída (ordem
aleatória e mais lento); derrubar o programa na primeira linha ruim.

**Consequências.** Uma linha ruim custa só a própria resposta. O `id` raramente
se perde. Cada valor é copiado algumas vezes na decodificação (linha, campo cru,
string, bytes), então o pico de memória por linha é de algumas vezes o tamanho
do valor — aceitável com o limite de 64 MiB. Trocar um formato de resposta
quando a especificação chegar é mudança em um arquivo só.

---

## ADR-007 — UTF-8 inválido e surrogates sem par no protocolo

**Contexto.** O `value` é guardado como os bytes UTF-8 da string recebida,
exatamente como recebidos (SPEC §4.3), e o get precisa devolver o mesmo valor.
O `encoding/json` do Go aceita bytes que não são UTF-8 válido e escapes de
surrogate UTF-16 sem par (`\ud800` sozinho), trocando o trecho por U+FFFD sem
avisar. Resultado: o put respondia `ok` e o get devolvia outro valor. Achamos
também que um `id` com bytes inválidos era ecoado cru, deixando a saída inválida.

**Decisão.**
- Linha com qualquer byte que não seja UTF-8 válido → resposta `error`
  ("linha contém bytes que não são UTF-8 válido"). JSON precisa ser UTF-8
  (RFC 8259 §8.1). O `id` é ecoado se ele próprio for UTF-8 válido; senão, `null`.
- `value` com surrogate `\uD800–\uDFFF` sem par → resposta `error` citando o
  escape. Esse texto não tem representação em UTF-8.
- Em ambos os casos nada é gravado e o workload segue. Pares válidos
  (`\ud83d\ude00`, como o `json.dumps` do Python escreve emojis) são aceitos.

**Alternativas.** Aceitar e trocar por U+FFFD (padrão do Go): o put não falha,
mas o valor muda em silêncio. Guardar em WTF-8 e escrever a saída com um
codificador próprio, para devolver até surrogates isolados: fiel em todos os
casos, porém mais código para um caso raro.

**Consequências.** Nunca respondemos `ok` para um valor que não conseguimos
devolver igual. Se o verificador esperar `ok` para surrogates isolados, a troca
é localizada em `decode.go`. Coberto por testes de tabela e por testes de ida e
volta com 21 valores difíceis escritos de três formas e 500 strings aleatórias.

---

## ADR-008 — VERIFY

**Contexto.** O enunciado pede uma operação que "verifica a integridade
básica dos arquivos persistentes", tanto no protocolo quanto em
`engine verify`.

**Decisão.** Um mesmo `VerifyReport` (`ok`, `records`, `live_keys`,
`valid_bytes`, `file_bytes`, `tail_garbage_bytes`, `error`) com duas entradas:
- `VerifyDir(dir)` abre `data.log` com `os.Open` (somente leitura) e confere:
  1. o cabeçalho do arquivo (magic, versão, CRC);
  2. registro a registro, com o mesmo `scanLog` da recuperação: cabeçalho
     completo, `type` válido, `vlen <= MaxValueSize`, lápide sem valor, valor
     completo e CRC32-C;
  3. que a varredura termina exatamente no fim do arquivo (sem lixo no fim).
- `Engine.Verify()` faz o mesmo sobre o arquivo do engine aberto (até
  `e.end`) e ainda confere o índice em memória contra o log: o fim válido é
  `e.end`, o número de chaves vivas é `len(index)` e cada chave do índice
  aponta para o offset e o tamanho do último PUT dela no log.
- **`Engine.Verify()` é incremental depois da primeira chamada.** A primeira
  op `verify` de um processo percorre o log inteiro. Um resultado OK guarda
  até onde o log foi conferido, quantos registros havia e as chaves vivas
  segundo o log; as chamadas seguintes leem só o trecho escrito desde então
  (com a mesma checagem de CRC e tamanhos por registro), conferem o
  cabeçalho, o lixo no fim e a contagem de chaves, e comparam com o índice só
  as chaves que o trecho novo tocou. Isso vale porque o log é append-only e o
  engine nunca reescreve bytes já gravados. Qualquer resultado que não seja
  OK, ou um arquivo menor que o já conferido, descarta esse estado e a
  chamada seguinte volta a ser completa. O `VerifyDir` é sempre completo.
- **Corrupção encontrada no `Open` não é truncada.** Só um registro que
  termina depois do fim do arquivo (o que um crash deixa) é truncado. CRC
  divergente, tipo ou tamanho inválido deixam o engine em modo corrompido:
  nada é escrito, `Put`/`Get`/`Delete` devolvem `ErrCorrupted`, o protocolo
  responde `error` com o motivo para essas ops e para o `verify`, e o
  `Verify` lê até o fim do arquivo para relatar o registro inválido. Antes,
  o `Open` truncava em qualquer caso: com um byte trocado no meio do log, o
  `run` apagava registros válidos, o `verify` respondia `ok` e o `get`
  devolvia o valor antigo (achado da Pessoa C). Recusar responder é pior
  para a disponibilidade, mas nunca dá resposta errada.
- Corrupção vai em `ok = false` + `error`. O `error` de retorno do Go só
  existe para falha de E/S (ou `ErrNotInitialized`/`ErrClosed`).
- **Somente leitura:** nunca trunca nem escreve. A única ação em `Verify` é o
  flush do buffer de `SyncBatch` (ADR-005), que não muda o estado lógico.
- `engine verify` imprime o relatório indentado no stdout; exit 0 se
  `ok`, 1 caso contrário.

**Alternativas.** Reaproveitar o `Open` (que trunca o lixo, então não serve
para verificar); comparar valores além de offsets (exigiria ler todos os
valores de novo, sem ganho de detecção, já que o CRC cobre o valor); reler o
log inteiro em toda op `verify`, que foi a primeira versão: num log de 28 MB,
626 ops `verify` somavam ~6 s de um workload de ~9 s.

**Consequências / o que não detecta.**
- Um registro válido apagado inteiro, ou o arquivo truncado exatamente num
  limite de registro: o log continua bem formado e o VERIFY dá `ok`. Não há
  contagem nem checksum global do arquivo.
- Registros válidos depois do primeiro inválido não são examinados (a
  varredura para no primeiro problema, como a recuperação).
- Um arquivo cortado no meio de um registro, ou um bit trocado no `vlen` do
  último registro que o faça passar do fim do arquivo, é indistinguível de
  uma escrita interrompida por crash: o `Open` trunca esse último registro.
- Um bit flip que por acaso mantenha o CRC32-C válido (probabilidade ~2⁻³²
  por registro corrompido).
- Depois da primeira op `verify` de um processo, um byte já conferido que
  mude no disco por fora do engine (bit flip, outro processo) só é visto na
  próxima verificação completa: a do processo seguinte, ou o `engine verify`.
- A primeira chamada custa o tamanho do log e as seguintes o tamanho do que
  foi escrito desde a anterior. O estado guardado duplica o índice em RAM
  (só chave e offset), e só depois do primeiro `verify`. `Engine.Verify`
  segura o lock exclusivo enquanto roda.
