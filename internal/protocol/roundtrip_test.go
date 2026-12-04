package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

// Testes de ida e volta: o valor que entra num put volta igual no get, seja
// qual for a forma como a string foi escrita no JSON de entrada.

// roundTripStrings são os valores difíceis de propósito.
var roundTripStrings = []struct {
	name  string
	value string
}{
	{"vazio", ""},
	{"ascii", "abc"},
	{"acentos", "ação, é, ü, ñ"},
	{"emoji", "😀"},
	{"emoji composto", "👨‍👩‍👧 🇧🇷 👍🏽"},
	{"CJK", "日本語 中文 한국어"},
	{"combinação", "e\u0301"},
	{"quebra de linha", "a\nb"},
	{"tab e \\r", "a\tb\r\n"},
	{"aspas", `ele disse "oi"`},
	{"barra invertida", `C:\dir\arq \\ \u0041`},
	{"NUL", "a\x00b"},
	{"todos os controles", controlChars()},
	{"DEL", "\x7f"},
	{"HTML", "<script>a && b</script>"},
	{"U+2028 e U+2029", "a\u2028b\u2029c"},
	{"U+FFFD legítimo", "\ufffd"},
	{"BOM", "\ufeffx"},
	{"maior rune", "\U0010FFFF"},
	{"parece JSON", `{"id":1,"op":"put"}`},
	{"misturado", "linha 1\n\"日本\" \\ 😀 <&> \x00 fim"},
}

func controlChars() string {
	var b strings.Builder
	for c := rune(0); c < 0x20; c++ {
		b.WriteRune(c)
	}
	return b.String()
}

// Formas de escrever a mesma string no JSON de entrada.
var stringEncoders = []struct {
	name string
	enc  func(string) string
}{
	{"encoding/json", goJSON},
	{"ASCII (como o json.dumps do Python)", asciiJSON},
	{"UTF-8 cru", rawJSON},
}

// goJSON: o padrão do Go (escapa <, >, &, U+2028 e U+2029).
func goJSON(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// asciiJSON escapa tudo que não é ASCII imprimível como \uXXXX, com pares de
// surrogates acima do BMP (ensure_ascii=True, o padrão do Python).
func asciiJSON(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r >= 0x20 && r < 0x7f:
			b.WriteRune(r)
		case r > 0xFFFF:
			r1, r2 := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04X`, r1, r2) // maiúsculas e minúsculas
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// rawJSON escapa só o obrigatório (aspas, barra e controles) e deixa o resto
// como UTF-8 cru, inclusive U+2028/U+2029 e <, >, &.
func rawJSON(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// decodedResponse é uma linha de saída lida de volta.
type decodedResponse struct {
	ID      json.RawMessage `json:"id"`
	Status  string          `json:"status"`
	Value   *string         `json:"value"`
	Message string          `json:"message"`
}

// parseOutput confere que cada linha da saída é UTF-8 válido, um único objeto
// JSON e sem caracteres de controle crus, e devolve as respostas.
func parseOutput(t *testing.T, out string) []decodedResponse {
	t.Helper()
	if !utf8.ValidString(out) {
		t.Fatal("saída não é UTF-8 válido")
	}
	var resps []decodedResponse
	r := bufio.NewReader(strings.NewReader(out))
	for n := 1; ; n++ {
		line, err := r.ReadString('\n')
		if err == io.EOF {
			if line != "" {
				t.Fatalf("linha %d sem \\n no fim", n)
			}
			return resps
		}
		line = strings.TrimSuffix(line, "\n")
		for _, c := range []byte(line) {
			if c < 0x20 {
				t.Fatalf("linha %d tem controle cru 0x%02x", n, c)
			}
		}
		var resp decodedResponse
		dec := json.NewDecoder(strings.NewReader(line))
		if err := dec.Decode(&resp); err != nil {
			t.Fatalf("linha %d não é JSON: %v\n%s", n, err, line)
		}
		if dec.More() {
			t.Fatalf("linha %d tem mais de um objeto: %s", n, line)
		}
		resps = append(resps, resp)
	}
}

// checkRoundTrip faz um put e um get por valor (chave i+1) e confere as
// respostas e os bytes guardados no engine.
func checkRoundTrip(t *testing.T, values []string, encode func(i int, s string) string) {
	t.Helper()
	dir := t.TempDir()
	e := openEngine(t, dir)

	var in strings.Builder
	for i, v := range values {
		fmt.Fprintf(&in, `{"id":%d,"op":"put","key":%d,"value":%s}`+"\n", 2*i, i+1, encode(i, v))
		fmt.Fprintf(&in, `{"id":%d,"op":"get","key":%d}`+"\n", 2*i+1, i+1)
	}
	resps := parseOutput(t, runWorkload(t, e, in.String()))
	if len(resps) != 2*len(values) {
		t.Fatalf("%d respostas, esperado %d", len(resps), 2*len(values))
	}
	for i, v := range values {
		put, get := resps[2*i], resps[2*i+1]
		if put.Status != statusOK {
			t.Errorf("valor %d (%q): put = %+v", i, v, put)
			continue
		}
		if get.Status != statusOK || get.Value == nil || *get.Value != v {
			t.Errorf("valor %d: get devolveu %+v, esperado %q", i, get, v)
		}
		// Os bytes no engine são exatamente os UTF-8 da string.
		stored, ok, err := e.Get(uint64(i + 1))
		if err != nil || !ok || !bytes.Equal(stored, []byte(v)) {
			t.Errorf("valor %d: engine guardou %q (ok=%v, err=%v), esperado %q", i, stored, ok, err, v)
		}
	}

	// Reabrindo o diretório, um segundo workload lê os mesmos valores.
	if err := e.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	e = openEngine(t, dir)
	defer e.Close()
	in.Reset()
	for i := range values {
		fmt.Fprintf(&in, `{"id":%d,"op":"get","key":%d}`+"\n", i, i+1)
	}
	for i, get := range parseOutput(t, runWorkload(t, e, in.String())) {
		if get.Value == nil || *get.Value != values[i] {
			t.Errorf("após reabrir, valor %d: %+v, esperado %q", i, get, values[i])
		}
	}
}

func TestRoundTripStrings(t *testing.T) {
	values := make([]string, len(roundTripStrings))
	for i, c := range roundTripStrings {
		values[i] = c.value
	}
	for _, se := range stringEncoders {
		t.Run(se.name, func(t *testing.T) {
			checkRoundTrip(t, values, func(_ int, s string) string { return se.enc(s) })
		})
	}
}

// Strings aleatórias (semente fixa), cada uma escrita de um dos três jeitos.
func TestRoundTripRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	ranges := [][2]rune{
		{0x00, 0x7f},       // ASCII, com controles
		{0x80, 0x7ff},      // 2 bytes
		{0x2000, 0x206f},   // pontuação geral (U+2028, U+2029...)
		{0x4e00, 0x9fff},   // CJK
		{0xe000, 0xfffd},   // fim do BMP, sem surrogates
		{0x1f300, 0x1faff}, // emojis
		{0x10000, 0x10ffff},
	}
	values := make([]string, 500)
	for i := range values {
		var b strings.Builder
		for n := rng.Intn(64); n > 0; n-- {
			rg := ranges[rng.Intn(len(ranges))]
			b.WriteRune(rg[0] + rune(rng.Intn(int(rg[1]-rg[0]+1))))
		}
		values[i] = b.String()
	}
	checkRoundTrip(t, values, func(i int, s string) string {
		return stringEncoders[i%len(stringEncoders)].enc(s)
	})
}

// Valor de vários MB (linha muito acima de 64 KiB) pelo Run inteiro, com
// sobrescrita, delete e o engine reaberto.
func TestRoundTripMultiMB(t *testing.T) {
	pattern := "abc \"日本\" \\ 😀\n<&>\x00\t"
	big := strings.Repeat(pattern, (8<<20)/len(pattern)+1)    // ~8 MiB
	medium := strings.Repeat("ação ", (3<<20)/len("ação ")+1) // ~3 MiB

	dir := t.TempDir()
	e := openEngine(t, dir)
	input := lines(
		fmt.Sprintf(`{"id":1,"op":"put","key":1,"value":%s}`, goJSON(big)),
		fmt.Sprintf(`{"id":2,"op":"put","key":2,"value":%s}`, asciiJSON(medium)),
		`{"id":3,"op":"get","key":1}`,
		`{"id":4,"op":"get","key":2}`,
		fmt.Sprintf(`{"id":5,"op":"put","key":1,"value":%s}`, rawJSON(medium)),
		`{"id":6,"op":"get","key":1}`,
		`{"id":7,"op":"delete","key":2}`,
		`{"id":8,"op":"get","key":2}`,
		fmt.Sprintf(`{"id":9,"op":"put","key":3,"value":%s}`, rawJSON(big)),
	)
	if len(input) < 16<<20 {
		t.Fatalf("entrada pequena demais: %d bytes", len(input))
	}
	resps := parseOutput(t, runWorkload(t, e, input))

	wantStatus := []string{"ok", "ok", "ok", "ok", "ok", "ok", "ok", "not_found", "ok"}
	wantValue := map[int]string{2: big, 3: medium, 5: medium}
	if len(resps) != len(wantStatus) {
		t.Fatalf("%d respostas, esperado %d", len(resps), len(wantStatus))
	}
	for i, r := range resps {
		if string(r.ID) != fmt.Sprint(i+1) || r.Status != wantStatus[i] {
			t.Errorf("resposta %d = id %s status %s, esperado id %d status %s", i, r.ID, r.Status, i+1, wantStatus[i])
		}
		want, hasValue := wantValue[i]
		switch {
		case hasValue && (r.Value == nil || *r.Value != want):
			t.Errorf("resposta %d: value errado (len %d, esperado %d)", i, lenPtr(r.Value), len(want))
		case !hasValue && r.Value != nil:
			t.Errorf("resposta %d: value inesperado (len %d)", i, len(*r.Value))
		}
	}

	if err := e.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	e = openEngine(t, dir)
	defer e.Close()
	resps = parseOutput(t, runWorkload(t, e, lines(
		`{"id":1,"op":"get","key":1}`,
		`{"id":2,"op":"get","key":2}`,
		`{"id":3,"op":"get","key":3}`,
	)))
	if len(resps) != 3 ||
		resps[0].Value == nil || *resps[0].Value != medium ||
		resps[1].Status != statusNotFound ||
		resps[2].Value == nil || *resps[2].Value != big {
		t.Errorf("após reabrir: respostas erradas (%d respostas)", len(resps))
	}
}

func lenPtr(s *string) int {
	if s == nil {
		return -1
	}
	return len(*s)
}

// UTF-8 inválido e surrogates isolados viram resposta error, nada é gravado
// e o workload segue (decisão documentada em decode.go).
func TestRunInvalidUTF8(t *testing.T) {
	e := openEngine(t, t.TempDir())
	defer e.Close()

	input := lines(
		`{"id":1,"op":"put","key":1,"value":"bom"}`,
		"{\"id\":2,\"op\":\"put\",\"key\":1,\"value\":\"ru\xffim\"}",
		"{\"id\":\"x\xc3\",\"op\":\"get\",\"key\":1}",
		"{\"id\":3,\"op\":\"get\",\"key\":1,\"extra\":\"\xed\xa0\x80\"}",
		`{"id":4,"op":"put","key":1,"value":"a\ud800b"}`,
		`{"id":5,"op":"put","key":1,"value":"\udc00"}`,
		`{"id":6,"op":"get","key":1}`,
		`{"id":7,"op":"put","key":2,"value":"\ufffd \\ud800 \ud83d\ude00"}`,
		`{"id":8,"op":"get","key":2}`,
	)
	want := lines(
		`{"id":1,"status":"ok"}`,
		`{"id":2,"status":"error","message":"linha contém bytes que não são UTF-8 válido"}`,
		`{"id":null,"status":"error","message":"linha contém bytes que não são UTF-8 válido"}`,
		`{"id":3,"status":"error","message":"linha contém bytes que não são UTF-8 válido"}`,
		`{"id":4,"status":"error","message":"campo value contém o escape \\ud800, um surrogate UTF-16 sem par, que não tem representação em UTF-8"}`,
		`{"id":5,"status":"error","message":"campo value contém o escape \\udc00, um surrogate UTF-16 sem par, que não tem representação em UTF-8"}`,
		`{"id":6,"status":"ok","value":"bom"}`,
		`{"id":7,"status":"ok"}`,
		`{"id":8,"status":"ok","value":"� \\ud800 😀"}`,
	)
	got := runWorkload(t, e, input)
	if got != want {
		t.Errorf("saída errada\n got:\n%s\nwant:\n%s", got, want)
	}
	parseOutput(t, got) // e a saída continua UTF-8 válido
}

// A ordem dos campos é sempre id, status, value, message, em todo tipo de
// resposta (o verificador pode comparar texto).
func TestRunFieldOrder(t *testing.T) {
	input := lines(
		`{"op":"put","value":"v","key":1,"id":1}`,
		`{"key":1,"op":"get","id":2}`,
		`{"id":3,"op":"get","key":2}`,
		`{"id":4,"op":"delete","key":1}`,
		`{"id":5,"op":"delete","key":1}`,
		`{"id":6,"op":"scan"}`,
		`não é json`,
		`{"id":7,"op":"verify"}`,
		`{"id":8,"op":"put","key":3,"value":""}`,
		`{"id":9,"op":"get","key":3}`,
	)
	wantKeys := [][]string{
		{"id", "status"},
		{"id", "status", "value"},
		{"id", "status"},
		{"id", "status"},
		{"id", "status"},
		{"id", "status", "message"},
		{"id", "status", "message"},
		{"id", "status", "message"}, // verify falhou (fakeVerifier)
		{"id", "status"},
		{"id", "status", "value"},
	}

	e := openEngine(t, t.TempDir())
	defer e.Close()
	var out bytes.Buffer
	v := fakeVerifier{report: VerifyReport{Error: "CRC divergente"}}
	if err := run(e, v, strings.NewReader(input), &out); err != nil {
		t.Fatalf("run: %v", err)
	}

	outLines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(outLines) != len(wantKeys) {
		t.Fatalf("%d linhas, esperado %d:\n%s", len(outLines), len(wantKeys), out.String())
	}
	for i, line := range outLines {
		if got := objectKeys(t, line); strings.Join(got, ",") != strings.Join(wantKeys[i], ",") {
			t.Errorf("linha %d: campos %v, esperado %v\n%s", i+1, got, wantKeys[i], line)
		}
	}
}

// objectKeys devolve os nomes dos campos de um objeto JSON, na ordem do texto.
func objectKeys(t *testing.T, line string) []string {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(line))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("não é objeto: %s", line)
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatalf("Token: %v", err)
		}
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatalf("Decode: %v", err)
		}
	}
	return keys
}
