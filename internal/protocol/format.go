package protocol

// Este arquivo concentra TODAS as escolhas de formato de resposta
// (docs/SPEC.md §12). Se a disciplina mudar algum formato, só este arquivo (e
// os testes dele) muda.
//
// Confirmado pelo guia de submissão e pelo workload público (4/12):
//   - put, delete existente e verify íntegro → {"id":N,"status":"ok"}, sem campos extras
//   - get → {"id":N,"status":"ok","value":"..."} ou {"id":N,"status":"not_found"}
//   - erro → {"id":N,"status":"error","message":"..."}
//
// Ainda não especificado (escolhas nossas):
//   - delete de chave inexistente → {"id":N,"status":"not_found"}, coerente com o get
//   - id ilegível (linha que nem é um objeto JSON) → "id": null
//   - verify com o log corrompido → erro com a mensagem do relatório

import (
	"encoding/json"
	"io"
)

// Status possíveis de uma resposta.
const (
	statusOK       = "ok"
	statusNotFound = "not_found"
	statusError    = "error"
)

// unknownID é o id ecoado quando a linha não permite ler o id
// (JSON inválido, linha que não é objeto, id ausente).
var unknownID = json.RawMessage("null")

// Response é uma linha do arquivo de saída. A ordem dos campos na struct é a
// ordem em que saem no JSON: id, status, value, message. (O verificador oficial
// compara o objeto inteiro, sem ligar para a ordem, mas ela fica estável.)
//
// ID é json.RawMessage para ecoar o id exatamente como veio (número grande,
// string, etc.), sem passar por float64.
//
// Value é *string porque o valor vazio "" é válido e precisa aparecer na
// resposta do get; com string comum o omitempty o apagaria.
type Response struct {
	ID     json.RawMessage `json:"id"`
	Status string          `json:"status"`
	Value  *string         `json:"value,omitempty"`
	// Message é o texto do erro. O guia exige o nome "message": com outro nome
	// o verificador reprova a linha.
	Message string `json:"message,omitempty"`
}

// normID troca um id ausente pelo id "desconhecido", para o campo nunca sumir.
func normID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return unknownID
	}
	return id
}

// okResp: put bem-sucedido (e delete de chave existente).
func okResp(id json.RawMessage) Response {
	return Response{ID: normID(id), Status: statusOK}
}

// valueResp: get de chave existente.
func valueResp(id json.RawMessage, value []byte) Response {
	v := string(value)
	return Response{ID: normID(id), Status: statusOK, Value: &v}
}

// notFoundResp: get de chave inexistente.
func notFoundResp(id json.RawMessage) Response {
	return Response{ID: normID(id), Status: statusNotFound}
}

// deleteResp: resposta do delete. A resposta para chave inexistente ainda
// está pendente de confirmação (hipótese: not_found).
func deleteResp(id json.RawMessage, existed bool) Response {
	if existed {
		return okResp(id)
	}
	return notFoundResp(id)
}

// errorResp: operação com erro (linha malformada, op desconhecida, valor
// grande demais...). Não altera o estado do engine.
func errorResp(id json.RawMessage, msg string) Response {
	return Response{ID: normID(id), Status: statusError, Message: msg}
}

// verifyResp: resposta da op verify a partir do relatório do engine.
func verifyResp(id json.RawMessage, r VerifyReport) Response {
	if r.OK {
		return okResp(id)
	}
	msg := r.Error
	if msg == "" {
		msg = "verificação falhou"
	}
	return errorResp(id, msg)
}

// newEncoder devolve o encoder usado para as respostas: uma resposta por
// linha e sem escapar <, > e & (saem literais, como entraram).
func newEncoder(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc
}
