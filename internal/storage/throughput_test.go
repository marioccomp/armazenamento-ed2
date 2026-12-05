package storage

import (
	"testing"
	"time"
)

// TestThroughput mede 100 mil Put de 100 bytes por modo de sync (ADR-005).
// O tempo inclui o Close (último fsync).
// Pulado com -short. Rodar com: go test -run TestThroughput -v ./internal/storage/
func TestThroughput(t *testing.T) {
	if testing.Short() {
		t.Skip("medição de desempenho; pulada com -short")
	}
	const n = 100_000
	value := make([]byte, 100)
	for _, m := range throughputModes {
		t.Run(m.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := Init(dir); err != nil {
				t.Fatal(err)
			}
			e, err := Open(dir, m.opts)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			for i := 0; i < n; i++ {
				if err := e.Put(uint64(i), value); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			d := time.Since(start)
			t.Logf("%s: %d Put de %d B em %v (%.0f ops/s)", m.name, n, len(value), d.Round(time.Millisecond), float64(n)/d.Seconds())
		})
	}
}

var throughputModes = []struct {
	name string
	opts Options
}{
	{"always", Options{Sync: SyncAlways}},
	{"batch", Options{Sync: SyncBatch, BatchSize: DefaultBatchSize}},
	{"none", Options{Sync: SyncNone}},
}
