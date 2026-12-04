package storage

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
)

// withTestOpts troca as opções de openTemp/mustOpen durante o teste.
// Os testes que usam isso não podem rodar em paralelo.
func withTestOpts(t *testing.T, opts Options) {
	t.Helper()
	old := testOpts
	testOpts = opts
	t.Cleanup(func() { testOpts = old })
}

// Os testes de put/get/delete/reabrir do storage_test.go, de novo em
// SyncBatch. BatchSize pequeno para alternar entre valores no buffer e
// valores já descarregados.
func TestSuiteSyncBatch(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"PutGetDelete", TestPutGetDelete},
		{"DeleteMissingWritesNothing", TestDeleteMissingWritesNothing},
		{"EdgeKeysAndValues", TestEdgeKeysAndValues},
		{"ReopenPreservesState", TestReopenPreservesState},
		{"RecoveryTruncatesTail", TestRecoveryTruncatesTail},
		{"ValueTooLargeIsNotFatal", TestValueTooLargeIsNotFatal},
		{"GetReturnsCopy", TestGetReturnsCopy},
		{"PutDoesNotRetainCallerSlice", TestPutDoesNotRetainCallerSlice},
		{"UseAfterClose", TestUseAfterClose},
		{"EngineVerify", TestEngineVerify},
	}
	for _, batch := range []int{1, 3, DefaultBatchSize} {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("batch=%d/%s", batch, tt.name), func(t *testing.T) {
				withTestOpts(t, Options{Sync: SyncBatch, BatchSize: batch})
				tt.fn(t)
			})
		}
	}
}

// Get de um valor que ainda está no buffer de escrita devolve o valor.
func TestBatchGetFromBuffer(t *testing.T) {
	withTestOpts(t, Options{Sync: SyncBatch, BatchSize: 1000})
	e, dir := openTemp(t)
	if err := e.Put(1, []byte("um")); err != nil {
		t.Fatal(err)
	}
	if err := e.Put(2, []byte{}); err != nil { // valor vazio no buffer
		t.Fatal(err)
	}
	if got := fileSize(t, dir); got != fileHeaderSize {
		t.Fatalf("nada deveria ter ido ao arquivo ainda: %d bytes", got)
	}
	mustGet(t, e, 1, []byte("um"))
	mustGet(t, e, 2, []byte{})
	if got := fileSize(t, dir); got == fileHeaderSize {
		t.Fatal("Get de valor no buffer deveria ter feito flush")
	}

	// sobrescrita e delete ainda no buffer
	if err := e.Put(1, []byte("um de novo")); err != nil {
		t.Fatal(err)
	}
	mustGet(t, e, 1, []byte("um de novo"))
	if _, err := e.Delete(1); err != nil {
		t.Fatal(err)
	}
	mustGet(t, e, 1, nil)
}

// A cada BatchSize escritas há flush + fsync sem chamada explícita.
func TestBatchAutoSync(t *testing.T) {
	withTestOpts(t, Options{Sync: SyncBatch, BatchSize: 3})
	e, dir := openTemp(t)
	for k := uint64(0); k < 2; k++ {
		if err := e.Put(k, []byte("v")); err != nil {
			t.Fatal(err)
		}
	}
	if got := fileSize(t, dir); got != fileHeaderSize {
		t.Fatalf("2 de 3 escritas: arquivo deveria estar vazio, tem %d bytes", got)
	}
	if err := e.Put(2, []byte("v")); err != nil {
		t.Fatal(err)
	}
	if e.unsynced != 0 {
		t.Fatalf("unsynced = %d após completar o lote", e.unsynced)
	}
	r := mustVerifyDir(t, dir) // outro leitor enxerga o lote inteiro
	if !r.OK || r.LiveKeys != 3 {
		t.Fatalf("VerifyDir após o lote = %+v", r)
	}
}

// Sync torna as escritas visíveis no arquivo (e duráveis) sem fechar.
func TestBatchSync(t *testing.T) {
	withTestOpts(t, Options{Sync: SyncBatch, BatchSize: 1000})
	e, dir := openTemp(t)
	for k := uint64(0); k < 10; k++ {
		if err := e.Put(k, []byte(fmt.Sprint(k))); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Sync(); err != nil {
		t.Fatal(err)
	}
	if e.unsynced != 0 {
		t.Fatalf("unsynced = %d após Sync", e.unsynced)
	}
	if r := mustVerifyDir(t, dir); !r.OK || r.Records != 10 || r.FileBytes != e.end {
		t.Fatalf("VerifyDir após Sync = %+v (end %d)", r, e.end)
	}
	if err := e.Sync(); err != nil { // nada pendente
		t.Fatal(err)
	}
	e.Close()
	if err := e.Sync(); !errors.Is(err, ErrClosed) {
		t.Fatalf("Sync após Close = %v, esperado ErrClosed", err)
	}
}

// Sync nos outros modos não falha (SyncAlways já está durável).
func TestSyncOtherModes(t *testing.T) {
	for _, mode := range []SyncMode{SyncAlways, SyncNone} {
		withTestOpts(t, Options{Sync: mode})
		e, _ := openTemp(t)
		if err := e.Put(1, []byte("x")); err != nil {
			t.Fatal(err)
		}
		if err := e.Sync(); err != nil {
			t.Fatalf("modo %d: Sync = %v", mode, err)
		}
	}
}

// Valores maiores que o buffer de escrita vão direto para o arquivo e
// continuam corretos misturados com valores pequenos no buffer.
func TestBatchValuesLargerThanBuffer(t *testing.T) {
	withTestOpts(t, Options{Sync: SyncBatch, BatchSize: 1000})
	e, dir := openTemp(t)
	big := bytes.Repeat([]byte("0123456789"), writeBufferSize/10*3)
	values := map[uint64][]byte{1: []byte("pequeno"), 2: big, 3: []byte("outro"), 4: big[:writeBufferSize-5]}
	for k := uint64(1); k <= 4; k++ {
		if err := e.Put(k, values[k]); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range values {
		mustGet(t, e, k, v)
	}
	e.Close()
	e2 := mustOpen(t, dir)
	for k, v := range values {
		mustGet(t, e2, k, v)
	}
}

// Erro de E/S no flush/fsync é pegajoso também em SyncBatch (ADR-003).
func TestBatchIOErrorIsSticky(t *testing.T) {
	withTestOpts(t, Options{Sync: SyncBatch, BatchSize: 1000})
	e, _ := openTemp(t)
	if err := e.Put(1, []byte("x")); err != nil {
		t.Fatal(err)
	}
	e.f.Close() // simula a falha do disco: toda E/S seguinte falha
	if err := e.Sync(); err == nil {
		t.Fatal("Sync deveria falhar")
	}
	if err := e.Put(2, []byte("y")); err == nil {
		t.Fatal("Put após falha de E/S deveria ser recusado")
	}
	if _, _, err := e.Get(1); err == nil {
		t.Fatal("Get de valor que não chegou ao disco deveria falhar")
	}
	if err := e.Sync(); err == nil {
		t.Fatal("Sync deveria continuar falhando")
	}
}
