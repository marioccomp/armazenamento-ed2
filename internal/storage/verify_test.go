package storage

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ed2-ufrrj/ed2-engine/internal/record"
)

func mustVerifyDir(t *testing.T, dir string) VerifyReport {
	t.Helper()
	r, err := VerifyDir(dir)
	if err != nil {
		t.Fatalf("VerifyDir: %v", err)
	}
	return r
}

func readLog(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, LogFileName))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// buildMixedLog grava puts, sobrescritas e deletes e fecha o engine.
// Resultado: 7 registros (5 PUT + 2 DELETE) e 2 chaves vivas (2 e 4).
func buildMixedLog(t *testing.T) string {
	t.Helper()
	e, dir := openTemp(t)
	ops := []func() error{
		func() error { return e.Put(1, []byte("um")) },
		func() error { return e.Put(2, []byte("dois")) },
		func() error { return e.Put(1, []byte("um de novo")) }, // sobrescrita
		func() error { return e.Put(3, nil) },                  // valor vazio
		func() error { _, err := e.Delete(1); return err },
		func() error { _, err := e.Delete(3); return err },
		func() error { return e.Put(4, []byte(strings.Repeat("x", 1000))) },
	}
	for i, op := range ops {
		if err := op(); err != nil {
			t.Fatalf("op %d: %v", i, err)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestVerifyDirEmptyLog(t *testing.T) {
	dir := t.TempDir()
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	got := mustVerifyDir(t, dir)
	want := VerifyReport{OK: true, ValidBytes: fileHeaderSize, FileBytes: fileHeaderSize}
	if got != want {
		t.Fatalf("VerifyDir = %+v, esperado %+v", got, want)
	}
}

func TestVerifyDirCounts(t *testing.T) {
	dir := buildMixedLog(t)
	size := fileSize(t, dir)
	got := mustVerifyDir(t, dir)
	want := VerifyReport{OK: true, Records: 7, LiveKeys: 2, ValidBytes: size, FileBytes: size}
	if got != want {
		t.Fatalf("VerifyDir = %+v, esperado %+v", got, want)
	}
}

func TestVerifyDirTailGarbageIsReadOnly(t *testing.T) {
	dir := buildMixedLog(t)
	valid := fileSize(t, dir)
	b := append(readLog(t, dir), 0xde, 0xad, 0xbe, 0xef, 0x01)
	writeLog(t, dir, b)

	got := mustVerifyDir(t, dir)
	if got.OK || !strings.Contains(got.Error, fmt.Sprintf("offset %d", valid)) || !strings.Contains(got.Error, "5 bytes") {
		t.Fatalf("lixo no fim deveria dar OK = false citando offset e bytes: %+v", got)
	}
	if got.ValidBytes != valid || got.FileBytes != int64(len(b)) || got.TailGarbageBytes != 5 {
		t.Fatalf("tamanhos incorretos: %+v (válido %d, arquivo %d)", got, valid, len(b))
	}
	if got.Records != 7 || got.LiveKeys != 2 {
		t.Fatalf("contagens incorretas: %+v", got)
	}
	if after := readLog(t, dir); !bytes.Equal(after, b) {
		t.Fatalf("VerifyDir alterou o arquivo: %d bytes antes, %d depois", len(b), len(after))
	}
}

func TestVerifyDirMidLogCorruption(t *testing.T) {
	dir := buildMixedLog(t)
	b := readLog(t, dir)
	// um bit no valor do segundo registro (PUT 2 "dois")
	second := fileHeaderSize + int64(record.Size(len("um")))
	b[second+record.HeaderSize] ^= 0x01
	writeLog(t, dir, b)

	got := mustVerifyDir(t, dir)
	if got.OK || !strings.Contains(got.Error, record.ErrChecksum.Error()) {
		t.Fatalf("corrupção no meio deveria dar OK = false por CRC: %+v", got)
	}
	if got.ValidBytes != second || got.Records != 1 || got.TailGarbageBytes != int64(len(b))-second {
		t.Fatalf("varredura deveria parar no segundo registro: %+v", got)
	}
	if after := readLog(t, dir); !bytes.Equal(after, b) {
		t.Fatal("VerifyDir alterou o arquivo")
	}
}

func TestVerifyDirBadHeader(t *testing.T) {
	for name, content := range map[string][]byte{
		"magic errado": append([]byte("XXXXXXXX"), make([]byte, 8)...),
		"curto":        []byte("ED2"),
		"vazio":        {},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeLog(t, dir, content)
			got := mustVerifyDir(t, dir)
			if got.OK || !strings.Contains(got.Error, "cabeçalho") {
				t.Fatalf("cabeçalho inválido deveria dar OK = false: %+v", got)
			}
			if got.FileBytes != int64(len(content)) {
				t.Fatalf("FileBytes = %d, esperado %d", got.FileBytes, len(content))
			}
			if after := readLog(t, dir); !bytes.Equal(after, content) {
				t.Fatal("VerifyDir alterou o arquivo")
			}
		})
	}
}

func TestVerifyDirNotInitialized(t *testing.T) {
	dir := t.TempDir()
	_, err := VerifyDir(dir)
	if !errors.Is(err, ErrNotInitialized) {
		t.Fatalf("erro = %v, esperado ErrNotInitialized", err)
	}
	if _, err := os.Stat(filepath.Join(dir, LogFileName)); err == nil {
		t.Fatal("VerifyDir não deveria criar nada")
	}
}

func mustVerify(t *testing.T, e *Engine) VerifyReport {
	t.Helper()
	r, err := e.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	return r
}

func TestEngineVerify(t *testing.T) {
	dir := buildMixedLog(t)
	size := fileSize(t, dir)
	want := VerifyReport{OK: true, Records: 7, LiveKeys: 2, ValidBytes: size, FileBytes: size}

	e := mustOpen(t, dir)
	if got := mustVerify(t, e); got != want {
		t.Fatalf("Verify = %+v, esperado %+v", got, want)
	}
	if e.Len() != want.LiveKeys {
		t.Fatalf("Len = %d, LiveKeys = %d", e.Len(), want.LiveKeys)
	}

	// mais operações no mesmo engine aberto
	if err := e.Put(5, []byte("cinco")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Delete(2); err != nil {
		t.Fatal(err)
	}
	got := mustVerify(t, e)
	if !got.OK || got.Records != 9 || got.LiveKeys != e.Len() || got.ValidBytes != fileSize(t, dir) {
		t.Fatalf("Verify após mais operações = %+v (Len %d)", got, e.Len())
	}

	// Verify não altera o estado
	mustGet(t, e, 5, []byte("cinco"))
	mustGet(t, e, 4, []byte(strings.Repeat("x", 1000)))
	mustGet(t, e, 2, nil)
	if err := e.Put(6, []byte("seis")); err != nil {
		t.Fatal(err)
	}
	mustGet(t, e, 6, []byte("seis"))

	// depois de reabrir, o mesmo relatório que antes de fechar
	before := mustVerify(t, e)
	e.Close()
	e = mustOpen(t, dir)
	if after := mustVerify(t, e); after != before {
		t.Fatalf("Verify após reabrir = %+v, antes = %+v", after, before)
	}
	if dirReport := mustVerifyDir(t, dir); dirReport != before {
		t.Fatalf("VerifyDir = %+v, Verify = %+v", dirReport, before)
	}
}

func TestEngineVerifyClosed(t *testing.T) {
	e, _ := openTemp(t)
	e.Close()
	if _, err := e.Verify(); !errors.Is(err, ErrClosed) {
		t.Fatalf("erro = %v, esperado ErrClosed", err)
	}
}

// O índice em memória é adulterado por dentro: Verify tem que perceber.
func TestEngineVerifyDetectsIndexMismatch(t *testing.T) {
	tamper := []struct {
		name string
		f    func(e *Engine)
		msg  string // trecho esperado em Error
	}{
		{"chave a mais", func(e *Engine) { e.index[99] = location{offset: fileHeaderSize + record.HeaderSize} }, "índice tem 3 chaves"},
		{"chave a menos", func(e *Engine) { delete(e.index, 4) }, "índice tem 1 chaves"},
		{"offset errado", func(e *Engine) { l := e.index[4]; l.offset++; e.index[4] = l }, "chave 4"},
		{"tamanho errado", func(e *Engine) { l := e.index[2]; l.size--; e.index[2] = l }, "chave 2"},
		{"fim adiantado", func(e *Engine) { e.end += 3 }, "diverge do fim esperado"},
		{"fim atrasado", func(e *Engine) { e.end -= 3 }, record.ErrTruncated.Error()},
	}
	for _, tt := range tamper {
		t.Run(tt.name, func(t *testing.T) {
			e := mustOpen(t, buildMixedLog(t))
			tt.f(e)
			got := mustVerify(t, e)
			if got.OK || !strings.Contains(got.Error, tt.msg) {
				t.Fatalf("Verify deveria detectar a divergência (%q): %+v", tt.msg, got)
			}
		})
	}
}

// Bytes além de e.end (ex.: escrita parcial após falha de E/S) são lixo.
func TestEngineVerifyGarbageAfterEnd(t *testing.T) {
	dir := buildMixedLog(t)
	e := mustOpen(t, dir)
	f, err := os.OpenFile(filepath.Join(dir, LogFileName), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("lixo")); err != nil {
		t.Fatal(err)
	}
	f.Close()

	got := mustVerify(t, e)
	if got.OK || got.TailGarbageBytes != 4 {
		t.Fatalf("Verify deveria apontar 4 bytes de lixo: %+v", got)
	}
}

// Verify incremental: depois de cada Verify OK só o trecho novo do log é lido,
// e o relatório tem que ser igual ao de uma varredura completa (VerifyDir).
func TestEngineVerifyIncrementalMatchesFull(t *testing.T) {
	for _, opts := range []Options{{Sync: SyncAlways}, {Sync: SyncBatch, BatchSize: 7}} {
		t.Run(fmt.Sprint(opts.Sync), func(t *testing.T) {
			withTestOpts(t, opts)
			e, dir := openTemp(t)
			rng := rand.New(rand.NewSource(3))
			for i := 0; i < 3000; i++ {
				k := uint64(rng.Intn(50))
				if rng.Intn(4) == 0 {
					if _, err := e.Delete(k); err != nil {
						t.Fatal(err)
					}
				} else if err := e.Put(k, bytes.Repeat([]byte{'v'}, rng.Intn(300))); err != nil {
					t.Fatal(err)
				}
				if rng.Intn(40) != 0 {
					continue
				}
				got := mustVerify(t, e)
				if !got.OK || e.verified == nil || e.verified.end != e.end {
					t.Fatalf("op %d: Verify = %+v, estado incremental %+v", i, got, e.verified)
				}
				if want := mustVerifyDir(t, dir); got != want {
					t.Fatalf("op %d: Verify incremental = %+v, varredura completa = %+v", i, got, want)
				}
				if got.LiveKeys != e.Len() {
					t.Fatalf("op %d: LiveKeys = %d, Len = %d", i, got.LiveKeys, e.Len())
				}
			}
		})
	}
}

// Corrupção num registro gravado depois de um Verify OK é detectada pelo
// Verify seguinte, que só lê o trecho novo, e continua sendo detectada.
func TestEngineVerifyIncrementalDetectsNewCorruption(t *testing.T) {
	e, dir := openTemp(t)
	if err := e.Put(1, []byte("antes")); err != nil {
		t.Fatal(err)
	}
	if r := mustVerify(t, e); !r.OK {
		t.Fatalf("Verify inicial: %+v", r)
	}
	start := e.end
	if err := e.Put(2, []byte("depois")); err != nil {
		t.Fatal(err)
	}
	b := readLog(t, dir)
	b[start+record.HeaderSize] ^= 0x01 // um bit no valor do registro novo
	writeLog(t, dir, b)

	for i := 0; i < 2; i++ {
		r := mustVerify(t, e)
		if r.OK || !strings.Contains(r.Error, record.ErrChecksum.Error()) || r.ValidBytes != start {
			t.Fatalf("Verify #%d deveria apontar CRC no offset %d: %+v", i+1, start, r)
		}
	}
}

// Divergências do índice e lixo no fim aparecem também depois de um Verify OK.
func TestEngineVerifyIncrementalDetectsMismatch(t *testing.T) {
	cases := []struct {
		name string
		f    func(t *testing.T, e *Engine, dir string)
		msg  string
	}{
		{"chave tocada com offset errado", func(t *testing.T, e *Engine, _ string) {
			if err := e.Put(5, []byte("cinco")); err != nil {
				t.Fatal(err)
			}
			l := e.index[5]
			l.offset++
			e.index[5] = l
		}, "chave 5"},
		{"chave sumiu do índice", func(t *testing.T, e *Engine, _ string) {
			delete(e.index, 4)
		}, "índice tem 1 chaves"},
		{"lixo no fim", func(t *testing.T, e *Engine, dir string) {
			b := append(readLog(t, dir), 1, 2, 3)
			writeLog(t, dir, b)
		}, "3 bytes"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			dir := buildMixedLog(t)
			e := mustOpen(t, dir)
			if r := mustVerify(t, e); !r.OK {
				t.Fatalf("Verify inicial: %+v", r)
			}
			tt.f(t, e, dir)
			r := mustVerify(t, e)
			if r.OK || !strings.Contains(r.Error, tt.msg) {
				t.Fatalf("Verify deveria detectar (%q): %+v", tt.msg, r)
			}
			if e.verified != nil {
				t.Fatal("Verify com problema não pode guardar estado incremental")
			}
		})
	}
}
