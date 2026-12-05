package storage_test

import (
	"bytes"
	"fmt"
	"math/rand"
	"testing"

	"github.com/ed2-ufrrj/ed2-engine/internal/oracle"
	"github.com/ed2-ufrrj/ed2-engine/internal/storage"
)

// Teste diferencial (docs/SPEC.md §10.2): a mesma sequência aleatória de
// operações no engine e no oracle, comparando todas as respostas, com
// Close + Open periódicos.
func TestDifferential(t *testing.T) {
	const (
		ops         = 20_000
		keys        = 500
		maxValue    = 4 << 10
		reopenEvery = 1000
	)
	n := ops
	if testing.Short() {
		n = 4000
	}
	modes := []struct {
		name string
		opts storage.Options
	}{
		{"always", storage.Options{Sync: storage.SyncAlways}},
		{"batch", storage.Options{Sync: storage.SyncBatch, BatchSize: 64}},
	}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := storage.Init(dir); err != nil {
				t.Fatal(err)
			}
			opts := m.opts
			opts.Logf = t.Logf
			open := func() *storage.Engine {
				e, err := storage.Open(dir, opts)
				if err != nil {
					t.Fatal(err)
				}
				return e
			}
			e := open()
			defer func() { e.Close() }()
			o := oracle.New()
			rng := rand.New(rand.NewSource(42))
			buf := make([]byte, maxValue)

			for i := 0; i < n; i++ {
				k := uint64(rng.Intn(keys))
				switch p := rng.Intn(100); {
				case p < 60:
					size := rng.Intn(maxValue + 1)
					if rng.Intn(20) == 0 {
						size = 0
					}
					v := buf[:size]
					rng.Read(v)
					if err := e.Put(k, v); err != nil {
						t.Fatalf("op %d: Put(%d): %v", i, k, err)
					}
					o.Put(k, v)
				case p < 85:
					compareGet(t, i, e, o, k)
				default:
					got, err := e.Delete(k)
					if err != nil {
						t.Fatalf("op %d: Delete(%d): %v", i, k, err)
					}
					if want := o.Delete(k); got != want {
						t.Fatalf("op %d: Delete(%d) = %v, oracle = %v", i, k, got, want)
					}
				}

				if (i+1)%reopenEvery == 0 {
					if err := e.Close(); err != nil {
						t.Fatalf("op %d: Close: %v", i, err)
					}
					e = open()
					compareAll(t, i, e, o, keys)
				}
			}

			compareAll(t, n, e, o, keys)
			r, err := e.Verify()
			if err != nil {
				t.Fatal(err)
			}
			if !r.OK || r.LiveKeys != o.Len() {
				t.Fatalf("Verify = %+v, oracle com %d chaves", r, o.Len())
			}
			e.Close()
			if r2, err := storage.VerifyDir(dir); err != nil || r2 != r {
				t.Fatalf("VerifyDir = %+v, %v; Verify = %+v", r2, err, r)
			}
		})
	}
}

func compareGet(t *testing.T, op int, e *storage.Engine, o *oracle.Store, k uint64) {
	t.Helper()
	got, ok, err := e.Get(k)
	if err != nil {
		t.Fatalf("op %d: Get(%d): %v", op, k, err)
	}
	want, wantOK := o.Get(k)
	if ok != wantOK || !bytes.Equal(got, want) {
		t.Fatalf("op %d: Get(%d) = (%s, %v), oracle = (%s, %v)", op, k, describe(got), ok, describe(want), wantOK)
	}
}

// compareAll confere todas as chaves do universo, existentes ou não.
func compareAll(t *testing.T, op int, e *storage.Engine, o *oracle.Store, keys int) {
	t.Helper()
	if e.Len() != o.Len() {
		t.Fatalf("op %d: Len = %d, oracle = %d", op, e.Len(), o.Len())
	}
	for k := uint64(0); k < uint64(keys); k++ {
		compareGet(t, op, e, o, k)
	}
}

func describe(v []byte) string {
	if v == nil {
		return "nil"
	}
	return fmt.Sprintf("%d bytes", len(v))
}
