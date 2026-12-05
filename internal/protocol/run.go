package protocol

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/ed2-ufrrj/ed2-engine/internal/record"
	"github.com/ed2-ufrrj/ed2-engine/internal/storage"
)

// Tamanho dos buffers de leitura e escrita. Só afeta desempenho: linhas
// maiores que isso são lidas normalmente pelo ReadBytes.
const ioBufferSize = 64 << 10

// store é o que o protocolo usa do engine. *storage.Engine satisfaz esta
// interface; nos testes ela permite simular falhas de E/S do engine.
type store interface {
	Put(key uint64, value []byte) error
	Get(key uint64) ([]byte, bool, error)
	Delete(key uint64) (bool, error)
}

// Run processa o workload JSONL de in sobre o engine e escreve em out uma
// resposta por operação, na mesma ordem da entrada.
//
// Erros de uma linha (JSON malformado, op desconhecida, chave inválida, valor
// grande demais, data.log corrompido) viram uma resposta "error" e o
// processamento segue. Só erros
// de E/S — na leitura de in, no engine ou na escrita de out — interrompem o
// Run, que então devolve o erro. Em todos os casos, as respostas já geradas
// são descarregadas em out antes de retornar.
//
// Run não fecha o engine: quem abriu (cmd/engine) chama Close, e é o Close
// que garante o fsync final.
func Run(e *storage.Engine, in io.Reader, out io.Writer) error {
	return run(e, e, in, &syncWriter{s: e, w: out})
}

// syncer é o Engine.Sync: torna duráveis as escritas já aceitas pelo engine.
// Em SyncAlways e SyncNone não faz nada; em SyncBatch dá flush + fsync.
type syncer interface {
	Sync() error
}

// syncWriter fica entre o bufio.Writer das respostas e o arquivo de output e
// chama Sync antes de repassar qualquer byte. Assim nenhuma resposta chega ao
// output antes de as operações dela estarem no disco, mesmo em SyncBatch,
// em que o Put/Delete retorna antes do fsync (ADR-005). Como o bufio.Writer só
// descarrega quando enche ou no fim, o custo é um fsync a cada ~64 KiB de
// respostas, e não um por operação.
type syncWriter struct {
	s syncer
	w io.Writer
}

func (sw *syncWriter) Write(p []byte) (int, error) {
	if err := sw.s.Sync(); err != nil {
		return 0, fmt.Errorf("fsync antes de escrever respostas: %w", err)
	}
	return sw.w.Write(p)
}

// run é o Run com as dependências como interfaces, para os testes.
func run(s store, v verifier, in io.Reader, out io.Writer) (err error) {
	r := bufio.NewReaderSize(in, ioBufferSize)
	w := bufio.NewWriterSize(out, ioBufferSize)
	enc := newEncoder(w)

	// Flush em todo caminho de saída, inclusive com erro: senão as respostas
	// que ficaram no buffer se perdem e o arquivo de output sai truncado.
	defer func() {
		if ferr := w.Flush(); ferr != nil && err == nil {
			err = fmt.Errorf("protocolo: escrevendo respostas: %w", ferr)
		}
	}()

	for lineNo := 1; ; lineNo++ {
		// ReadBytes não tem limite de tamanho de linha (o bufio.Scanner padrão
		// para em 64 KiB, e valores grandes são uma família de teste).
		line, rerr := r.ReadBytes('\n')
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return fmt.Errorf("protocolo: lendo linha %d: %w", lineNo, rerr)
		}

		// Linhas só com espaço em branco (inclusive a linha "vazia" depois do
		// último \n) são ignoradas, sem resposta. Pendente de confirmação com
		// a especificação formal (docs/SPEC.md §12). O decodeLine faz o
		// TrimSpace, que também tira o \r de linhas terminadas em \r\n.
		if len(bytes.TrimSpace(line)) > 0 {
			resp, ferr := handleLine(s, v, line)
			if ferr != nil {
				return fmt.Errorf("protocolo: linha %d: %w", lineNo, ferr)
			}
			// Encode escreve a resposta e o \n. O bufio.Writer guarda o
			// primeiro erro de escrita, então ele aparece aqui ou no Flush.
			if werr := enc.Encode(resp); werr != nil {
				return fmt.Errorf("protocolo: escrevendo resposta da linha %d: %w", lineNo, werr)
			}
		}

		if rerr != nil { // io.EOF: a última linha (com ou sem \n) já foi tratada
			return nil
		}
	}
}

// handleLine decodifica e executa uma linha. Devolve a resposta a escrever
// ou, se o erro for fatal (E/S do engine), um erro sem resposta.
func handleLine(s store, v verifier, line []byte) (Response, error) {
	cmd, err := decodeLine(line)
	if err != nil {
		var re *requestError
		if errors.As(err, &re) {
			return re.response(), nil
		}
		return Response{}, err // não acontece: decodeLine só devolve *requestError
	}

	switch cmd.Op {
	case opPut:
		if err := s.Put(cmd.Key, cmd.Value); err != nil {
			if errors.Is(err, record.ErrValueTooLarge) {
				// O engine não escreveu nada e segue utilizável.
				return errorResp(cmd.ID, fmt.Sprintf(
					"value com %d bytes excede o limite de %d bytes",
					len(cmd.Value), record.MaxValueSize)), nil
			}
			if errors.Is(err, storage.ErrCorrupted) {
				return errorResp(cmd.ID, err.Error()), nil
			}
			return Response{}, fmt.Errorf("put key %d: %w", cmd.Key, err)
		}
		return okResp(cmd.ID), nil

	case opGet:
		value, ok, err := s.Get(cmd.Key)
		if err != nil {
			if errors.Is(err, storage.ErrCorrupted) {
				return errorResp(cmd.ID, err.Error()), nil
			}
			return Response{}, fmt.Errorf("get key %d: %w", cmd.Key, err)
		}
		if !ok {
			return notFoundResp(cmd.ID), nil
		}
		return valueResp(cmd.ID, value), nil

	case opDelete:
		existed, err := s.Delete(cmd.Key)
		if err != nil {
			if errors.Is(err, storage.ErrCorrupted) {
				return errorResp(cmd.ID, err.Error()), nil
			}
			return Response{}, fmt.Errorf("delete key %d: %w", cmd.Key, err)
		}
		return deleteResp(cmd.ID, existed), nil

	case opVerify:
		report, err := v.Verify()
		if err != nil {
			return Response{}, fmt.Errorf("verify: %w", err)
		}
		return verifyResp(cmd.ID, report), nil
	}
	// Não acontece: decodeLine só devolve ops conhecidas.
	return errorResp(cmd.ID, "op não suportada"), nil
}
