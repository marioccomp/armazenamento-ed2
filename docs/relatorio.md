---
title: "ED2 Engine — storage engine chave-valor persistente"
subtitle: "Estrutura de Dados II · UFRRJ · 2026.2 · Adaptive Storage Engine Challenge"
author: "Mario Pereira de Carvalho Junior · Matheus Constantino · Fernando William"
date: "Dezembro de 2026"
lang: pt-BR
---

# 1. Arquitetura

O engine guarda chaves `uint64` e valores string em um **log estruturado *append-only*
com índice hash em memória**, no modelo Bitcask (ADR-001). Todo PUT e todo DELETE viram
um registro acrescentado no fim do arquivo `data.log`; nada é sobrescrito. Na RAM fica só
o índice `chave → (offset, tamanho)`, e os valores ficam no disco: um GET consulta o
índice e lê o valor com uma única leitura posicionada. Ao abrir, o engine percorre o log e
reconstrói o índice.

Escolhemos esse desenho porque é o mais simples que garante atomicidade por registro (um
dado válido nunca é sobrescrito), faz só escrita sequencial e torna a recuperação uma
releitura do log. As alternativas consideradas, uma B+ Tree em disco e uma LSM Tree,
exigiriam atualização em páginas ou compactação em níveis, sem ganho em correção para
este escopo.

O código é Go 1.22+, só com a biblioteca padrão, dividido em pacotes com fronteiras
claras: `internal/record` (codificação e CRC de um registro), `internal/storage` (o
engine), `internal/protocol` (o JSON Lines) e `cmd/engine` (a CLI chamada pelo `run.sh`).
O storage não conhece JSON; o protocolo só conversa com ele por `Put`, `Get`, `Delete`,
`Verify` e `Sync`.

# 2. Formato dos arquivos

O diretório de dados tem um único arquivo, `data.log`, com inteiros em little-endian.

**Cabeçalho do arquivo (16 B):** `magic = "ED2KVLOG"` (8 B), `version = 1` (4 B) e o
CRC32-C dos 12 bytes anteriores (4 B). O `init` grava o cabeçalho num arquivo temporário,
faz `fsync`, renomeia para `data.log` e faz `fsync` do diretório: o arquivo existe
completo ou não existe.

**Registro (17 B + valor):** `crc u32 | key u64 | type u8 | vlen u32 | value[vlen]`. O
`crc` é o CRC32-C (Castagnoli) de `key‖type‖vlen‖value`; `type` é 1 (PUT) ou 2 (DELETE,
uma lápide com `vlen = 0`); o valor são os bytes UTF-8 recebidos, até 64 MiB, e `""` é
válido. O CRC32-C tem instrução de hardware em x86 e ARM, e o Go a usa automaticamente;
detecta qualquer erro em rajada de até 32 bits.

# 3. Estratégia de persistência

**Durabilidade (ADR-005).** Por padrão o engine usa *group commit*: as escritas vão para
um buffer e recebem `fsync` em lote. Para nunca confirmar uma operação que ainda não está
no disco, o protocolo escreve as respostas por um escritor que chama `Engine.Sync()`
antes de repassar qualquer byte ao arquivo de saída; se o `Sync` falhar, nada é escrito e
a execução para com erro. O `Close` faz o `fsync` final. Assim, tudo que foi respondido
como `ok` está no disco, e a segunda execução sobre o mesmo diretório enxerga a primeira.
Com `fsync` a cada escrita (`--sync always`), 49 mil operações levavam ~6,3 s; com o lote,
~0,27 s, com saída e `data.log` idênticos byte a byte.

**Recuperação (SPEC §7).** Ao abrir, o log é lido registro a registro. Um registro
incompleto no fim do arquivo, que é o que uma escrita interrompida deixa, é descartado.
Qualquer outro registro inválido (CRC divergente, tipo ou tamanho inválido) é tratado
como corrupção: nada é apagado e o engine abre em **modo corrompido**, em que `put`,
`get`, `delete` e `verify` respondem erro com o offset e o motivo. Uma primeira versão
truncava em qualquer caso e, com um byte trocado no meio do log, apagava registros
válidos e devolvia valores antigos sem erro; o teste que mostrou isso virou caso de teste.

**VERIFY (ADR-008).** Confere o cabeçalho, o tamanho, o tipo e o CRC de cada registro, a
ausência de lixo no fim e, com o engine aberto, se cada chave do índice aponta para o
último PUT dela no log. Nunca modifica nada. Pelo protocolo, responde
`{"id": N, "status": "ok"}` ou um erro com o motivo; pela CLI (`engine verify`), imprime
o relatório e sai com 0 ou 1. Como o log é *append-only*, depois do primeiro `verify` com
sucesso os seguintes conferem só o trecho escrito desde então.

**Protocolo e erros (ADR-006, ADR-007).** O JSONL é lido com `ReadBytes('\n')`, sem
limite de tamanho de linha. Cada linha é decodificada em duas fases: primeiro só o `id`,
depois o resto, para que qualquer erro ainda responda com o `id` da linha. A chave é
convertida direto do texto para `uint64`, sem passar por `float64`, que só representa
inteiros exatos até $2^{53}$. Uma linha com problema (JSON inválido, operação
desconhecida, campo ausente, chave fora de $[0, 2^{64}-1]$, valor acima de 64 MiB) recebe
`{"id": ..., "status": "error", "message": "..."}` e o processamento continua; só erros de
E/S interrompem a execução. Linhas com bytes que não são UTF-8 válido e valores com
surrogate UTF-16 sem par são recusados com erro: a biblioteca padrão os aceitaria
trocando o trecho por U+FFFD, e o GET devolveria um valor diferente do gravado.

# 4. Testes

- **Unitários e de integração** (`go test ./...`, também com `-race`): registro e CRC
  (todo bit trocado é detectado), recuperação com corrupção e escrita interrompida,
  VERIFY, falhas de E/S simuladas, protocolo (chaves $0$ e $2^{64}-1$, erros no meio do
  workload, ida e volta de 21 valores difíceis — Unicode, emoji, controles, `\u0000`,
  `<&>` — escritos de três formas, 500 strings aleatórias, valores de 8 MiB) e a ordem
  entre `Sync` e respostas.
- **Teste diferencial** do storage contra um modelo em memória (`internal/oracle`), com
  reaberturas no meio, e um teste com 200 MiB de valores mantendo o heap em ~2 MiB.
- **Ponta a ponta** (`tests/run_tests.sh`): 10 casos pelo `run.sh`, com etapas em
  processos separados no mesmo diretório (inserção, sobrescrita, remoção, reinserção,
  persistência em 3 execuções, `verify`, erros, chaves extremas, valor de 100 mil bytes).
- **Validação pública** da disciplina: `persistence-setup` (8/8) e `persistence-restart`
  (5/5), PASS no `check_results.py`.

# 5. Resultados de dois workloads simples

Gerados e conferidos por `scripts/workloads_relatorio.py`: cada workload roda em um
processo e, em seguida, um **segundo processo** no mesmo diretório lê todas as chaves
vivas e faz um `verify`. Todas as respostas foram comparadas com um modelo em Python.
Medido em Linux amd64 (2 vCPUs), Go 1.24, modo padrão (`--sync batch`); a memória é o
pico de RSS do processo do engine.

| Workload | Processo | Operações | Tempo | Pico de RSS | `data.log` | Erradas |
|--------|-------------|----------:|-------:|------------:|----------:|--------:|
| W1 | 1º, escrita | 50 000 | 0,35 s | 13 MiB | 4,7 MB | 0 |
| W1 | 2º, leitura | 4 128 | 0,05 s | 13 MiB | 4,7 MB | 0 |
| W2 | 1º, escrita | 81 | 2,97 s | 29 MiB | 163 MB | 0 |
| W2 | 2º, leitura | 17 | 0,37 s | 41 MiB | 163 MB | 0 |

**W1 (misto):** 60% put, 25% get, 13% delete e 2% verify sobre 5 000 chaves (inclusive
$0$ e $2^{64}-1$), valores de 0 a 200 caracteres com acentos, CJK, emoji, aspas, barras,
quebras de linha e `<&>`. **W2 (valores grandes):** 64 puts de 1 a 4 MiB sobre 16 chaves,
cada uma sobrescrita 4 vezes, seguidos de gets de todas as chaves e um `verify`.

Os dois mostram o comportamento esperado do desenho: a memória não acompanha o volume de
dados (41 MiB com 163 MB no disco), porque só o índice fica na RAM, e o log guarda todas
as versões (no W2 ele tem o tamanho de todos os puts, embora só 16 valores estejam vivos).

# 6. Limitações

- **Índice inteiro em RAM:** uma entrada por chave viva; com muitas chaves distintas sob
  pouca memória, estoura antes do disco. Um índice em disco resolveria.
- **Sem compactação:** o log só cresce, como o W2 mostra; versões antigas e lápides
  continuam ocupando espaço.
- **Recuperação linear:** abrir relê o log inteiro; um *hint file* reduziria esse tempo.
- **Sem lock entre processos:** duas execuções simultâneas no mesmo diretório
  corromperiam o log.
- **Corrupção bloqueia o diretório:** o engine prefere recusar operações a arriscar uma
  resposta errada, e não há reparo automático.
- **O VERIFY não detecta tudo:** um registro inteiro removido, ou o arquivo cortado
  exatamente entre dois registros, continuam parecendo válidos.

# 7. Contribuição de cada integrante

- **Mario Pereira de Carvalho Junior — protocolo e execução.** `internal/protocol`
  (leitura, decodificação em duas fases, validações, respostas e tratamento de erros,
  decisão sobre UTF-8), `engine run`, ligação do *group commit* com as respostas, testes
  de ida e volta e ADRs 006 e 007.
- **Matheus Constantino — storage.** Engine (`Init`, `Open` com recuperação, `Put`,
  `Get`, `Delete`), VERIFY completo e incremental, modo corrompido, política de `fsync`,
  oracle e teste diferencial, teste de valores grandes e ADRs 004, 005 e 008.
- **Fernando William — integração e entrega.** Leitura do guia e do verificador oficiais
  (que levou à correção do campo `message`), `run.sh`, os 10 casos de `tests/`, o teste
  que revelou o problema de corrupção, `.gitattributes` e o empacotamento do zip.

# 8. Uso de IA generativa

O grupo usou o Claude (Anthropic), pelo Claude Code, como assistente durante todo o
trabalho: para planejar as etapas, escrever e revisar código e testes, investigar
problemas e redigir a documentação, inclusive este relatório e o README. As decisões de
projeto foram discutidas pelo grupo e registradas nas ADRs; todo código entrou no
repositório depois de revisado pelos integrantes e de passar em `make check`, nos testes
do grupo e na validação pública. Cada integrante é responsável por explicar a própria
parte na apresentação.
