package handoff

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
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
	Trap            string `json:"trap,omitempty"`
}

// trapExitCode is what a shell reports for a program that called abort.
const trapExitCode = 128 + 6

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

// The guest can only read the files of the input ZIP. No host directory,
// network, process launcher or environment is attached. The two result files
// stay in staging until the existing handoff transaction publishes them.
func runPortable(ctx context.Context, work *os.Root) error {
	for _, name := range []string{"task.wasm", "inputs.zip"} {
		info, err := work.Stat(name)
		if err != nil {
			return portableStorage
		}
		if !info.Mode().IsRegular() || !validPortableInputSize(name, info.Size()) {
			return portableTooLarge
		}
	}
	module, err := work.ReadFile("task.wasm")
	if err != nil {
		return portableStorage
	}
	project, err := extractPortableProject(work)
	if err != nil {
		return err
	}
	defer project.Close()
	args, err := portableArgs(project)
	if err != nil {
		return err
	}
	output, err := work.OpenFile("result.bin", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return portableStorage
	}
	defer output.Close()
	stdout := portableWriter{dest: output, remaining: maxResultBytes}
	var log bytes.Buffer
	stderr := portableWriter{dest: &log, remaining: 16 << 10}
	config := wazero.NewModuleConfig().WithArgs(append([]string{"task"}, args...)...).
		WithFSConfig(wazero.NewFSConfig().WithFSMount(project.FS(), "/project")).
		WithStdout(&stdout).WithStderr(&stderr).WithStartFunctions().
		WithSysWalltime().WithSysNanotime().WithRandSource(rand.Reader).WithNanosleep(func(ns int64) {
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(ns)):
		}
	})
	if f, err := project.Open("stdin.bin"); err == nil {
		defer f.Close()
		config = config.WithStdin(f)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return portableStorage
	}
	code, release := compiledModules.open(module)
	defer release()
	engine := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithMemoryLimitPages(4096).WithCloseOnContextDone(true).WithCompilationCache(code))
	defer engine.Close(context.Background())
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, engine); err != nil {
		return moduleRejected(err)
	}
	compiled, err := engine.CompileModule(compileWith(ctx), module)
	if err == nil && compiled.ExportedFunctions()["_start"] == nil {
		err = errors.New("it does not export _start")
	}
	var guest api.Module
	if err == nil {
		guest, err = engine.InstantiateModule(ctx, compiled, config)
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err != nil {
		return moduleRejected(err)
	}
	_, err = guest.ExportedFunction("_start").Call(ctx)
	report := portableReport{Stderr: log.String(), StderrTruncated: stderr.truncated}
	var exit *sys.ExitError
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case stdout.err != nil:
		return portableStorage
	case stdout.truncated:
		return resultTooLarge
	case errors.As(err, &exit):
		report.ExitCode = exit.ExitCode()
	case err != nil:
		report.ExitCode, report.Trap = trapExitCode, publicAppError(err)
	}
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	if output.Sync() != nil || work.WriteFile("run.json", data, 0600) != nil {
		return portableStorage
	}
	return nil
}

// extractPortableProject gives the guest ordinary files, because document and
// archive formats are read by seeking.
func extractPortableProject(work *os.Root) (*os.Root, error) {
	input, err := work.Open("inputs.zip")
	if err != nil {
		return nil, portableStorage
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return nil, portableStorage
	}
	archive, err := readPortableProject(input, info.Size())
	if err != nil {
		return nil, err
	}
	const directory = "project"
	if work.Mkdir(directory, 0700) != nil {
		return nil, portableStorage
	}
	project, err := work.OpenRoot(directory)
	if err != nil {
		return nil, portableStorage
	}
	for _, f := range archive.File {
		if err := extractPortableFile(project, f); err != nil {
			project.Close()
			return nil, reason{"failed.extract", "The receiving PC could not extract " + strconv.Quote(f.Name) + " from the input ZIP.", map[string]string{"entry": f.Name}}
		}
	}
	return project, nil
}

func extractPortableFile(project *os.Root, f *zip.File) error {
	if f.Mode().IsDir() {
		return project.MkdirAll(strings.TrimSuffix(f.Name, "/"), 0700)
	}
	if err := project.MkdirAll(path.Dir(f.Name), 0700); err != nil {
		return err
	}
	source, err := f.Open()
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := project.OpenFile(f.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(target, source) // The reader stops at the size in the header.
	return errors.Join(err, target.Close())
}

func readPortableProject(input io.ReaderAt, size int64) (*zip.Reader, error) {
	project, err := zip.NewReader(input, size)
	if err != nil || len(project.File) > 4096 {
		return nil, zipInvalid
	}
	refused := func(rule, note, name string) error {
		name = clip(name, 200)
		return reason{"declined.zip-" + rule, "The input ZIP contains " + strconv.Quote(name) + ", " + note, map[string]string{"entry": name}}
	}
	var expanded uint64
	seen := make(map[string]bool, len(project.File))
	for _, f := range project.File {
		name := strings.TrimSuffix(f.Name, "/")
		key := strings.ToLower(name)
		mode := f.Mode()
		directory := mode.IsDir() && name != "args.json" && name != "stdin.bin"
		switch {
		case slices.ContainsFunc(strings.Split(key, "/"), projects.IsPrivateName):
			return nil, refused("private", "a name reserved for local or private files. Leave this entry out.", f.Name)
		case !artifactPath(name):
			return nil, refused("name", "a path that is not valid on every system. Rename this entry.", f.Name)
		case seen[key]:
			return nil, refused("duplicate", "which differs from another entry only in letter case. Rename one of them.", f.Name)
		case !mode.IsRegular() && !directory:
			return nil, refused("type", "which is not an ordinary file or directory.", f.Name)
		case f.UncompressedSize64 > maxProjectBytes-expanded:
			return nil, zipTooLarge
		}
		expanded += f.UncompressedSize64
		seen[key] = true
	}
	return project, nil
}

func portableArgs(project *os.Root) ([]string, error) {
	data, _, err := atomicfile.ReadRegularAt(project, "args.json", 8<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if errors.Is(err, atomicfile.ErrTooLarge) || errors.Is(err, fs.ErrInvalid) {
		return nil, argsInvalid
	}
	if err != nil {
		return nil, portableStorage
	}
	// Decoding directly into []string turns a JSON null into an empty argument.
	var values []*string
	if json.Unmarshal(data, &values) != nil || values == nil || len(values) > 64 {
		return nil, argsInvalid
	}
	args := make([]string, len(values))
	for i, value := range values {
		if value == nil || strings.ContainsRune(*value, 0) {
			return nil, argsInvalid
		}
		args[i] = *value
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
