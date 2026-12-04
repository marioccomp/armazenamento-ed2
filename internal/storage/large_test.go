package storage

import (
	"bytes"
	"math/rand"
	"runtime"
	"testing"
	"time"
)

// TestLargeValuesNotInRAM grava ~200 MB em valores de 1 MiB, reabre, lê tudo
// de volta e confere que o heap fica bem abaixo do tamanho dos dados: só o
// índice chave → offset fica em memória, nunca os valores. Pulado com -short.
func TestLargeValuesNotInRAM(t *testing.T) {
	if testing.Short() {
		t.Skip("grava ~200 MB; pulado com -short")
	}
	const (
		n         = 200
		valueSize = 1 << 20
		total     = n * valueSize
	)
	// valor da chave k gerado de forma determinística, para conferir sem
	// guardar os 200 MB em memória
	gen := func(k uint64, buf []byte) []byte {
		rand.New(rand.NewSource(int64(k))).Read(buf)
		return buf
	}
	withTestOpts(t, Options{Sync: SyncBatch, BatchSize: 16})
	e, dir := openTemp(t)
	val := make([]byte, valueSize)

	start := time.Now()
	for k := uint64(0); k < n; k++ {
		if err := e.Put(k, gen(k, val)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("escrita: %d valores de %d B (%d MiB) em %v", n, valueSize, total>>20, time.Since(start).Round(time.Millisecond))
	if got := fileSize(t, dir); got < total {
		t.Fatalf("log com %d bytes, esperado ao menos %d", got, total)
	}

	start = time.Now()
	e = mustOpen(t, dir)
	t.Logf("reabertura (recuperação percorrendo o log): %v", time.Since(start).Round(time.Millisecond))
	heapAfterOpen := heapInUse()

	start = time.Now()
	want := make([]byte, valueSize)
	for k := uint64(0); k < n; k++ {
		got, ok, err := e.Get(k)
		if err != nil || !ok {
			t.Fatalf("Get(%d) = %v, %v", k, ok, err)
		}
		if !bytes.Equal(got, gen(k, want)) {
			t.Fatalf("Get(%d): valor divergente", k)
		}
	}
	t.Logf("leitura de todos os valores: %v", time.Since(start).Round(time.Millisecond))
	heapAfterRead := heapInUse()

	t.Logf("dados no log: %d MiB; heap após reabrir: %.1f MiB; heap após ler tudo: %.1f MiB",
		fileSize(t, dir)>>20, mib(heapAfterOpen), mib(heapAfterRead))
	// Folga larga: o teste em si segura 2 buffers de 1 MiB e o runtime tem
	// sua própria sobra. O que importa é estar longe dos 200 MiB.
	const limit = total / 10
	if heapAfterOpen > limit || heapAfterRead > limit {
		t.Fatalf("heap acima de %d MiB: os valores parecem estar em RAM", limit>>20)
	}
}

// heapInUse devolve os bytes alocados no heap após um GC completo.
func heapInUse() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func mib(b uint64) float64 { return float64(b) / (1 << 20) }
