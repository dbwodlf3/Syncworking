package handoff

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPortableCommand(t *testing.T) {
	// A command exporting a no-op _start. The second body loops until cancelled.
	const module = "0061736d0100000001040160000003020100070a01065f73746172740000"
	for _, tc := range []struct {
		name, body, entry, content string
		cancel, success            bool
	}{
		{"empty command", "0a040102000b", "", "", false, true},
		{"deadline", "0a0901070003400c000b0b", "", "", true, false},
		{"invalid module", "ffff", "", "", false, false},
		{"archive path", "0a040102000b", "../file.txt", "", false, false},
		{"private path", "0a040102000b", ".git/config", "", false, false},
		{"arguments", "0a040102000b", "args.json", "null", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer work.Close()
			data, err := hex.DecodeString(module + tc.body)
			if err != nil {
				t.Fatal(err)
			}
			if err := work.WriteFile("task.wasm", data, 0600); err != nil {
				t.Fatal(err)
			}
			var archive bytes.Buffer
			w := zip.NewWriter(&archive)
			if tc.entry != "" {
				f, err := w.Create(tc.entry)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.Write([]byte(tc.content)); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if err := work.WriteFile("inputs.zip", archive.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			timeout := 10 * time.Second
			if tc.cancel {
				timeout = 250 * time.Millisecond
			}
			ctx, stop := context.WithTimeout(t.Context(), timeout)
			defer stop()
			err = runPortable(ctx, work)
			if tc.success != (err == nil) || (tc.cancel && !errors.Is(err, context.DeadlineExceeded)) {
				t.Fatal(err)
			}
			if tc.success {
				report, err := work.ReadFile("run.json")
				var status portableReport
				if err != nil || json.Unmarshal(report, &status) != nil || status.ExitCode != 0 {
					t.Fatal(string(report), err)
				}
				data, err := work.ReadFile("result.bin")
				if err != nil || len(data) != 0 {
					t.Fatal(data, err)
				}
			}
		})
	}
}

func TestPortableOutputLimit(t *testing.T) {
	var data bytes.Buffer
	w := portableWriter{dest: &data, remaining: 4}
	for _, chunk := range []string{"abc", "def", "ghi"} {
		if n, err := w.Write([]byte(chunk)); n != len(chunk) || err != nil {
			t.Fatal(n, err)
		}
	}
	if !w.truncated || w.remaining != 0 || data.String() != "abcd" {
		t.Fatal(w, data.String())
	}
}

func TestPortableOutputStorageFailure(t *testing.T) {
	reader, writer := io.Pipe()
	reader.Close()
	defer writer.Close()
	w := portableWriter{dest: writer, remaining: 4}
	for range 2 {
		if n, err := w.Write([]byte("data")); n != 0 || !errors.Is(err, io.ErrClosedPipe) || w.err == nil {
			t.Fatalf("failed write: n=%d err=%v stored=%v", n, err, w.err)
		}
		w.dest = io.Discard
	}
}

func TestPortableInputLimitBeforeIndexing(t *testing.T) {
	for name, limit := range map[string]int64{"inputs.zip": maxArchiveBytes, "task.wasm": maxModuleBytes} {
		if !validPortableInputSize(name, limit) || validPortableInputSize(name, limit+1) {
			t.Fatalf("incorrect limit for %s", name)
		}
	}
	sender, receiver := testPeer(t, "sender"), testPeer(t, "receiver")
	sender.folderID = strings.Repeat("a", 32) + "-01"
	receiver.folderID = sender.folderID
	offers, err := LoadPrograms(t.TempDir(), receiver.folderID, []string{receiver.root})
	if err != nil || len(offers) == 0 || !offers[0].Program.portable {
		t.Fatal("missing portable worker", err)
	}
	service := offers[0]
	service.Indexed = func(File) bool {
		t.Fatal("indexed an oversized request")
		return false
	}
	worker, err := receiver.OfferLocal("B", service)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, receiver, sender, "worker", worker.ID)
	writeInput(t, sender, "inputs.zip", nil)
	writeInput(t, sender, "task.wasm", nil)
	if err := os.Truncate(filepath.Join(sender.root, "task.wasm"), maxModuleBytes+1); err != nil {
		t.Fatal(err)
	}
	job, err := sender.Request(t.Context(), Request{RequestKey: strings.Repeat("1", 32), Agent: "Editor",
		Title: "Check input limit", Instructions: "Run the project tool", Requirements: "WASI",
		Service: service.Kind, InputPaths: []string{"inputs.zip", "task.wasm"}})
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, sender, receiver, "request", job.ID)
	if err := receiver.Receive(t.Context(), "B", service, job.ID); err != nil {
		t.Fatal(err)
	}
	d, err := receiver.detail(job.ID)
	if err != nil || d.Report.Status != "declined" || d.Report.Note != errPortableInputs.Error() {
		t.Fatal(d.Report, err)
	}
}
