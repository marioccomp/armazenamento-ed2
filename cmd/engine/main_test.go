package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ed2-ufrrj/ed2-engine/internal/storage"
)

func TestDescribe(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"describe"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("describe não deveria escrever em stderr: %q", stderr.String())
	}

	var got description
	dec := json.NewDecoder(&stdout)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("saída não é JSON válido: %v", err)
	}
	if !reflect.DeepEqual(got, engineDescription) {
		t.Errorf("describe = %+v, esperado %+v", got, engineDescription)
	}
	if got.Delivery != 1 || got.Name != "ed2-engine" {
		t.Errorf("campos essenciais incorretos: %+v", got)
	}
}

func TestExitCodes(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want int
	}{
		{"sem argumentos", nil, 2},
		{"subcomando desconhecido", []string{"foo"}, 2},
		{"help", []string{"help"}, 0},
		{"init sem data-dir", []string{"init"}, 1},
		{"run sem flags", []string{"run"}, 1},
		{"run sync inválido", []string{"run", "--data-dir", "d", "--input", "i", "--output", "o", "--sync", "xyz"}, 1},
		{"run batch-size inválido", []string{"run", "--data-dir", "d", "--input", "i", "--output", "o", "--batch-size", "0"}, 1},
		{"verify sem data-dir", []string{"verify"}, 1},
		{"flag desconhecida", []string{"init", "--nope"}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if got := run(tt.args, &stdout, &stderr); got != tt.want {
				t.Errorf("exit code = %d, esperado %d (stderr: %q)", got, tt.want, stderr.String())
			}
			if tt.want != 0 && stdout.Len() != 0 {
				t.Errorf("erros não devem ir para stdout: %q", stdout.String())
			}
		})
	}
}

func TestInit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dados")
	for i := 0; i < 2; i++ { // a segunda chamada testa a idempotência
		var stdout, stderr bytes.Buffer
		if code := run([]string{"init", "--data-dir", dir}, &stdout, &stderr); code != 0 {
			t.Fatalf("init #%d: exit code = %d, stderr = %q", i+1, code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("init não deve escrever em stdout: %q", stdout.String())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, storage.LogFileName)); err != nil {
		t.Fatal(err)
	}

	// cabeçalho inválido: erro, sem recriar
	if err := os.WriteFile(filepath.Join(dir, storage.LogFileName), []byte("lixo"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init", "--data-dir", dir}, &stdout, &stderr); code != 1 {
		t.Fatalf("init sobre cabeçalho inválido: exit code = %d, esperado 1", code)
	}
}

func TestUnknownCommandMentionsName(t *testing.T) {
	var stdout, stderr bytes.Buffer
	run([]string{"foo"}, &stdout, &stderr)
	if !strings.Contains(stderr.String(), `"foo"`) {
		t.Errorf("stderr deveria citar o subcomando: %q", stderr.String())
	}
}

// initWithData cria um diretório com alguns registros via storage.
func initWithData(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := storage.Init(dir); err != nil {
		t.Fatal(err)
	}
	e, err := storage.Open(dir, storage.Options{Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	for k := uint64(1); k <= 3; k++ {
		if err := e.Put(k, []byte("valor <&>")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Delete(2); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestVerify(t *testing.T) {
	dir := initWithData(t)

	var stdout, stderr bytes.Buffer
	if code := run([]string{"verify", "--data-dir", dir}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q, stdout = %q", code, stderr.String(), stdout.String())
	}
	var got storage.VerifyReport
	dec := json.NewDecoder(&stdout)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("saída não é JSON válido: %v", err)
	}
	if !got.OK || got.Records != 4 || got.LiveKeys != 2 || got.TailGarbageBytes != 0 {
		t.Fatalf("relatório inesperado: %+v", got)
	}

	// lixo no fim: exit 1, relatório com "ok": false, arquivo intacto
	path := filepath.Join(dir, storage.LogFileName)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte{1, 2, 3})
	f.Close()
	before, _ := os.ReadFile(path)

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "--data-dir", dir}, &stdout, &stderr); code != 1 {
		t.Fatalf("lixo no fim: exit code = %d, esperado 1", code)
	}
	got = storage.VerifyReport{}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("saída não é JSON válido: %v (%q)", err, stdout.String())
	}
	if got.OK || got.TailGarbageBytes != 3 || got.Error == "" {
		t.Fatalf("relatório inesperado: %+v", got)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("verify alterou o data.log")
	}
}

func TestVerifyNotInitialized(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"verify", "--data-dir", t.TempDir()}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, esperado 1", code)
	}
	if stdout.Len() != 0 || stderr.Len() == 0 {
		t.Fatalf("erro deveria ir só para stderr: stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}
}

// A op verify do JSONL usa o Engine.Verify real: ok com log vazio, depois de
// sobrescritas e remoções e depois de reabrir, e o engine verify concorda.
func TestRunVerifyOp(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "dados")
	in1 := writeFile(t, tmp, "in1.jsonl", `{"id":1,"op":"verify"}
{"id":2,"op":"put","key":1,"value":"a"}
{"id":3,"op":"put","key":1,"value":"b"}
{"id":4,"op":"delete","key":1}
{"id":5,"op":"put","key":2,"value":"c"}
{"id":6,"op":"verify"}
`)
	in2 := writeFile(t, tmp, "in2.jsonl", `{"id":7,"op":"verify"}
{"id":8,"op":"get","key":2}
`)
	out := filepath.Join(tmp, "out.jsonl")

	if code, stderr := runEngine(t, dataDir, in1, out); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	want1 := `{"id":1,"status":"ok"}
{"id":2,"status":"ok"}
{"id":3,"status":"ok"}
{"id":4,"status":"ok"}
{"id":5,"status":"ok"}
{"id":6,"status":"ok"}
`
	if got := readFile(t, out); got != want1 {
		t.Fatalf("primeira execução:\n got:\n%s\nwant:\n%s", got, want1)
	}

	if code, stderr := runEngine(t, dataDir, in2, out); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	want2 := `{"id":7,"status":"ok"}
{"id":8,"status":"ok","value":"c"}
`
	if got := readFile(t, out); got != want2 {
		t.Fatalf("depois de reiniciar:\n got:\n%s\nwant:\n%s", got, want2)
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{"verify", "--data-dir", dataDir}, &stdout, &stderr); code != 0 {
		t.Fatalf("engine verify: exit code = %d, stdout = %q", code, stdout.String())
	}
}

// Byte corrompido no meio do data.log (achado da Pessoa C): o run não trunca
// nada, verify, get, put e delete respondem error com o motivo (nunca um valor
// antigo), o exit é 0 e o arquivo fica intacto para o engine verify apontar.
func TestRunCorruptedLogAnswersError(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "dados")
	setup := writeFile(t, tmp, "setup.jsonl", `{"id":1,"op":"put","key":10,"value":"alfa"}
{"id":2,"op":"put","key":20,"value":"beta"}
{"id":3,"op":"put","key":10,"value":"alfa-v2"}
`)
	out := filepath.Join(tmp, "out.jsonl")
	if code, stderr := runEngine(t, dataDir, setup, out); code != 0 {
		t.Fatalf("setup: exit code = %d, stderr = %q", code, stderr)
	}

	path := filepath.Join(dataDir, storage.LogFileName)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b[40] ^= 0xff // dentro do registro 2 (o 1 termina no offset 37)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}

	in := writeFile(t, tmp, "in.jsonl", `{"id":1,"op":"verify"}
{"id":2,"op":"get","key":10}
{"id":3,"op":"put","key":30,"value":"x"}
{"id":4,"op":"delete","key":20}
`)
	code, stderr := runEngine(t, dataDir, in, out)
	if code != 0 {
		t.Fatalf("exit code = %d, esperado 0 (respostas error não são fatais); stderr = %q", code, stderr)
	}
	if !strings.Contains(stderr, "arquivo preservado") {
		t.Errorf("stderr deveria avisar da corrupção: %q", stderr)
	}
	lines := strings.Split(strings.TrimSpace(readFile(t, out)), "\n")
	if len(lines) != 4 {
		t.Fatalf("%d respostas, esperado 4:\n%s", len(lines), readFile(t, out))
	}
	for i, line := range lines {
		var resp struct {
			ID      int     `json:"id"`
			Status  string  `json:"status"`
			Value   *string `json:"value"`
			Message string  `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.ID != i+1 || resp.Status != "error" || resp.Value != nil || !strings.Contains(resp.Message, "offset 37") {
			t.Errorf("resposta %d = %s, esperado error citando o offset 37", i+1, line)
		}
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(after, b) {
		t.Fatal("o run modificou o data.log corrompido")
	}

	var vout, verr bytes.Buffer
	if code := run([]string{"verify", "--data-dir", dataDir}, &vout, &verr); code != 1 {
		t.Fatalf("engine verify: exit code = %d, esperado 1", code)
	}
}

// runEngine executa `engine run` com os argumentos extras e devolve o exit
// code e o stderr. stdout precisa ficar vazio: as respostas vão para o output.
func runEngine(t *testing.T, dataDir, input, output string, extra ...string) (int, string) {
	t.Helper()
	args := append([]string{"run", "--data-dir", dataDir, "--input", input, "--output", output}, extra...)
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	if stdout.Len() != 0 {
		t.Errorf("run não deve escrever em stdout: %q", stdout.String())
	}
	return code, stderr.String()
}

// writeFile grava content em dir/name e devolve o caminho.
func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRunSimpleWorkload(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "dados", "aninhado") // ainda não existe
	input := writeFile(t, tmp, "in.jsonl", `{"id": 1, "op": "put", "key": 91, "value": "abc"}
{"id": 2, "op": "get", "key": 91}
{"id": 3, "op": "delete", "key": 91}
{"id": 4, "op": "get", "key": 91}
`)
	output := filepath.Join(tmp, "out.jsonl")

	code, stderr := runEngine(t, dataDir, input, output)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	want := `{"id":1,"status":"ok"}
{"id":2,"status":"ok","value":"abc"}
{"id":3,"status":"ok"}
{"id":4,"status":"not_found"}
`
	if got := readFile(t, output); got != want {
		t.Errorf("output =\n%s\nesperado\n%s", got, want)
	}
	// run inicializou o diretório sozinho
	if _, err := os.Stat(filepath.Join(dataDir, storage.LogFileName)); err != nil {
		t.Errorf("data.log não foi criado: %v", err)
	}
}

// Duas execuções seguidas no mesmo --data-dir, como os workloads públicos:
// o segundo processo precisa enxergar o que o primeiro gravou.
func TestRunTwoWorkloadsSameDataDir(t *testing.T) {
	for _, mode := range []string{"", "batch", "always", "none"} {
		name := mode
		if name == "" {
			name = "padrão"
		}
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			dataDir := filepath.Join(tmp, "dados")
			var extra []string
			if mode != "" {
				extra = []string{"--sync", mode}
			}

			in1 := writeFile(t, tmp, "w1.jsonl", `{"id":1,"op":"put","key":1,"value":"um"}
{"id":2,"op":"put","key":2,"value":"dois"}
{"id":3,"op":"put","key":3,"value":"três"}
{"id":4,"op":"put","key":18446744073709551615,"value":""}
{"id":5,"op":"put","key":2,"value":"dois de novo"}
{"id":6,"op":"delete","key":3}
`)
			out1 := filepath.Join(tmp, "o1.jsonl")
			if code, stderr := runEngine(t, dataDir, in1, out1, extra...); code != 0 {
				t.Fatalf("workload 1: exit code = %d, stderr = %q", code, stderr)
			}
			if got := strings.Count(readFile(t, out1), `"status":"ok"`); got != 6 {
				t.Errorf("workload 1: %d respostas ok, esperado 6:\n%s", got, readFile(t, out1))
			}

			in2 := writeFile(t, tmp, "w2.jsonl", `{"id":10,"op":"get","key":1}
{"id":11,"op":"get","key":2}
{"id":12,"op":"get","key":3}
{"id":13,"op":"get","key":18446744073709551615}
{"id":14,"op":"put","key":4,"value":"quatro"}
`)
			out2 := filepath.Join(tmp, "o2.jsonl")
			if code, stderr := runEngine(t, dataDir, in2, out2, extra...); code != 0 {
				t.Fatalf("workload 2: exit code = %d, stderr = %q", code, stderr)
			}
			want := `{"id":10,"status":"ok","value":"um"}
{"id":11,"status":"ok","value":"dois de novo"}
{"id":12,"status":"not_found"}
{"id":13,"status":"ok","value":""}
{"id":14,"status":"ok"}
`
			if got := readFile(t, out2); got != want {
				t.Errorf("workload 2 =\n%s\nesperado\n%s", got, want)
			}

			// e o que o segundo gravou também persiste
			e, err := storage.Open(dataDir, storage.Options{Logf: t.Logf})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if v, ok, err := e.Get(4); err != nil || !ok || string(v) != "quatro" {
				t.Errorf("Get(4) = %q, %v, %v", v, ok, err)
			}
			if e.Len() != 4 {
				t.Errorf("Len = %d, esperado 4", e.Len())
			}
		})
	}
}

// Respostas "error" fazem parte do workload processado: exit code 0.
func TestRunErrorResponsesExitZero(t *testing.T) {
	tmp := t.TempDir()
	input := writeFile(t, tmp, "in.jsonl", `{"id":1,"op":"put","key":1,"value":"a"}
isto não é json
{"id":2,"op":"nope","key":1}
{"id":3,"op":"get","key":-1}
{"id":4,"op":"get","key":1}
`)
	output := filepath.Join(tmp, "out.jsonl")
	code, stderr := runEngine(t, filepath.Join(tmp, "dados"), input, output)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(readFile(t, output), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("%d respostas, esperado 5:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, wantStatus := range []string{"ok", "error", "error", "error", "ok"} {
		var r struct{ Status string }
		if err := json.Unmarshal([]byte(lines[i]), &r); err != nil {
			t.Fatalf("linha %d não é JSON: %v", i+1, err)
		}
		if r.Status != wantStatus {
			t.Errorf("linha %d: status %q, esperado %q", i+1, r.Status, wantStatus)
		}
	}
	if lines[4] != `{"id":4,"status":"ok","value":"a"}` {
		t.Errorf("última resposta = %s", lines[4])
	}
}

// Rodar de novo com o mesmo --output sobrescreve o arquivo (não acrescenta).
func TestRunOverwritesOutput(t *testing.T) {
	tmp := t.TempDir()
	output := writeFile(t, tmp, "out.jsonl", "conteúdo antigo que precisa sumir\n")
	input := writeFile(t, tmp, "in.jsonl", `{"id":1,"op":"get","key":7}`) // sem \n final
	if code, stderr := runEngine(t, filepath.Join(tmp, "dados"), input, output); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if got, want := readFile(t, output), "{\"id\":1,\"status\":\"not_found\"}\n"; got != want {
		t.Errorf("output = %q, esperado %q", got, want)
	}
}

func TestRunEmptyInput(t *testing.T) {
	tmp := t.TempDir()
	input := writeFile(t, tmp, "in.jsonl", "")
	output := filepath.Join(tmp, "out.jsonl")
	if code, stderr := runEngine(t, filepath.Join(tmp, "dados"), input, output); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if got := readFile(t, output); got != "" {
		t.Errorf("output = %q, esperado vazio", got)
	}
}

// Input inexistente é erro fatal e não cria nada no disco.
func TestRunMissingInput(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "dados")
	output := filepath.Join(tmp, "out.jsonl")
	code, stderr := runEngine(t, dataDir, filepath.Join(tmp, "nao-existe.jsonl"), output)
	if code == 0 {
		t.Fatal("exit code = 0, esperado erro")
	}
	if !strings.Contains(stderr, "input") {
		t.Errorf("stderr deveria explicar o erro: %q", stderr)
	}
	for _, p := range []string{dataDir, output} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s não deveria existir (err = %v)", p, err)
		}
	}
}

// Um data.log com cabeçalho inválido é erro fatal, e o arquivo fica intacto:
// o run nunca reinicializa nem apaga dados.
func TestRunCorruptHeaderKeepsData(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "dados")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := writeFile(t, dataDir, storage.LogFileName, "isto não é um cabeçalho válido")
	input := writeFile(t, tmp, "in.jsonl", `{"id":1,"op":"put","key":1,"value":"a"}`+"\n")

	code, stderr := runEngine(t, dataDir, input, filepath.Join(tmp, "out.jsonl"))
	if code == 0 {
		t.Fatal("exit code = 0, esperado erro")
	}
	if !strings.Contains(stderr, "engine") {
		t.Errorf("stderr deveria explicar o erro: %q", stderr)
	}
	if got := readFile(t, logPath); got != "isto não é um cabeçalho válido" {
		t.Errorf("data.log foi alterado: %q", got)
	}
}

// Output impossível de criar: erro fatal, e o engine é fechado mesmo assim
// (o diretório continua utilizável por uma execução seguinte).
func TestRunOutputNotCreatable(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "dados")
	input := writeFile(t, tmp, "in.jsonl", `{"id":1,"op":"put","key":1,"value":"a"}`+"\n")

	code, stderr := runEngine(t, dataDir, input, filepath.Join(tmp, "sem-pasta", "out.jsonl"))
	if code == 0 {
		t.Fatal("exit code = 0, esperado erro")
	}
	if !strings.Contains(stderr, "output") {
		t.Errorf("stderr deveria explicar o erro: %q", stderr)
	}

	output := filepath.Join(tmp, "out.jsonl")
	if code, stderr := runEngine(t, dataDir, input, output); code != 0 {
		t.Fatalf("segunda execução: exit code = %d, stderr = %q", code, stderr)
	}
	if got := readFile(t, output); got != "{\"id\":1,\"status\":\"ok\"}\n" {
		t.Errorf("output = %q", got)
	}
}

// Erro de leitura no meio do Run (aqui, o input é um diretório): exit ≠ 0,
// mensagem do protocolo em stderr, e engine e output fechados.
func TestRunReadErrorIsFatal(t *testing.T) {
	tmp := t.TempDir()
	inputDir := filepath.Join(tmp, "input-e-pasta")
	if err := os.Mkdir(inputDir, 0o755); err != nil {
		t.Fatal(err)
	}
	code, stderr := runEngine(t, filepath.Join(tmp, "dados"), inputDir, filepath.Join(tmp, "out.jsonl"))
	if code == 0 {
		t.Fatal("exit code = 0, esperado erro")
	}
	if !strings.Contains(stderr, "protocolo") && !strings.Contains(stderr, "input") {
		t.Errorf("stderr deveria explicar o erro: %q", stderr)
	}
}

func TestParseSyncMode(t *testing.T) {
	tests := []struct {
		in      string
		want    storage.SyncMode
		wantErr bool
	}{
		{"always", storage.SyncAlways, false},
		{"batch", storage.SyncBatch, false},
		{"none", storage.SyncNone, false},
		{"", 0, true},
		{"ALWAYS", 0, true},
		{"xyz", 0, true},
	}
	for _, tt := range tests {
		got, err := parseSyncMode(tt.in)
		if (err != nil) != tt.wantErr || (!tt.wantErr && got != tt.want) {
			t.Errorf("parseSyncMode(%q) = %v, %v", tt.in, got, err)
		}
	}
}
