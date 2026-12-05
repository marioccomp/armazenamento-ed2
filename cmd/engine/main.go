// Comando engine é a CLI do storage engine (docs/SPEC.md §3):
//
//	engine init     --data-dir DIR
//	engine run      --data-dir DIR --input FILE --output FILE [--sync batch|always|none] [--batch-size N]
//	engine verify   --data-dir DIR
//	engine describe
//
// Logs e diagnósticos vão para stderr; stdout é reservado ao protocolo.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/ed2-ufrrj/ed2-engine/internal/protocol"
	"github.com/ed2-ufrrj/ed2-engine/internal/storage"
)

const usage = `uso:
  engine init     --data-dir DIR
  engine run      --data-dir DIR --input FILE --output FILE [--sync batch|always|none] [--batch-size N]
  engine verify   --data-dir DIR
  engine describe
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run despacha o subcomando e devolve o exit code. Separado de main para testes.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	var err error
	switch args[0] {
	case "init":
		err = cmdInit(args[1:], stderr)
	case "run":
		err = cmdRun(args[1:], stderr)
	case "verify":
		err = cmdVerify(args[1:], stdout, stderr)
	case "describe":
		err = cmdDescribe(stdout)
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "engine: subcomando desconhecido %q\n%s", args[0], usage)
		return 2
	}

	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(stderr, "engine %s: %v\n", args[0], err)
		return 1
	}
	return 0
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func cmdInit(args []string, stderr io.Writer) error {
	fs := newFlagSet("init", stderr)
	dataDir := fs.String("data-dir", "", "diretório de dados")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dataDir == "" {
		return errors.New("--data-dir é obrigatório")
	}
	return storage.Init(*dataDir)
}

func cmdRun(args []string, stderr io.Writer) error {
	fs := newFlagSet("run", stderr)
	dataDir := fs.String("data-dir", "", "diretório de dados")
	input := fs.String("input", "", "arquivo de workload JSONL")
	output := fs.String("output", "", "arquivo de respostas JSONL")
	// Padrão batch: group commit do storage, com Sync antes de cada escrita
	// de respostas no output (ADR-005).
	syncMode := fs.String("sync", "batch", "política de fsync: batch|always|none")
	batchSize := fs.Int("batch-size", 1024, "operações por group commit (--sync batch)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dataDir == "" || *input == "" || *output == "" {
		return errors.New("--data-dir, --input e --output são obrigatórios")
	}
	mode, err := parseSyncMode(*syncMode)
	if err != nil {
		return err
	}
	if *batchSize <= 0 {
		return fmt.Errorf("--batch-size deve ser > 0, recebido %d", *batchSize)
	}
	opts := storage.Options{
		Sync:      mode,
		BatchSize: *batchSize,
		Logf:      log.New(stderr, "storage: ", 0).Printf,
	}
	return runWorkload(*dataDir, *input, *output, opts)
}

// parseSyncMode traduz a flag --sync para o storage (ADR-005):
//   - batch (padrão): SyncBatch, fsync a cada --batch-size escritas e sempre
//     antes de respostas irem para o output (o protocol.Run chama Sync);
//   - always: SyncAlways, fsync a cada escrita;
//   - none: SyncNone, sem fsync nenhum (só para medir; nunca o padrão).
func parseSyncMode(s string) (storage.SyncMode, error) {
	switch s {
	case "batch":
		return storage.SyncBatch, nil
	case "always":
		return storage.SyncAlways, nil
	case "none":
		return storage.SyncNone, nil
	}
	return 0, fmt.Errorf("--sync inválido %q (use batch, always ou none)", s)
}

// runWorkload abre (ou inicializa) o engine em dataDir, processa o workload de
// inputPath e grava as respostas em outputPath.
//
// A ordem importa: o input é aberto primeiro, para que um input inexistente
// não crie nada no disco. O engine e o output são sempre fechados, mesmo
// quando o protocol.Run falha, e todos os erros são devolvidos juntos. É o
// Close do engine que dá o fsync final, então os dados respondidos como "ok"
// só estão garantidos no disco depois dele.
func runWorkload(dataDir, inputPath, outputPath string, opts storage.Options) (err error) {
	in, err := os.Open(inputPath)
	if err != nil {
		return fmt.Errorf("abrindo input: %w", err)
	}
	defer in.Close() // só leitura: o erro do Close não importa

	e, err := openOrInit(dataDir, opts)
	if err != nil {
		return fmt.Errorf("abrindo engine em %s: %w", dataDir, err)
	}
	defer func() {
		if cerr := e.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("fechando engine: %w", cerr))
		}
	}()

	out, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("criando output: %w", err)
	}
	defer func() {
		if cerr := out.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("fechando output: %w", cerr))
		}
	}()

	return protocol.Run(e, in, out)
}

// openOrInit abre o engine e, se o diretório ainda não foi inicializado,
// chama storage.Init e abre de novo. Init nunca apaga dados: se já existe um
// data.log (válido ou não), ele não é recriado.
func openOrInit(dir string, opts storage.Options) (*storage.Engine, error) {
	e, err := storage.Open(dir, opts)
	if !errors.Is(err, storage.ErrNotInitialized) {
		return e, err
	}
	if err := storage.Init(dir); err != nil {
		return nil, err
	}
	return storage.Open(dir, opts)
}

// errVerifyFailed: o relatório já foi impresso em stdout com "ok": false;
// run só precisa devolver exit 1.
var errVerifyFailed = errors.New("log com problemas de integridade (ver relatório em stdout)")

// cmdVerify verifica o data.log sem modificá-lo (docs/SPEC.md §7) e imprime
// o relatório em JSON no stdout. Exit 0 se íntegro, 1 caso contrário.
func cmdVerify(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("verify", stderr)
	dataDir := fs.String("data-dir", "", "diretório de dados")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dataDir == "" {
		return errors.New("--data-dir é obrigatório")
	}
	report, err := storage.VerifyDir(*dataDir)
	if err != nil {
		return err // E/S ou diretório não inicializado: só stderr
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		return err
	}
	if !report.OK {
		return errVerifyFailed
	}
	return nil
}

// description é a saída de `engine describe` (docs/SPEC.md §8).
// Struct em vez de map para manter a ordem dos campos estável.
type description struct {
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Delivery     int      `json:"delivery"`
	Language     string   `json:"language"`
	Architecture string   `json:"architecture"`
	Durability   string   `json:"durability"`
	Integrity    string   `json:"integrity"`
	Operations   []string `json:"operations"`
}

var engineDescription = description{
	Name:         "ed2-engine",
	Version:      "1.0.0",
	Delivery:     1,
	Language:     "go",
	Architecture: "append-only log + in-memory hash index (Bitcask-style)",
	Durability:   "group commit: fsync every batch and before responses reach the output",
	Integrity:    "CRC32-C per record",
	Operations:   []string{"put", "get", "delete", "verify"},
}

func cmdDescribe(stdout io.Writer) error {
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(engineDescription)
}
