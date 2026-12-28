package desktop

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func exercisePortableWork(t *testing.T, client *mcp.ClientSession, root string) {
	t.Helper()
	run := func(t *testing.T, module string, files map[string]string, exit uint32) string {
		t.Helper()
		var worker string
		awaitPeerFor(t, 2*time.Minute, "portable receiver", func() bool {
			var offers handoff.Workers
			mcpCall(t, client, "list_workers", handoff.WorkerFilter{ReadyRemoteOnly: true, NoRemoteAI: true}, &offers)
			for _, w := range offers.Workers {
				if w.Service == "compute.wasi" && !w.Local && w.DeviceID != "" {
					worker = w.ID
					return true
				}
			}
			return false
		})
		var nonce [16]byte
		rand.Read(nonce[:])
		key := hex.EncodeToString(nonce[:])
		dir, err := os.MkdirTemp(root, "portable-")
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(module)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "task.wasm"), data, 0600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "inputs.zip"))
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		for name, source := range files {
			entry, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := entry.Write([]byte(source)); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		var job handoff.Job
		mcpCall(t, client, "request_handoff", handoff.Request{RequestKey: key, Agent: "Editor", Title: "Run project tool",
			WorkerID: worker, Service: "compute.wasi", IfReady: true, Instructions: "Execute the tool and return the result.", Requirements: "WASI",
			InputPaths: []string{filepath.Base(dir) + "/task.wasm", filepath.Base(dir) + "/inputs.zip"}}, &job)
		awaitPeerFor(t, 3*time.Minute, "verified portable job results", func() bool {
			var d handoff.Detail
			mcpCall(t, client, "get_handoff", handoff.Lookup{ID: job.ID, Verify: "outputs"}, &d)
			if d.Report.Status == "declined" {
				t.Fatal(d.Report.Note)
			}
			return d.Report.Status == "completed" && d.Delivery != nil && d.Verification != nil && d.Verification.AllReady
		})
		resultDir := filepath.Join(root, "handoffs", job.ID)
		report, err := os.ReadFile(filepath.Join(resultDir, "run.json"))
		var status struct {
			ExitCode *uint32 `json:"exit_code"`
		}
		if err != nil || json.Unmarshal(report, &status) != nil || status.ExitCode == nil || *status.ExitCode != exit {
			t.Fatalf("wanted exit %d, received %s (%v)", exit, report, err)
		}
		out, err := os.ReadFile(filepath.Join(resultDir, "result.bin"))
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}

	t.Run("TypeScript-build", func(t *testing.T) {
		compiler := os.Getenv("SYNCWORKING_TEST_WASI_ESBUILD")
		if compiler == "" {
			t.Skip("set SYNCWORKING_TEST_WASI_ESBUILD to the WASI build of the esbuild CLI")
		}
		out := run(t, compiler, map[string]string{
			"args.json": `["--loader=ts","--format=esm","--minify"]`,
			"stdin.bin": "export const total: number = 7 * 6",
		}, 0)
		if !strings.Contains(out, "42") || !strings.Contains(out, "export") || strings.Contains(out, ": number") {
			t.Fatal("unexpected compiled JavaScript", out)
		}
	})
	t.Run("project-tests", func(t *testing.T) {
		module := buildPortableFixture(t, "project_test.go", `package project
import ("os"; "strings"; "testing")
func TestSharedInput(t *testing.T) {
	b, err := os.ReadFile("/project/source.txt")
	if err != nil || strings.TrimSpace(string(b)) != "release" { t.Fatal("wrong project input") }
}`, "test", "-c")
		for _, tc := range []struct {
			input, marker string
			code          uint32
		}{{"draft", "FAIL", 1}, {"release", "PASS", 0}} {
			out := run(t, module, map[string]string{"source.txt": tc.input, "args.json": `["-test.v"]`}, tc.code)
			if !strings.Contains(out, tc.marker) || !strings.Contains(out, "TestSharedInput") {
				t.Fatal("unexpected test log", out)
			}
		}
	})
	t.Run("JSON-to-CSV", func(t *testing.T) {
		module := buildPortableFixture(t, "main.go", `package main
import ("encoding/json"; "fmt"; "os")
func main() {
	f, err := os.Open("/project/data.json")
	if err != nil { panic(err) }
	var rows []struct { Count int }
	if err := json.NewDecoder(f).Decode(&rows); err != nil { panic(err) }
	total := 0
	for _, row := range rows { total += row.Count }
	fmt.Printf("rows,total\n%d,%d\n", len(rows), total)
}`, "build")
		out := run(t, module, map[string]string{"data.json": `[{"count":12},{"count":30}]`}, 0)
		if strings.TrimSpace(out) != "rows,total\n2,42" {
			t.Fatal("unexpected data conversion", out)
		}
	})
}

func buildPortableFixture(t *testing.T, name, source string, command ...string) string {
	t.Helper()
	dir := t.TempDir()
	putFixture(t, filepath.Join(dir, name), source)
	putFixture(t, filepath.Join(dir, "go.mod"), "module example.org/fixture\n\ngo 1.26\n")
	file := filepath.Join(dir, "task.wasm")
	args := append(command, "-o", file, ".")
	// go test places its own toolchain at the start of PATH.
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0", "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	if buf, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile portable fixture: %v\n%s", err, buf)
	}
	return file
}
