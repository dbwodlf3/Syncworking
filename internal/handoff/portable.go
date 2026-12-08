package handoff

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

const (
	maxModuleBytes  = 32 << 20
	maxArchiveBytes = 64 << 20
	maxProjectBytes = 128 << 20
	maxResultBytes  = 64 << 20
)

func portableProgram() Program {
	return Program{Name: "wasi", portable: true, Tags: []string{"cpu", "wasi"}, TimeoutSeconds: 300,
		Description:  "Run a WASI Preview 1 project tool or test on this PC. Supply task.wasm and inputs.zip (read-only /project, optional args.json string array and stdin.bin). Read result.bin for stdout and run.json for exit_code and stderr.",
		ProgramFiles: ProgramFiles{Inputs: []string{"inputs.zip", "task.wasm"}, Outputs: []string{"result.bin", "run.json"}}}
}

type portableReport struct {
	ExitCode        uint32 `json:"exit_code"`
	Stderr          string `json:"stderr"`
	StderrTruncated bool   `json:"stderr_truncated,omitempty"`
}

var (
	errPortableStorage = errors.New("The receiving PC could not read or write the portable job's staging files.")
	errPortableInputs  = errors.New("The portable job requires a module up to 32 MiB and an input ZIP up to 64 MiB.")
)

func validPortableInputSize(name string, size int64) bool {
	switch name {
	case "task.wasm":
		return size >= 0 && size <= maxModuleBytes
	case "inputs.zip":
		return size >= 0 && size <= maxArchiveBytes
	default:
		return false
	}
}

// The guest can only read the input ZIP. No host directory, network, process
// launcher or environment is attached. The two result files stay in staging
// until the existing handoff transaction publishes them.
func runPortable(ctx context.Context, work *os.Root) error {
	for _, name := range []string{"task.wasm", "inputs.zip"} {
		info, err := work.Stat(name)
		if err != nil || !info.Mode().IsRegular() || !validPortableInputSize(name, info.Size()) {
			return errPortableInputs
		}
	}
	module, err := work.ReadFile("task.wasm")
	if err != nil {
		return errors.New("The receiving PC could not read the portable module.")
	}
	input, err := work.Open("inputs.zip")
	if err != nil {
		return errors.New("The receiving PC could not open the input ZIP.")
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return errPortableStorage
	}
	project, err := readPortableProject(input, info.Size())
	if err != nil {
		return err
	}
	args, err := portableArgs(project)
	if err != nil {
		return err
	}

	output, err := work.OpenFile("result.bin", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errPortableStorage
	}
	defer output.Close()
	stdout := portableWriter{dest: output, remaining: maxResultBytes}
	var log bytes.Buffer
	stderr := portableWriter{dest: &log, remaining: 16 << 10}
	config := wazero.NewModuleConfig().WithArgs(append([]string{"task"}, args...)...).
		WithFSConfig(wazero.NewFSConfig().WithFSMount(project, "/project")).
		WithStdout(&stdout).WithStderr(&stderr)
	if f, err := project.Open("stdin.bin"); err == nil {
		defer f.Close()
		config = config.WithStdin(f)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return errors.New("Could not read stdin.bin from the input ZIP.")
	}
	engine := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithMemoryLimitPages(4096).WithCloseOnContextDone(true))
	defer engine.Close(context.Background())
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, engine); err != nil {
		return errors.New("The receiving PC could not initialize WASI.")
	}
	compiled, err := engine.CompileModule(ctx, module)
	if err != nil || compiled.ExportedFunctions()["_start"] == nil {
		return errors.New("Supply a valid WASI command module exporting _start.")
	}
	_, err = engine.InstantiateModule(ctx, compiled, config)
	report := portableReport{Stderr: log.String(), StderrTruncated: stderr.truncated}
	var exit *sys.ExitError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case stdout.err != nil:
		return errPortableStorage
	case stdout.truncated:
		return errors.New("The portable tool exceeded its 64 MiB result limit.")
	case errors.As(err, &exit):
		report.ExitCode = exit.ExitCode()
	case err != nil:
		return errors.New("The portable tool trapped or requested an unavailable host function.")
	}
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	if err := output.Sync(); err != nil {
		return errPortableStorage
	}
	if err := work.WriteFile("run.json", data, 0600); err != nil {
		return errPortableStorage
	}
	return nil
}

func readPortableProject(input io.ReaderAt, size int64) (*zip.Reader, error) {
	project, err := zip.NewReader(input, size)
	if err != nil || len(project.File) > 4096 {
		return nil, errors.New("Supply a valid input ZIP with up to 4096 entries.")
	}
	var expanded uint64
	seen := make(map[string]bool, len(project.File))
	for _, f := range project.File {
		name := strings.TrimSuffix(f.Name, "/")
		key := strings.ToLower(name)
		mode := f.Mode()
		directory := mode.IsDir() && name != "args.json" && name != "stdin.bin"
		if !artifactPath(name) || seen[key] || (!mode.IsRegular() && !directory) || f.UncompressedSize64 > maxProjectBytes-expanded {
			return nil, errors.New("The input ZIP must contain distinct portable project paths and up to 128 MiB of file data.")
		}
		expanded += f.UncompressedSize64
		seen[key] = true
	}
	return project, nil
}

func portableArgs(project fs.FS) ([]string, error) {
	f, err := project.Open("args.json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("Could not read args.json from the input ZIP.")
	}
	defer f.Close()
	const limit = 8 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	var args []string
	if err != nil || len(data) > limit || json.Unmarshal(data, &args) != nil || args == nil || len(args) > 64 {
		return nil, errors.New("args.json must contain up to 64 argument strings within 8 KiB.")
	}
	return args, nil
}

type portableWriter struct {
	dest      io.Writer
	remaining int
	truncated bool
	err       error
}

func (w *portableWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n := min(w.remaining, len(p))
	if n > 0 {
		written, err := w.dest.Write(p[:n])
		w.remaining -= written
		if err == nil && written != n {
			err = io.ErrShortWrite
		}
		if err != nil {
			w.err = err
			return written, err
		}
	}
	if n < len(p) {
		w.truncated = true
	}
	return len(p), nil
}
