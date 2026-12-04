package storage

import (
	"bytes"
	"errors"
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
	if got.OK || got.Error == "" {
		t.Fatalf("lixo no fim deveria dar OK = false com Error: %+v", got)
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
	if got.OK || got.Error == "" {
		t.Fatalf("corrupção no meio deveria dar OK = false: %+v", got)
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
			if got.OK || got.Error == "" {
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
