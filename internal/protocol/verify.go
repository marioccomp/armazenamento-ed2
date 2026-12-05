package protocol

import "github.com/ed2-ufrrj/ed2-engine/internal/storage"

// VerifyReport é o relatório do storage; o alias evita espalhar o import do
// storage pelos arquivos do protocolo que só montam a resposta.
type VerifyReport = storage.VerifyReport

// verifier é o que o protocolo precisa para responder a op verify.
// *storage.Engine satisfaz esta interface; nos testes ela permite simular
// relatórios com corrupção e falhas de E/S.
type verifier interface {
	Verify() (VerifyReport, error)
}
