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
//
// A primeira chamada percorre o log inteiro. Como o log é append-only e o
// engine nunca reescreve bytes já gravados, as seguintes só leem o trecho
// novo (a partir de e.verified.end) e só comparam com o índice as chaves que
// esse trecho tocou, além da contagem total. Assim uma op verify custa o
// tamanho do que foi escrito desde a anterior, e não o tamanho do log
// (ADR-008). Qualquer resultado que não seja OK descarta esse estado, e a
// próxima chamada volta a ser completa.
func (e *Engine) Verify() (VerifyReport, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return VerifyReport{}, ErrClosed
	}
	if err := e.flush(); err != nil {
		return VerifyReport{}, err
	}

	st := e.verified
	e.verified = nil // só volta se este Verify der OK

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
	// Em modo corrompido vai até o fim do arquivo, para relatar o registro
	// inválido que o Open encontrou.
	limit := min(size, e.end)
	if e.corrupt != nil {
		limit, st = size, nil
	}
	full := st == nil || st.end > limit // arquivo encolheu: não dá para confiar no que foi visto
	if full {
		st = &verifyState{end: fileHeaderSize, live: make(map[uint64]location)}
	}
	var touched map[uint64]struct{}
	if !full {
		touched = make(map[uint64]struct{})
	}
	res, err := scanInto(e.f, st.end, limit, st.live, touched)
	if err != nil {
		return VerifyReport{}, err
	}
	st.end = res.validEnd
	st.records += res.records

	r := newReport(scanResult{validEnd: res.validEnd, records: st.records, stop: res.stop}, size, len(st.live))
	if r.OK {
		if msg := e.checkIndex(st, touched); msg != "" {
			r.OK, r.Error = false, msg
		}
	}
	if r.OK {
		e.verified = st
	}
	return r, nil
}

// verifyState é o que um Verify OK deixa para o seguinte: até onde o log já
// foi conferido, quantos registros válidos há até ali e as chaves vivas
// segundo o log. Guarda só chave e offset, como o índice, nunca os valores.
type verifyState struct {
	end     int64
	records int
	live    map[uint64]location
}

// checkIndex compara o índice em memória com as chaves vivas do log. Com
// touched == nil compara todas as chaves; senão, só as de touched (Verify
// incremental). Devolve "" se forem consistentes. Chamar com e.mu travado.
func (e *Engine) checkIndex(st *verifyState, touched map[uint64]struct{}) string {
	if st.end != e.end {
		return fmt.Sprintf("fim do log válido (%d) diverge do fim esperado pelo engine (%d)", st.end, e.end)
	}
	if len(st.live) != len(e.index) {
		return fmt.Sprintf("índice tem %d chaves, o log tem %d chaves vivas", len(e.index), len(st.live))
	}
	check := func(k uint64) string {
		loc, inIndex := e.index[k]
		got, inLog := st.live[k]
		switch {
		case inIndex && !inLog:
			return fmt.Sprintf("chave %d está no índice mas não está viva no log", k)
		case !inIndex && inLog:
			return fmt.Sprintf("chave %d está viva no log mas não está no índice", k)
		case got != loc:
			return fmt.Sprintf("chave %d: índice aponta para offset %d (%d bytes), log diz offset %d (%d bytes)",
				k, loc.offset, loc.size, got.offset, got.size)
		}
		return ""
	}
	if touched == nil {
		for k := range e.index {
			if msg := check(k); msg != "" {
				return msg
			}
		}
		return ""
	}
	for k := range touched {
		if msg := check(k); msg != "" {
			return msg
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

	live := make(map[uint64]location)
	res, err := scanInto(f, fileHeaderSize, size, live, nil)
	if err != nil {
		return VerifyReport{}, err
	}
	return newReport(res, size, len(live)), nil
}

// scanInto percorre o log de start até size aplicando cada registro válido
// em live (PUT insere, DELETE remove) e, se touched não for nil, anotando as
// chaves tocadas. Só a chave e o offset ficam em memória, nunca os valores.
func scanInto(f *os.File, start, size int64, live map[uint64]location, touched map[uint64]struct{}) (scanResult, error) {
	return scanLog(f, start, size, func(h record.Header, valueOff int64) {
		switch h.Type {
		case record.TypePut:
			live[h.Key] = location{offset: valueOff, size: h.VLen}
		case record.TypeDelete:
			delete(live, h.Key)
		}
		if touched != nil {
			touched[h.Key] = struct{}{}
		}
	})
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
