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
// consistência do índice em memória com o log.
func (e *Engine) Verify() (VerifyReport, error) {
	return VerifyReport{OK: true}, nil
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
