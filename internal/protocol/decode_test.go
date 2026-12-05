package protocol

import (
	"errors"
	"strings"
	"testing"
)

func TestDecodeLineOK(t *testing.T) {
	tests := []struct {
		name  string
		line  string
		id    string
		op    opKind
		key   uint64
		value string
	}{
		{"put simples", `{"id": 1, "op": "put", "key": 91, "value": "abc"}`, `1`, opPut, 91, "abc"},
		{"get", `{"id": 2, "op": "get", "key": 91}`, `2`, opGet, 91, ""},
		{"delete", `{"id": 3, "op": "delete", "key": 91}`, `3`, opDelete, 91, ""},
		{"verify", `{"id": 4, "op": "verify"}`, `4`, opVerify, 0, ""},
		{"verify ignora key", `{"id": 4, "op": "verify", "key": "x"}`, `4`, opVerify, 0, ""},
		{"chave zero", `{"id":5,"op":"get","key":0}`, `5`, opGet, 0, ""},
		{"chave máxima", `{"id":6,"op":"get","key":18446744073709551615}`, `6`, opGet, 18446744073709551615, ""},
		{"chave 2^53+1 sem perda", `{"id":7,"op":"get","key":9007199254740993}`, `7`, opGet, 9007199254740993, ""},
		{"valor vazio", `{"id":8,"op":"put","key":1,"value":""}`, `8`, opPut, 1, ""},
		{"valor com escapes", `{"id":9,"op":"put","key":1,"value":"a\nb\t\"c\"\\é\u0000<&>"}`, `9`, opPut, 1, "a\nb\t\"c\"\\é\x00<&>"},
		{"id string", `{"id":"abc","op":"get","key":1}`, `"abc"`, opGet, 1, ""},
		{"id grande ecoado como veio", `{"id":123456789012345678901234567890,"op":"get","key":1}`, `123456789012345678901234567890`, opGet, 1, ""},
		{"ordem dos campos livre", `{"value":"v","key":2,"op":"put","id":10}`, `10`, opPut, 2, "v"},
		{"campo extra ignorado", `{"id":11,"op":"get","key":1,"extra":[1,2]}`, `11`, opGet, 1, ""},
		{"par de surrogates", `{"id":13,"op":"put","key":1,"value":"\ud83d\ude00\uD83D\uDE00"}`, `13`, opPut, 1, "😀😀"},
		{"barra escapada antes de u não é escape", `{"id":14,"op":"put","key":1,"value":"\\ud800\\\\udc00"}`, `14`, opPut, 1, `\ud800\\udc00`},
		{"U+FFFD legítimo", `{"id":15,"op":"put","key":1,"value":"\ufffd�"}`, `15`, opPut, 1, "��"},
		{"UTF-8 cru", `{"id":16,"op":"put","key":1,"value":"日本 😀"}`, `16`, opPut, 1, "日本 😀"},
		{"surrogate isolado no id é ecoado", `{"id":"\ud800","op":"get","key":1}`, `"\ud800"`, opGet, 1, ""},
		{"espaços e \\r em volta", "  {\"id\":12,\"op\":\"get\",\"key\":1}\r\n", `12`, opGet, 1, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, err := decodeLine([]byte(tt.line))
			if err != nil {
				t.Fatalf("erro inesperado: %v", err)
			}
			if string(cmd.ID) != tt.id {
				t.Errorf("id = %s, esperado %s", cmd.ID, tt.id)
			}
			if cmd.Op != tt.op {
				t.Errorf("op = %d, esperado %d", cmd.Op, tt.op)
			}
			if cmd.Key != tt.key {
				t.Errorf("key = %d, esperado %d", cmd.Key, tt.key)
			}
			if string(cmd.Value) != tt.value {
				t.Errorf("value = %q, esperado %q", cmd.Value, tt.value)
			}
		})
	}
}

func TestDecodeLineErrors(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		id      string // id ecoado; "" = ilegível (sai como null)
		wantMsg string // trecho esperado na mensagem
	}{
		// Chave.
		{"chave 2^64", `{"id":1,"op":"get","key":18446744073709551616}`, `1`, "fora do intervalo"},
		{"chave enorme", `{"id":1,"op":"get","key":99999999999999999999999}`, `1`, "fora do intervalo"},
		{"chave negativa", `{"id":1,"op":"get","key":-1}`, `1`, "negativo"},
		{"chave fracionária", `{"id":1,"op":"get","key":1.5}`, `1`, "sem fração"},
		{"chave com expoente", `{"id":1,"op":"get","key":1e3}`, `1`, "sem fração"},
		{"chave string", `{"id":1,"op":"get","key":"91"}`, `1`, "não string"},
		{"chave booleana", `{"id":1,"op":"get","key":true}`, `1`, "número inteiro"},
		{"chave objeto", `{"id":1,"op":"get","key":{}}`, `1`, "número inteiro"},
		{"chave ausente no get", `{"id":1,"op":"get"}`, `1`, "key ausente"},
		{"chave ausente no put", `{"id":1,"op":"put","value":"x"}`, `1`, "key ausente"},
		{"chave ausente no delete", `{"id":1,"op":"delete"}`, `1`, "key ausente"},
		{"chave null", `{"id":1,"op":"get","key":null}`, `1`, "key ausente"},

		// Valor.
		{"valor ausente no put", `{"id":2,"op":"put","key":1}`, `2`, "value ausente"},
		{"valor null no put", `{"id":2,"op":"put","key":1,"value":null}`, `2`, "value ausente"},
		{"valor número", `{"id":2,"op":"put","key":1,"value":5}`, `2`, "value deve ser string"},

		// Op.
		{"op ausente", `{"id":3,"key":1}`, `3`, "op ausente"},
		{"op desconhecida", `{"id":3,"op":"scan","key":1}`, `3`, "op desconhecida"},
		{"op maiúscula", `{"id":3,"op":"PUT","key":1,"value":"x"}`, `3`, "op desconhecida"},
		{"op não string", `{"id":3,"op":1,"key":1}`, `3`, "op deve ser string"},

		// Id.
		{"id ausente", `{"op":"get","key":1}`, ``, "id ausente"},
		{"id null", `{"id":null,"op":"get","key":1}`, ``, "id ausente"},
		{"id objeto", `{"id":{"a":1},"op":"get","key":1}`, `{"a":1}`, "id deve ser"},

		// UTF-8.
		{"byte inválido no value", "{\"id\":4,\"op\":\"put\",\"key\":1,\"value\":\"a\xffb\"}", `4`, "UTF-8"},
		{"UTF-8 truncado no value", "{\"id\":4,\"op\":\"put\",\"key\":1,\"value\":\"\xc3\"}", `4`, "UTF-8"},
		{"surrogate codificado em UTF-8", "{\"id\":4,\"op\":\"put\",\"key\":1,\"value\":\"\xed\xa0\x80\"}", `4`, "UTF-8"},
		{"byte inválido num campo extra", "{\"id\":4,\"op\":\"get\",\"key\":1,\"x\":\"\xff\"}", `4`, "UTF-8"},
		{"byte inválido no id", "{\"id\":\"\xff\",\"op\":\"get\",\"key\":1}", ``, "UTF-8"},
		{"surrogate alto sozinho", `{"id":5,"op":"put","key":1,"value":"a\ud800b"}`, `5`, `\ud800`},
		{"surrogate alto no fim", `{"id":5,"op":"put","key":1,"value":"a\uD800"}`, `5`, `\uD800`},
		{"surrogate baixo sozinho", `{"id":5,"op":"put","key":1,"value":"\udc00"}`, `5`, `\udc00`},
		{"par invertido", `{"id":5,"op":"put","key":1,"value":"\ude00\ud83d"}`, `5`, `\ude00`},
		{"dois altos seguidos", `{"id":5,"op":"put","key":1,"value":"\ud83d\ud83d\ude00"}`, `5`, "sem par"},
		{"alto seguido de escape comum", `{"id":5,"op":"put","key":1,"value":"\ud83d\n"}`, `5`, "sem par"},

		// Linha.
		{"linha vazia", ``, ``, "linha vazia"},
		{"linha só com espaços", " \t\r\n", ``, "linha vazia"},
		{"JSON inválido", `{"id":1,"op":"get","key":`, ``, "JSON inválido"},
		{"JSON truncado no meio", `{"id":1,"op":"put","key":1,"value":"ab`, ``, "JSON inválido"},
		{"lixo depois do objeto", `{"id":1,"op":"get","key":1} x`, ``, "JSON inválido"},
		{"não é objeto: array", `[1,2,3]`, ``, "não é um objeto"},
		{"não é objeto: null", `null`, ``, "não é um objeto"},
		{"não é objeto: texto", `put 1 abc`, ``, "não é um objeto"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := decodeLine([]byte(tt.line))
			if err == nil {
				t.Fatal("esperava erro, veio nil")
			}
			var re *requestError
			if !errors.As(err, &re) {
				t.Fatalf("erro %T, esperado *requestError", err)
			}
			if string(re.ID) != tt.id {
				t.Errorf("id = %q, esperado %q", re.ID, tt.id)
			}
			if !strings.Contains(re.Msg, tt.wantMsg) {
				t.Errorf("mensagem = %q, esperado conter %q", re.Msg, tt.wantMsg)
			}
			// A resposta de erro sempre tem id (null quando ilegível) e status error.
			resp := re.response()
			if resp.Status != statusError || resp.Message == "" {
				t.Errorf("resposta = %+v, esperado status error com mensagem", resp)
			}
			wantID := tt.id
			if wantID == "" {
				wantID = "null"
			}
			if string(resp.ID) != wantID {
				t.Errorf("id da resposta = %s, esperado %s", resp.ID, wantID)
			}
		})
	}
}
