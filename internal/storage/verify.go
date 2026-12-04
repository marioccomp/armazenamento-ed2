package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ed2-ufrrj/ed2-engine/internal/record"
)

// VerifyReport é o resultado de uma verificação de integridade do log
// (docs/SPEC.md §7). Corrupção encontrada vai em OK = false + Error; o
// error de retorno de Verify/VerifyDir é reservado a falhas de E/S.
type VerifyReport struct {
	OK               bool   `json:"ok"`
	Records          int    `json:"records"`
	LiveKeys         int    `json:"live_keys"`
	ValidBytes       int64  `json:"valid_bytes"`
	FileBytes        int64  `json:"file_bytes"`
	TailGarbageBytes int64  `json:"tail_garbage_bytes"`
	Error            string `json:"error,omitempty"`
}

// Verify confere a integridade do log de um engine já aberto e a
// consistência do índice em memória com o log: a varredura precisa terminar
// exatamente em e.end, e cada chave do índice precisa apontar para o mesmo
// offset e tamanho que o último PUT dela no log. Não altera o log nem o
// índice; em SyncBatch, descarrega o buffer de escrita (sem fsync) antes de
// ler, por isso usa o Lock exclusivo.
func (e *Engine) Verify() (VerifyReport, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return VerifyReport{}, ErrClosed
	}
	if err := e.flush(); err != nil {
		return VerifyReport{}, err
	}

	info, err := e.f.Stat()
	if err != nil {
		return VerifyReport{}, err
	}
	size := info.Size()
	if err := readFileHeader(e.f); err != nil {
		if errors.Is(err, ErrBadHeader) {
			return VerifyReport{FileBytes: size, Error: err.Error()}, nil
		}
		return VerifyReport{}, err
	}

	// Só até e.end: o que estiver além disso (ex.: escrita parcial depois de
	// uma falha de E/S) não faz parte do estado do engine e aparece como lixo.
	res, live, err := scanLive(e.f, min(size, e.end))
	if err != nil {
		return VerifyReport{}, err
	}
	r := newReport(res, size, len(live))
	if r.OK {
		if msg := e.checkIndex(res, live); msg != "" {
			r.OK, r.Error = false, msg
		}
	}
	return r, nil
}

// checkIndex compara o índice em memória com as chaves vivas do log.
// Devolve "" se forem consistentes. Chamar com e.mu travado.
func (e *Engine) checkIndex(res scanResult, live map[uint64]location) string {
	if res.validEnd != e.end {
		return fmt.Sprintf("fim do log válido (%d) diverge do fim esperado pelo engine (%d)", res.validEnd, e.end)
	}
	if len(live) != len(e.index) {
		return fmt.Sprintf("índice tem %d chaves, o log tem %d chaves vivas", len(e.index), len(live))
	}
	for k, loc := range e.index {
		got, ok := live[k]
		if !ok {
			return fmt.Sprintf("chave %d está no índice mas não está viva no log", k)
		}
		if got != loc {
			return fmt.Sprintf("chave %d: índice aponta para offset %d (%d bytes), log diz offset %d (%d bytes)",
				k, loc.offset, loc.size, got.offset, got.size)
		}
	}
	return ""
}

// VerifyDir verifica o data.log em dir sem abrir o engine e sem modificar
// nada: o arquivo é aberto somente para leitura e nunca é truncado.
// Devolve ErrNotInitialized se dir não tiver data.log.
func VerifyDir(dir string) (VerifyReport, error) {
	f, err := os.Open(filepath.Join(dir, LogFileName))
	if errors.Is(err, os.ErrNotExist) {
		return VerifyReport{}, ErrNotInitialized
	}
	if err != nil {
		return VerifyReport{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return VerifyReport{}, err
	}
	size := info.Size()

	if err := readFileHeader(f); err != nil {
		if errors.Is(err, ErrBadHeader) {
			return VerifyReport{FileBytes: size, Error: err.Error()}, nil
		}
		return VerifyReport{}, err
	}

	res, live, err := scanLive(f, size)
	if err != nil {
		return VerifyReport{}, err
	}
	return newReport(res, size, len(live)), nil
}

// scanLive percorre o log até size e devolve, além do resultado da
// varredura, a localização de cada chave viva segundo o log (PUT insere,
// DELETE remove). Só a chave e o offset ficam em memória, nunca os valores.
func scanLive(f *os.File, size int64) (scanResult, map[uint64]location, error) {
	live := make(map[uint64]location)
	res, err := scanLog(f, size, func(h record.Header, valueOff int64) {
		switch h.Type {
		case record.TypePut:
			live[h.Key] = location{offset: valueOff, size: h.VLen}
		case record.TypeDelete:
			delete(live, h.Key)
		}
	})
	return res, live, err
}

// newReport monta o relatório a partir da varredura de um arquivo com
// fileBytes bytes. OK só se a varredura chegou ao fim do arquivo num limite
// de registro.
func newReport(res scanResult, fileBytes int64, liveKeys int) VerifyReport {
	r := VerifyReport{
		Records:          res.records,
		LiveKeys:         liveKeys,
		ValidBytes:       res.validEnd,
		FileBytes:        fileBytes,
		TailGarbageBytes: fileBytes - res.validEnd,
	}
	switch {
	case res.stop != nil:
		r.Error = fmt.Sprintf("registro inválido no offset %d (%d bytes inválidos até o fim do log): %v",
			res.validEnd, r.TailGarbageBytes, res.stop)
	case r.TailGarbageBytes > 0:
		r.Error = fmt.Sprintf("%d bytes inválidos no fim do log", r.TailGarbageBytes)
	}
	r.OK = r.Error == ""
	return r
}
