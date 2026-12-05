package protocol

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/ed2-ufrrj/ed2-engine/internal/record"
	"github.com/ed2-ufrrj/ed2-engine/internal/storage"
)

// openEngine cria e abre um engine real num diretório temporário.
func openEngine(t *testing.T, dir string) *storage.Engine {
	t.Helper()
	if err := storage.Init(dir); err != nil {
		t.Fatalf("Init: %v", err)
	}
	e, err := storage.Open(dir, storage.Options{Sync: storage.SyncNone, Logf: t.Logf})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return e
}

// runWorkload roda Run com o engine e devolve a saída.
func runWorkload(t *testing.T, e *storage.Engine, input string) string {
	t.Helper()
	var out bytes.Buffer
	if err := Run(e, strings.NewReader(input), &out); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return out.String()
}

// lines junta as linhas com \n, inclusive no fim (como sai do encoder).
func lines(ls ...string) string {
	if len(ls) == 0 {
		return ""
	}
	return strings.Join(ls, "\n") + "\n"
}

func TestRunWorkloads(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			"exemplo do enunciado",
			lines(
				`{"id": 1, "op": "put", "key": 91, "value": "abc"}`,
				`{"id": 2, "op": "get", "key": 91}`,
				`{"id": 3, "op": "delete", "key": 91}`,
				`{"id": 4, "op": "get", "key": 91}`,
			),
			lines(
				`{"id":1,"status":"ok"}`,
				`{"id":2,"status":"ok","value":"abc"}`,
				`{"id":3,"status":"ok"}`,
				`{"id":4,"status":"not_found"}`,
			),
		},
		{
			"sobrescrita",
			lines(
				`{"id":1,"op":"put","key":7,"value":"a"}`,
				`{"id":2,"op":"put","key":7,"value":"bb"}`,
				`{"id":3,"op":"get","key":7}`,
			),
			lines(
				`{"id":1,"status":"ok"}`,
				`{"id":2,"status":"ok"}`,
				`{"id":3,"status":"ok","value":"bb"}`,
			),
		},
		{
			"get de inexistente",
			lines(`{"id":1,"op":"get","key":42}`),
			lines(`{"id":1,"status":"not_found"}`),
		},
		{
			"delete de inexistente",
			lines(
				`{"id":1,"op":"delete","key":42}`,
				`{"id":2,"op":"put","key":1,"value":"x"}`,
				`{"id":3,"op":"delete","key":1}`,
				`{"id":4,"op":"delete","key":1}`,
			),
			lines(
				`{"id":1,"status":"not_found"}`,
				`{"id":2,"status":"ok"}`,
				`{"id":3,"status":"ok"}`,
				`{"id":4,"status":"not_found"}`,
			),
		},
		{
			"reinserção após delete",
			lines(
				`{"id":1,"op":"put","key":5,"value":"velho"}`,
				`{"id":2,"op":"delete","key":5}`,
				`{"id":3,"op":"put","key":5,"value":"novo"}`,
				`{"id":4,"op":"get","key":5}`,
			),
			lines(
				`{"id":1,"status":"ok"}`,
				`{"id":2,"status":"ok"}`,
				`{"id":3,"status":"ok"}`,
				`{"id":4,"status":"ok","value":"novo"}`,
			),
		},
		{
			"valor vazio sai na resposta",
			lines(
				`{"id":1,"op":"put","key":3,"value":""}`,
				`{"id":2,"op":"get","key":3}`,
			),
			lines(
				`{"id":1,"status":"ok"}`,
				`{"id":2,"status":"ok","value":""}`,
			),
		},
		{
			"chaves 0 e máxima",
			lines(
				`{"id":1,"op":"put","key":0,"value":"zero"}`,
				`{"id":2,"op":"put","key":18446744073709551615,"value":"max"}`,
				`{"id":3,"op":"get","key":0}`,
				`{"id":4,"op":"get","key":18446744073709551615}`,
				`{"id":5,"op":"get","key":18446744073709551614}`,
			),
			lines(
				`{"id":1,"status":"ok"}`,
				`{"id":2,"status":"ok"}`,
				`{"id":3,"status":"ok","value":"zero"}`,
				`{"id":4,"status":"ok","value":"max"}`,
				`{"id":5,"status":"not_found"}`,
			),
		},
		{
			"erros no meio do workload não derrubam as linhas seguintes",
			lines(
				`{"id":1,"op":"put","key":1,"value":"a"}`,
				`{"id":2,"op":"scan","key":1}`,
				`{"id":3,"op":"get","key":1}`,
				`isto não é json`,
				`{"id":4,"op":"put","key":-1,"value":"x"}`,
				`{"id":5,"op":"put","key":2}`,
				`{"id":6,"op":"get","key":1}`,
			),
			lines(
				`{"id":1,"status":"ok"}`,
				`{"id":2,"status":"error","message":"op desconhecida: \"scan\""}`,
				`{"id":3,"status":"ok","value":"a"}`,
				`{"id":null,"status":"error","message":"linha não é um objeto JSON"}`,
				`{"id":4,"status":"error","message":"campo key negativo (-1): deve estar entre 0 e 18446744073709551615"}`,
				`{"id":5,"status":"error","message":"campo value ausente na op put"}`,
				`{"id":6,"status":"ok","value":"a"}`,
			),
		},
		{
			"op com erro não altera o estado",
			lines(
				`{"id":1,"op":"put","key":1,"value":"a"}`,
				`{"id":2,"op":"put","key":1,"value":5}`,
				`{"id":3,"op":"get","key":1}`,
			),
			lines(
				`{"id":1,"status":"ok"}`,
				`{"id":2,"status":"error","message":"campo value deve ser string"}`,
				`{"id":3,"status":"ok","value":"a"}`,
			),
		},
		{
			"verify (stub)",
			lines(
				`{"id":1,"op":"put","key":1,"value":"a"}`,
				`{"id":2,"op":"verify"}`,
			),
			lines(
				`{"id":1,"status":"ok"}`,
				`{"id":2,"status":"ok"}`,
			),
		},
		{
			"id string e id grande ecoados como vieram",
			lines(
				`{"id":"a-1","op":"put","key":1,"value":"v"}`,
				`{"id":123456789012345678901234567890,"op":"get","key":1}`,
			),
			lines(
				`{"id":"a-1","status":"ok"}`,
				`{"id":123456789012345678901234567890,"status":"ok","value":"v"}`,
			),
		},
		{
			"última linha sem \\n",
			`{"id":1,"op":"put","key":1,"value":"a"}` + "\n" + `{"id":2,"op":"get","key":1}`,
			lines(
				`{"id":1,"status":"ok"}`,
				`{"id":2,"status":"ok","value":"a"}`,
			),
		},
		{
			"linhas com \\r\\n",
			"{\"id\":1,\"op\":\"put\",\"key\":1,\"value\":\"a\"}\r\n{\"id\":2,\"op\":\"get\",\"key\":1}\r\n",
			lines(
				`{"id":1,"status":"ok"}`,
				`{"id":2,"status":"ok","value":"a"}`,
			),
		},
		{
			"linhas em branco ignoradas",
			"\n   \n" + `{"id":1,"op":"get","key":1}` + "\n\t\r\n\n" + `{"id":2,"op":"get","key":2}` + "\n\n",
			lines(
				`{"id":1,"status":"not_found"}`,
				`{"id":2,"status":"not_found"}`,
			),
		},
		{
			"entrada vazia",
			"",
			"",
		},
		{
			"<, > e & saem literais",
			lines(
				`{"id":1,"op":"put","key":1,"value":"<a & b>"}`,
				`{"id":2,"op":"get","key":1}`,
			),
			lines(
				`{"id":1,"status":"ok"}`,
				`{"id":2,"status":"ok","value":"<a & b>"}`,
			),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := openEngine(t, t.TempDir())
			defer e.Close()
			if got := runWorkload(t, e, tt.input); got != tt.want {
				t.Errorf("saída errada\n got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

// Linha bem maior que 64 KiB (limite do bufio.Scanner padrão).
func TestRunLongLine(t *testing.T) {
	e := openEngine(t, t.TempDir())
	defer e.Close()

	big := strings.Repeat("x", 1<<20)
	input := lines(
		fmt.Sprintf(`{"id":1,"op":"put","key":9,"value":%q}`, big),
		`{"id":2,"op":"get","key":9}`,
	)
	want := lines(
		`{"id":1,"status":"ok"}`,
		fmt.Sprintf(`{"id":2,"status":"ok","value":%q}`, big),
	)
	if got := runWorkload(t, e, input); got != want {
		t.Errorf("saída errada (len got=%d, want=%d)", len(got), len(want))
	}
}

// O segundo workload, com o engine reaberto no mesmo diretório, enxerga o
// que o primeiro gravou (é o que os workloads públicos fazem).
func TestRunPersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()

	e := openEngine(t, dir)
	runWorkload(t, e, lines(
		`{"id":1,"op":"put","key":1,"value":"um"}`,
		`{"id":2,"op":"put","key":2,"value":"dois"}`,
		`{"id":3,"op":"delete","key":2}`,
	))
	if err := e.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	e = openEngine(t, dir)
	defer e.Close()
	got := runWorkload(t, e, lines(
		`{"id":1,"op":"get","key":1}`,
		`{"id":2,"op":"get","key":2}`,
	))
	want := lines(
		`{"id":1,"status":"ok","value":"um"}`,
		`{"id":2,"status":"not_found"}`,
	)
	if got != want {
		t.Errorf("saída errada\n got:\n%s\nwant:\n%s", got, want)
	}
}

// fakeStore simula o engine para os casos de erro que não dá para provocar
// com o engine real de forma barata.
type fakeStore struct {
	putErr error
	getErr error
	delErr error
	puts   int
}

func (f *fakeStore) Put(uint64, []byte) error {
	f.puts++
	return f.putErr
}
func (f *fakeStore) Get(uint64) ([]byte, bool, error) { return nil, false, f.getErr }
func (f *fakeStore) Delete(uint64) (bool, error)      { return false, f.delErr }

type fakeVerifier struct {
	report VerifyReport
	err    error
}

func (f fakeVerifier) Verify() (VerifyReport, error) { return f.report, f.err }

// stubVerifier sempre responde que o log está íntegro, para os testes que não
// tratam de verify.
type stubVerifier struct{}

func (stubVerifier) Verify() (VerifyReport, error) { return VerifyReport{OK: true}, nil }

// Valor grande demais é erro da operação: responde error e segue.
func TestRunValueTooLargeContinues(t *testing.T) {
	s := &fakeStore{putErr: record.ErrValueTooLarge}
	var out bytes.Buffer
	input := lines(
		`{"id":1,"op":"put","key":1,"value":"abc"}`,
		`{"id":2,"op":"get","key":1}`,
	)
	if err := run(s, stubVerifier{}, strings.NewReader(input), &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	want := lines(
		fmt.Sprintf(`{"id":1,"status":"error","message":"value com 3 bytes excede o limite de %d bytes"}`, record.MaxValueSize),
		`{"id":2,"status":"not_found"}`,
	)
	if got := out.String(); got != want {
		t.Errorf("saída errada\n got:\n%s\nwant:\n%s", got, want)
	}
}

// O mesmo com o engine real, que recusa o valor sem escrever nada.
// Monta o valor direto (sem JSON) porque a linha teria mais de 64 MiB.
func TestRunValueTooLargeRealEngine(t *testing.T) {
	if testing.Short() {
		t.Skip("aloca mais de 64 MiB")
	}
	e := openEngine(t, t.TempDir())
	defer e.Close()

	resp, err := handleLine(e, stubVerifier{}, []byte(`{"id":1,"op":"put","key":1,"value":"`+
		strings.Repeat("a", record.MaxValueSize+1)+`"}`))
	if err != nil {
		t.Fatalf("handleLine: %v", err)
	}
	if resp.Status != statusError || !strings.Contains(resp.Message, "excede o limite") {
		t.Errorf("resposta = %+v, quer erro de limite", resp)
	}
	// O engine continua utilizável.
	got := runWorkload(t, e, lines(
		`{"id":2,"op":"put","key":1,"value":"ok"}`,
		`{"id":3,"op":"get","key":1}`,
	))
	want := lines(`{"id":2,"status":"ok"}`, `{"id":3,"status":"ok","value":"ok"}`)
	if got != want {
		t.Errorf("saída errada\n got:\n%s\nwant:\n%s", got, want)
	}
}

// Erro de E/S do engine para o Run, mas as respostas anteriores saem.
func TestRunEngineIOErrorStops(t *testing.T) {
	ioErr := errors.New("disco cheio")
	tests := []struct {
		name string
		s    *fakeStore
		v    verifier
		op   string
	}{
		{"put", &fakeStore{putErr: ioErr}, stubVerifier{}, `{"id":2,"op":"put","key":1,"value":"x"}`},
		{"get", &fakeStore{getErr: ioErr}, stubVerifier{}, `{"id":2,"op":"get","key":1}`},
		{"delete", &fakeStore{delErr: ioErr}, stubVerifier{}, `{"id":2,"op":"delete","key":1}`},
		{"verify", &fakeStore{}, fakeVerifier{err: ioErr}, `{"id":2,"op":"verify"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			input := lines(
				`{"id":1,"op":"nada"}`,
				tt.op,
				`{"id":3,"op":"get","key":1}`,
			)
			err := run(tt.s, tt.v, strings.NewReader(input), &out)
			if !errors.Is(err, ioErr) {
				t.Fatalf("err = %v, quer %v", err, ioErr)
			}
			if !strings.Contains(err.Error(), "linha 2") {
				t.Errorf("erro sem o número da linha: %v", err)
			}
			want := lines(`{"id":1,"status":"error","message":"op desconhecida: \"nada\""}`)
			if got := out.String(); got != want {
				t.Errorf("saída errada\n got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// Engine fechado é erro fatal (ErrClosed), não resposta.
func TestRunClosedEngine(t *testing.T) {
	e := openEngine(t, t.TempDir())
	e.Close()
	var out bytes.Buffer
	err := Run(e, strings.NewReader(`{"id":1,"op":"get","key":1}`), &out)
	if !errors.Is(err, storage.ErrClosed) {
		t.Fatalf("err = %v, quer ErrClosed", err)
	}
}

// Verify que encontra problema responde error e segue.
func TestRunVerifyReportsCorruption(t *testing.T) {
	var out bytes.Buffer
	v := fakeVerifier{report: VerifyReport{OK: false, Error: "CRC divergente no offset 32"}}
	input := lines(`{"id":1,"op":"verify"}`, `{"id":2,"op":"get","key":1}`)
	if err := run(&fakeStore{}, v, strings.NewReader(input), &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	want := lines(
		`{"id":1,"status":"error","message":"CRC divergente no offset 32"}`,
		`{"id":2,"status":"not_found"}`,
	)
	if got := out.String(); got != want {
		t.Errorf("saída errada\n got:\n%s\nwant:\n%s", got, want)
	}
}

// Erro de leitura do input para o Run, mas as respostas já geradas saem
// (o Flush roda no caminho de erro).
func TestRunReadErrorFlushes(t *testing.T) {
	readErr := errors.New("falha de leitura")
	in := io.MultiReader(
		strings.NewReader(lines(`{"id":1,"op":"get","key":1}`)),
		iotest.ErrReader(readErr),
	)
	var out bytes.Buffer
	err := run(&fakeStore{}, stubVerifier{}, in, &out)
	if !errors.Is(err, readErr) {
		t.Fatalf("err = %v, quer %v", err, readErr)
	}
	if got, want := out.String(), lines(`{"id":1,"status":"not_found"}`); got != want {
		t.Errorf("saída errada\n got:\n%s\nwant:\n%s", got, want)
	}
}

// failWriter falha depois de aceitar n bytes.
type failWriter struct {
	n   int
	err error
}

func (w *failWriter) Write(p []byte) (int, error) {
	if len(p) > w.n {
		k := w.n
		w.n = 0
		return k, w.err
	}
	w.n -= len(p)
	return len(p), nil
}

// Erro na escrita do output é fatal.
func TestRunWriteError(t *testing.T) {
	writeErr := errors.New("sem espaço no output")

	t.Run("no flush final", func(t *testing.T) {
		w := &failWriter{err: writeErr}
		err := run(&fakeStore{}, stubVerifier{}, strings.NewReader(`{"id":1,"op":"get","key":1}`), w)
		if !errors.Is(err, writeErr) {
			t.Fatalf("err = %v, quer %v", err, writeErr)
		}
	})

	t.Run("no meio do workload", func(t *testing.T) {
		// Respostas suficientes para encher o buffer de escrita várias vezes;
		// o Run tem de parar logo depois da falha, sem ler o resto.
		var in strings.Builder
		for i := 0; i < 20000; i++ {
			fmt.Fprintf(&in, `{"id":%d,"op":"put","key":%d,"value":"v"}`+"\n", i, i)
		}
		s := &fakeStore{}
		w := &failWriter{err: writeErr}
		err := run(s, stubVerifier{}, strings.NewReader(in.String()), w)
		if !errors.Is(err, writeErr) {
			t.Fatalf("err = %v, quer %v", err, writeErr)
		}
		if s.puts >= 20000 {
			t.Errorf("Run seguiu executando depois da falha de escrita (%d puts)", s.puts)
		}
	})
}
