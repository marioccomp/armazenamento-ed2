package protocol

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ed2-ufrrj/ed2-engine/internal/storage"
)

// Testes do syncWriter: com SyncBatch, um put retorna antes do fsync, então
// nenhuma resposta pode chegar ao output antes de Engine.Sync (ADR-005).

// eventLog registra a ordem das chamadas de Sync e Write.
type eventLog struct {
	events  []string
	syncErr error
}

func (l *eventLog) Sync() error {
	l.events = append(l.events, "sync")
	return l.syncErr
}

func (l *eventLog) Write(p []byte) (int, error) {
	l.events = append(l.events, fmt.Sprintf("write %d", len(p)))
	return len(p), nil
}

func TestSyncWriterSyncsBeforeEachWrite(t *testing.T) {
	l := &eventLog{}
	sw := &syncWriter{s: l, w: l}
	for _, p := range []string{"abc", "de"} {
		if n, err := sw.Write([]byte(p)); err != nil || n != len(p) {
			t.Fatalf("Write(%q) = %d, %v", p, n, err)
		}
	}
	want := "sync,write 3,sync,write 2"
	if got := strings.Join(l.events, ","); got != want {
		t.Errorf("ordem = %s, esperado %s", got, want)
	}
}

// Se o Sync falha, nada é escrito: responder "ok" sem a operação no disco
// violaria a regra de persistência.
func TestSyncWriterSyncErrorWritesNothing(t *testing.T) {
	syncErr := errors.New("disco cheio")
	l := &eventLog{syncErr: syncErr}
	sw := &syncWriter{s: l, w: l}
	n, err := sw.Write([]byte("abc"))
	if n != 0 || !errors.Is(err, syncErr) {
		t.Fatalf("Write = %d, %v; esperado 0 e o erro do Sync", n, err)
	}
	if got := strings.Join(l.events, ","); got != "sync" {
		t.Errorf("eventos = %s, esperado só o sync", got)
	}
}

// durabilityProbe é o arquivo de output de um teste com engine real. A cada
// Write, ele lê o data.log por fora (VerifyDir, só leitura) e confere que
// todos os puts já respondidos estão no arquivo, não só no buffer do SyncBatch.
type durabilityProbe struct {
	t       *testing.T
	dir     string
	buf     bytes.Buffer
	answers int // respostas já entregues ao output (contando as deste Write)
	writes  int
}

func (p *durabilityProbe) Write(b []byte) (int, error) {
	p.answers += bytes.Count(b, []byte("\n"))
	p.writes++
	r, err := storage.VerifyDir(p.dir)
	if err != nil {
		p.t.Fatalf("VerifyDir: %v", err)
	}
	if r.Records < p.answers {
		p.t.Errorf("write %d: %d respostas no output, mas só %d registros no data.log", p.writes, p.answers, r.Records)
	}
	return p.buf.Write(b)
}

// Com SyncBatch e um lote enorme (o engine nunca faria fsync sozinho), as
// respostas só chegam ao output depois de os puts estarem no arquivo. Sem o
// syncWriter, os puts ficariam no buffer de 1 MiB até o Close.
func TestRunSyncBatchAnswersOnlyAfterSync(t *testing.T) {
	dir := t.TempDir()
	if err := storage.Init(dir); err != nil {
		t.Fatalf("Init: %v", err)
	}
	e, err := storage.Open(dir, storage.Options{Sync: storage.SyncBatch, BatchSize: 1 << 30})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer e.Close()

	// 6000 respostas de ~22 bytes passam de 64 KiB: o buffer de saída
	// descarrega no meio do workload e de novo no fim.
	const n = 6000
	var in strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&in, `{"id":%d,"op":"put","key":%d,"value":"v%d"}`+"\n", i, i, i)
	}
	probe := &durabilityProbe{t: t, dir: dir}
	if err := Run(e, strings.NewReader(in.String()), probe); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if probe.writes < 2 {
		t.Fatalf("output recebeu %d writes; o teste precisa de pelo menos 2 (meio e fim)", probe.writes)
	}
	if probe.answers != n {
		t.Fatalf("%d respostas, esperado %d", probe.answers, n)
	}
}
