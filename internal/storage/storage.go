// Package storage implementa o Engine: Open (com recuperação), Put, Get,
// Delete, Close e verify sobre um log append-only com índice hash em memória.
// Não depende de protocol: o engine não sabe nada de JSON. Ver docs/SPEC.md §4–§7.
package storage

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/ed2-ufrrj/ed2-engine/internal/record"
)

// LogFileName é o nome do arquivo de log dentro do diretório de dados.
const LogFileName = "data.log"

var (
	// ErrNotInitialized: o diretório não tem data.log (rode Init antes).
	ErrNotInitialized = errors.New("storage: diretório de dados não inicializado")
	// ErrClosed: operação depois de Close.
	ErrClosed = errors.New("storage: engine fechado")
	// ErrCorrupted: o Open achou um registro inválido que não é o fim
	// incompleto de um crash. O arquivo é preservado e Put, Get e Delete
	// passam a devolver este erro (envolvido, com o offset e o motivo).
	ErrCorrupted = errors.New("storage: data.log corrompido")
)

// SyncMode define quando o log recebe fsync (docs/SPEC.md §6).
type SyncMode int

const (
	// SyncAlways faz fsync a cada escrita, antes de a operação retornar.
	SyncAlways SyncMode = iota
	// SyncNone nunca faz fsync. Só serve para medir o custo do fsync.
	SyncNone
	// SyncBatch (group commit) acumula as escritas num buffer em memória e
	// faz flush + fsync a cada BatchSize escritas, em Sync e em Close. Um
	// Put/Delete que retorna com sucesso NÃO está necessariamente durável:
	// quem confirma operações para fora precisa chamar Sync antes (ADR-005).
	SyncBatch
)

// DefaultBatchSize é o BatchSize usado quando Options.BatchSize <= 0.
const DefaultBatchSize = 1024

// writeBufferSize é o tamanho do buffer de escrita em SyncBatch. Valores
// maiores que ele vão direto para o arquivo (sem fsync), para que o buffer
// não segure valores grandes em RAM.
const writeBufferSize = 1 << 20

// Options configura o Engine. O valor zero é válido (SyncAlways, logs em stderr).
type Options struct {
	Sync SyncMode
	// BatchSize é o número de escritas entre fsyncs em SyncBatch.
	// Se <= 0, usa DefaultBatchSize. Ignorado nos outros modos.
	BatchSize int
	// Logf recebe diagnósticos (ex.: bytes descartados na recuperação).
	// Se nil, usa log em stderr.
	Logf func(format string, args ...any)
}

type location struct {
	offset int64  // posição do primeiro byte do value
	size   uint32 // vlen
}

// Engine é um storage chave-valor persistente. É seguro para uso concorrente.
type Engine struct {
	mu    sync.RWMutex
	f     *os.File
	opts  Options
	index map[uint64]location
	end   int64  // fim lógico do log (inclui o que está no buffer); próxima escrita vai aqui
	buf   []byte // buffer de codificação reutilizado (protegido por mu)

	// Só em SyncBatch: as escritas passam por w, que grava em fw.off.
	// fw.off é o fim do que já foi entregue ao sistema operacional
	// (fw.off <= end); o que está entre fw.off e end ainda está em w.
	w        *bufio.Writer
	fw       *offsetWriter
	unsynced int // escritas desde o último fsync

	// verified é o estado do log já conferido pelo último Verify que deu OK
	// (nil antes do primeiro e depois de qualquer falha). Ver Verify.
	verified *verifyState

	// err é o primeiro erro de E/S na escrita. Depois de uma falha de write
	// ou fsync não dá para saber o que chegou ao disco, então o engine
	// passa a recusar escritas (só Close resolve).
	err    error
	closed bool

	// corrupt é não nil quando o Open achou corrupção que não é o fim de um
	// crash (ver recover). Nesse modo nada é truncado nem escrito, e Put,
	// Get e Delete devolvem corrupt: o índice só conhece os registros antes
	// do problema, então responder por ele poderia devolver valor antigo.
	corrupt error
}

// Init cria dir (se preciso) e um data.log vazio com cabeçalho, de forma
// atômica: grava num temporário, fsync, rename e fsync do diretório.
// Se o data.log já existir com cabeçalho válido, não faz nada (idempotente).
// Um data.log com cabeçalho inválido é erro: nunca é recriado.
func Init(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, LogFileName)

	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		return readFileHeader(f)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	tmp := path + ".tmp"
	t, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	hdr := encodeFileHeader()
	if _, err := t.Write(hdr[:]); err != nil {
		t.Close()
		return err
	}
	if err := t.Sync(); err != nil {
		t.Close()
		return err
	}
	if err := t.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncDir(dir)
}

// Open abre o engine em dir e recupera o estado: valida o cabeçalho e percorre
// o log reconstruindo o índice. Um registro incompleto no fim do arquivo (o
// que um crash deixa) é truncado; qualquer outro registro inválido deixa o
// engine em modo corrompido, sem truncar nada (docs/SPEC.md §7).
func Open(dir string, opts Options) (*Engine, error) {
	if opts.Logf == nil {
		logger := log.New(os.Stderr, "storage: ", 0)
		opts.Logf = logger.Printf
	}

	path := filepath.Join(dir, LogFileName)
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotInitialized
	}
	if err != nil {
		return nil, err
	}

	e := &Engine{f: f, opts: opts, index: make(map[uint64]location)}
	if err := e.recover(); err != nil {
		f.Close()
		return nil, err
	}
	if opts.Sync == SyncBatch {
		if e.opts.BatchSize <= 0 {
			e.opts.BatchSize = DefaultBatchSize
		}
		e.fw = &offsetWriter{f: f, off: e.end}
		e.w = bufio.NewWriterSize(e.fw, writeBufferSize)
	}
	return e, nil
}

// offsetWriter é um io.Writer que grava no arquivo a partir de off com
// WriteAt, avançando off. Usado sob o bufio.Writer de SyncBatch.
type offsetWriter struct {
	f   *os.File
	off int64
}

func (w *offsetWriter) Write(p []byte) (int, error) {
	n, err := w.f.WriteAt(p, w.off)
	w.off += int64(n)
	return n, err
}

func (e *Engine) recover() error {
	if err := readFileHeader(e.f); err != nil {
		return err
	}
	info, err := e.f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()

	res, err := scanLog(e.f, fileHeaderSize, size, func(h record.Header, valueOff int64) {
		switch h.Type {
		case record.TypePut:
			e.index[h.Key] = location{offset: valueOff, size: h.VLen}
		case record.TypeDelete:
			delete(e.index, h.Key)
		}
	})
	if err != nil {
		return err
	}
	e.end = res.validEnd

	if garbage := size - res.validEnd; garbage > 0 {
		// Só um registro que termina depois do fim do arquivo é tratado como
		// escrita interrompida. CRC divergente, tipo ou tamanho inválido não
		// são o que um crash deixa: truncar ali apagaria registros válidos
		// que vêm depois e faria o engine responder com valores antigos.
		if !errors.Is(res.stop, record.ErrTruncated) {
			e.corrupt = fmt.Errorf("%w: registro inválido no offset %d (%d bytes até o fim do log): %v",
				ErrCorrupted, res.validEnd, garbage, res.stop)
			e.opts.Logf("data.log corrompido: registro inválido no offset %d (%d bytes até o fim do log): %v; arquivo preservado, operações serão recusadas",
				res.validEnd, garbage, res.stop)
			return nil
		}
		e.opts.Logf("descartando %d bytes no fim do log (offset %d: %v)", garbage, res.validEnd, res.stop)
		if err := e.f.Truncate(res.validEnd); err != nil {
			return fmt.Errorf("storage: truncando log: %w", err)
		}
		if err := e.f.Sync(); err != nil {
			return fmt.Errorf("storage: fsync após truncar: %w", err)
		}
	}
	return nil
}

// Put grava (ou sobrescreve) key = value.
func (e *Engine) Put(key uint64, value []byte) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	off, err := e.append(record.Record{Key: key, Type: record.TypePut, Value: value})
	if err != nil {
		return err
	}
	e.index[key] = location{offset: off + record.HeaderSize, size: uint32(len(value))}
	return nil
}

// Get devolve uma cópia do valor de key e se ela existe.
//
// Em SyncBatch, se o valor ainda estiver no buffer de escrita, Get faz flush
// do buffer (sem fsync) e lê do arquivo: o caminho de leitura é sempre o
// mesmo ReadAt. Só nesse caso o RLock é trocado pelo Lock.
func (e *Engine) Get(key uint64) ([]byte, bool, error) {
	e.mu.RLock()
	value, ok, err := e.get(key)
	e.mu.RUnlock()
	if err != errInBuffer {
		return value, ok, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, false, ErrClosed
	}
	if err := e.flush(); err != nil {
		return nil, false, err
	}
	return e.get(key)
}

// errInBuffer: o valor pedido ainda está no buffer de escrita (uso interno).
var errInBuffer = errors.New("storage: valor no buffer de escrita")

// get lê o valor de key do arquivo. Devolve errInBuffer, sem ler nada, se o
// valor ainda estiver no buffer de escrita. Chamar com e.mu travado.
func (e *Engine) get(key uint64) ([]byte, bool, error) {
	if e.closed {
		return nil, false, ErrClosed
	}
	if e.corrupt != nil {
		return nil, false, e.corrupt
	}
	loc, ok := e.index[key]
	if !ok {
		return nil, false, nil
	}
	if e.fw != nil && loc.offset+int64(loc.size) > e.fw.off {
		return nil, false, errInBuffer
	}
	value := make([]byte, loc.size)
	if _, err := e.f.ReadAt(value, loc.offset); err != nil {
		return nil, false, fmt.Errorf("storage: lendo key %d: %w", key, err)
	}
	return value, true, nil
}

// Delete remove key. Devolve false (sem escrever nada) se key não existir.
func (e *Engine) Delete(key uint64) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return false, ErrClosed
	}
	if e.corrupt != nil {
		return false, e.corrupt
	}
	if _, ok := e.index[key]; !ok {
		return false, nil
	}
	if _, err := e.append(record.Record{Key: key, Type: record.TypeDelete}); err != nil {
		return false, err
	}
	delete(e.index, key)
	return true, nil
}

// Len devolve o número de chaves vivas.
func (e *Engine) Len() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.index)
}

// Close descarrega o buffer (SyncBatch), faz fsync (exceto em SyncNone) e
// fecha o arquivo. Chamar de novo não faz nada.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	var syncErr error
	if e.err == nil {
		switch e.opts.Sync {
		case SyncBatch:
			syncErr = e.sync()
		case SyncAlways:
			syncErr = e.f.Sync()
		}
	}
	closeErr := e.f.Close()
	return errors.Join(syncErr, closeErr)
}

// Sync garante que todas as escritas que já retornaram estão duráveis.
// Em SyncBatch faz flush do buffer + fsync (se houve escrita desde o último
// fsync); em SyncAlways não há nada a fazer; em SyncNone não faz fsync.
// Quem confirma operações para fora em SyncBatch chama Sync antes (ADR-005).
func (e *Engine) Sync() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	if e.err != nil {
		return e.err
	}
	if e.opts.Sync != SyncBatch {
		return nil
	}
	return e.sync()
}

// flush entrega o buffer de escrita ao sistema operacional, sem fsync.
// No-op fora de SyncBatch. Chamar com e.mu travado para escrita.
func (e *Engine) flush() error {
	if e.w == nil {
		return nil
	}
	if e.err != nil {
		return e.err
	}
	if err := e.w.Flush(); err != nil {
		return e.fail(err)
	}
	return nil
}

// sync faz flush + fsync se houve escrita desde o último fsync (SyncBatch).
// Chamar com e.mu travado para escrita.
func (e *Engine) sync() error {
	if err := e.flush(); err != nil {
		return err
	}
	if e.unsynced == 0 {
		return nil
	}
	if err := e.f.Sync(); err != nil {
		return e.fail(err)
	}
	e.unsynced = 0
	return nil
}

// append grava r no fim do log e devolve o offset do registro.
// Em SyncAlways só retorna depois do fsync; em SyncBatch o registro vai para
// o buffer e o fsync acontece a cada BatchSize escritas (ou em Sync/Close).
// Chamar com e.mu travado para escrita.
func (e *Engine) append(r record.Record) (int64, error) {
	if e.closed {
		return 0, ErrClosed
	}
	if e.err != nil {
		return 0, e.err
	}
	if e.corrupt != nil {
		return 0, e.corrupt
	}
	buf, err := record.Append(e.buf[:0], r)
	if err != nil {
		return 0, err // registro inválido (ex.: valor grande demais); nada foi escrito
	}
	e.buf = buf
	if cap(e.buf) > 1<<20 {
		defer func() { e.buf = nil }() // não segurar buffers de valores grandes
	}

	off := e.end
	if e.w != nil {
		if _, err := e.w.Write(buf); err != nil {
			return 0, e.fail(err)
		}
		e.end += int64(len(buf))
		e.unsynced++
		if e.unsynced >= e.opts.BatchSize {
			if err := e.sync(); err != nil {
				return 0, err
			}
		}
		return off, nil
	}

	if _, err := e.f.WriteAt(buf, off); err != nil {
		return 0, e.fail(err)
	}
	if e.opts.Sync == SyncAlways {
		if err := e.f.Sync(); err != nil {
			return 0, e.fail(err)
		}
	}
	e.end += int64(len(buf))
	return off, nil
}

func (e *Engine) fail(err error) error {
	e.err = fmt.Errorf("storage: falha de E/S no log, engine em estado de erro: %w", err)
	return e.err
}

// readFileHeader lê e valida o cabeçalho de 16 bytes no offset 0.
func readFileHeader(f io.ReaderAt) error {
	var b [fileHeaderSize]byte
	n, err := f.ReadAt(b[:], 0)
	if n < fileHeaderSize {
		if err == nil || errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: arquivo com %d bytes", ErrBadHeader, n)
		}
		return err
	}
	return checkFileHeader(b[:])
}
