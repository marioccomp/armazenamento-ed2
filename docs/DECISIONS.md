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
