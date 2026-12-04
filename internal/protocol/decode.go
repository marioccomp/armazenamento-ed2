package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// opKind é a operação pedida numa linha do workload.
type opKind int

const (
	opPut opKind = iota + 1
	opGet
	opDelete
	opVerify
)

// ops mapeia o nome da op no JSON para opKind. A comparação é exata
// (minúsculas), como no enunciado.
var ops = map[string]opKind{
	"put":    opPut,
	"get":    opGet,
	"delete": opDelete,
	"verify": opVerify,
}

// command é uma linha do workload já validada.
type command struct {
	ID    json.RawMessage // id como veio, para ecoar na resposta
	Op    opKind
	Key   uint64 // put, get e delete
	Value []byte // só put
}

// requestError é um erro da linha (não do engine): vira uma resposta
// "error" e o processamento segue para a próxima linha.
type requestError struct {
	ID  json.RawMessage // nil se o id não pôde ser lido
	Msg string
}

func (e *requestError) Error() string { return e.Msg }

// response converte o erro na resposta que vai para a saída.
func (e *requestError) response() Response { return errorResp(e.ID, e.Msg) }

// idHeader é a fase 1: só o id.
type idHeader struct {
	ID json.RawMessage `json:"id"`
}

// rawRequest é a fase 2: os demais campos ainda crus. Cada campo é validado à
// mão para dar mensagens claras e, principalmente, para a chave nunca passar
// por float64 (perderia precisão acima de 2^53).
type rawRequest struct {
	Op    json.RawMessage `json:"op"`
	Key   json.RawMessage `json:"key"`
	Value json.RawMessage `json:"value"`
}

// decodeLine decodifica uma linha do workload em duas fases, para conseguir
// ecoar o id mesmo quando o resto da linha está errado:
//
//  1. lê só o id; se a linha nem é um objeto JSON válido, o erro sai com id nulo;
//  2. lê e valida op, key e value; qualquer erro aqui já sai com o id da linha.
//
// O erro devolvido é sempre *requestError.
func decodeLine(line []byte) (command, error) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return command{}, &requestError{Msg: "linha vazia"}
	}
	// Unmarshal aceitaria null, números etc. num struct sem reclamar.
	if line[0] != '{' {
		return command{}, &requestError{Msg: "linha não é um objeto JSON"}
	}

	// Fase 1: id.
	var h idHeader
	if err := json.Unmarshal(line, &h); err != nil {
		return command{}, &requestError{Msg: "JSON inválido: " + jsonErrMsg(err)}
	}
	id := h.ID
	if isNull(id) {
		return command{}, &requestError{Msg: "campo id ausente"}
	}
	if id[0] != '"' && !isNumber(id) {
		// O id é legível, então é ecoado mesmo sendo de tipo errado.
		return command{}, &requestError{ID: id, Msg: "campo id deve ser número ou string"}
	}

	fail := func(format string, args ...any) (command, error) {
		return command{}, &requestError{ID: id, Msg: fmt.Sprintf(format, args...)}
	}

	// Fase 2: o resto. A sintaxe já foi validada na fase 1 e todos os campos
	// são RawMessage, então este Unmarshal não falha na prática.
	var r rawRequest
	if err := json.Unmarshal(line, &r); err != nil {
		return fail("JSON inválido: %s", jsonErrMsg(err))
	}

	cmd := command{ID: id}

	if isNull(r.Op) {
		return fail("campo op ausente")
	}
	opName, ok := decodeString(r.Op)
	if !ok {
		return fail("campo op deve ser string")
	}
	if cmd.Op, ok = ops[opName]; !ok {
		return fail("op desconhecida: %q", opName)
	}

	if cmd.Op == opVerify {
		return cmd, nil // verify não usa key nem value
	}

	if isNull(r.Key) {
		return fail("campo key ausente na op %s", opName)
	}
	key, err := parseKey(r.Key)
	if err != nil {
		return fail("%s", err.Error())
	}
	cmd.Key = key

	if cmd.Op == opPut {
		if isNull(r.Value) {
			return fail("campo value ausente na op put")
		}
		v, ok := decodeString(r.Value)
		if !ok {
			return fail("campo value deve ser string")
		}
		cmd.Value = []byte(v)
	}
	return cmd, nil
}

// parseKey converte o texto cru da chave em uint64 sem passar por float64.
// Só aceita inteiro decimal sem sinal, sem fração e sem expoente, entre 0 e
// 2^64−1.
func parseKey(raw json.RawMessage) (uint64, error) {
	switch {
	case raw[0] == '"':
		return 0, errors.New("campo key deve ser número inteiro, não string")
	case !isNumber(raw):
		return 0, errors.New("campo key deve ser número inteiro")
	case raw[0] == '-':
		return 0, fmt.Errorf("campo key negativo (%s): deve estar entre 0 e 18446744073709551615", raw)
	case bytes.ContainsAny(raw, ".eE"):
		return 0, fmt.Errorf("campo key deve ser inteiro, sem fração ou expoente (%s)", raw)
	}
	k, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return 0, fmt.Errorf("campo key fora do intervalo (%s): máximo é 18446744073709551615", raw)
		}
		return 0, fmt.Errorf("campo key inválido (%s)", raw)
	}
	return k, nil
}

// decodeString decodifica um valor JSON que precisa ser string.
func decodeString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

// isNull: campo ausente ou null explícito (tratados do mesmo jeito).
func isNull(raw json.RawMessage) bool {
	return len(raw) == 0 || string(raw) == "null"
}

// isNumber: o valor cru é um número JSON. Como a sintaxe já foi validada pelo
// Unmarshal da fase 1, basta olhar o primeiro byte.
func isNumber(raw json.RawMessage) bool {
	return len(raw) > 0 && (raw[0] == '-' || (raw[0] >= '0' && raw[0] <= '9'))
}

// jsonErrMsg dá uma mensagem curta para erros de sintaxe do encoding/json.
func jsonErrMsg(err error) string {
	var se *json.SyntaxError
	if errors.As(err, &se) {
		return fmt.Sprintf("%s (byte %d)", se.Error(), se.Offset)
	}
	return err.Error()
}
