package protocol

import (
	"bytes"
	"encoding/json"
	"testing"
)

// encode serializa uma resposta exatamente como vai para o arquivo de saída.
func encode(t *testing.T, r Response) string {
	t.Helper()
	var buf bytes.Buffer
	if err := newEncoder(&buf).Encode(r); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	return buf.String()
}

func TestResponseFormat(t *testing.T) {
	id := json.RawMessage("7")
	tests := []struct {
		name string
		resp Response
		want string
	}{
		{"ok", okResp(id), `{"id":7,"status":"ok"}`},
		{"value", valueResp(id, []byte("abc")), `{"id":7,"status":"ok","value":"abc"}`},
		{"value vazio aparece", valueResp(id, []byte{}), `{"id":7,"status":"ok","value":""}`},
		{"value nil aparece vazio", valueResp(id, nil), `{"id":7,"status":"ok","value":""}`},
		{"value sem escapar HTML", valueResp(id, []byte("<a&b>")), `{"id":7,"status":"ok","value":"<a&b>"}`},
		{"value com escapes", valueResp(id, []byte("a\nb\"c\\é")), `{"id":7,"status":"ok","value":"a\nb\"c\\é"}`},
		{"not_found", notFoundResp(id), `{"id":7,"status":"not_found"}`},
		{"delete existente", deleteResp(id, true), `{"id":7,"status":"ok"}`},
		{"delete inexistente", deleteResp(id, false), `{"id":7,"status":"not_found"}`},
		{"error", errorResp(id, "op desconhecida"), `{"id":7,"status":"error","message":"op desconhecida"}`},
		{"error sem id", errorResp(nil, "JSON inválido"), `{"id":null,"status":"error","message":"JSON inválido"}`},
		{"id string", okResp(json.RawMessage(`"x<1>"`)), `{"id":"x<1>","status":"ok"}`},
		{"id grande", okResp(json.RawMessage("18446744073709551616")), `{"id":18446744073709551616,"status":"ok"}`},
		{"verify ok", verifyResp(id, VerifyReport{OK: true}), `{"id":7,"status":"ok"}`},
		{"verify falhou", verifyResp(id, VerifyReport{Err: "CRC divergente"}), `{"id":7,"status":"error","message":"CRC divergente"}`},
		{"verify falhou sem mensagem", verifyResp(id, VerifyReport{}), `{"id":7,"status":"error","message":"verificação falhou"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := encode(t, tt.resp)
			if got != tt.want+"\n" {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

// O value devolvido não pode compartilhar memória com o slice de entrada:
// o buffer do engine pode ser reaproveitado depois.
func TestValueRespCopies(t *testing.T) {
	b := []byte("abc")
	r := valueResp(json.RawMessage("1"), b)
	b[0] = 'X'
	if *r.Value != "abc" {
		t.Fatalf("value = %q, esperado abc", *r.Value)
	}
}

func TestStubVerifier(t *testing.T) {
	var v verifier = stubVerifier{}
	r, err := v.Verify()
	if err != nil || !r.OK {
		t.Fatalf("stub: %+v, %v; esperado OK sem erro", r, err)
	}
}
