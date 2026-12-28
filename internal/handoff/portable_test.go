package handoff

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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
		{"null argument", "0a040102000b", "args.json", `["build", null]`, false, false},
		{"oversize arguments", "0a040102000b", "args.json", `["` + strings.Repeat("a", 8<<10) + `"]`, false, false},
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
	offers, _, err := LoadPrograms(t.TempDir(), receiver.folderID, []string{receiver.root})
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
	if err != nil || d.Report.Status != "declined" || d.Report.Code != portableTooLarge.code {
		t.Fatal(d.Report, err)
	}
}

type zipEntry struct {
	name, content string
	mode          fs.FileMode
}

// portableWork is the private directory of a job that is ready to run.
func portableWork(t *testing.T, module string, entries ...zipEntry) *os.Root {
	t.Helper()
	work, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { work.Close() })
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name}
		header.SetMode(entry.mode)
		f, err := w.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, entry.content); err != nil {
			t.Fatal(err)
		}
	}
	task, err := hex.DecodeString(module)
	if err := errors.Join(err, w.Close(), work.WriteFile("task.wasm", task, 0600), work.WriteFile("inputs.zip", archive.Bytes(), 0600)); err != nil {
		t.Fatal(err)
	}
	return work
}

func TestPortableToolSeesARealSystem(t *testing.T) {
	// It writes the time, eight random bytes and eight bytes of
	// /project/data.txt that it reads after a seek to offset 5.
	const module = "0061736d0100000001360760037f7e7f017f60027f7f017f60097f7f7f7f7f7e7e7f7f017f60047f7e7f7f017f60047f7f7f7f017f60047f7f7f7f017f60000002d4010616776173695f736e617073686f745f70726576696577310e636c6f636b5f74696d655f676574000016776173695f736e617073686f745f70726576696577310a72616e646f6d5f676574000116776173695f736e617073686f745f707265766965773109706174685f6f70656e000216776173695f736e617073686f745f70726576696577310766645f7365656b000316776173695f736e617073686f745f70726576696577310766645f72656164000416776173695f736e617073686f745f70726576696577310866645f77726974650005030201060503010001071302066d656d6f72790200065f737461727400060a5601540041004201412010001a4128410810011a4103410041004108410042064200410041c00010021a41c0002802004205410041c80010031a41c0002802004118410141d00010041a41014110410141d40010051a0b0b23020041000b08646174612e7478740041100b1020000000180000003000000008000000"
	run := func() []byte {
		t.Helper()
		work := portableWork(t, module, zipEntry{name: "data.txt", content: "0123456789abcdef"})
		if err := runPortable(t.Context(), work); err != nil {
			t.Fatal(err)
		}
		data, err := work.ReadFile("result.bin")
		if err != nil || len(data) != 24 {
			t.Fatal(data, err)
		}
		return data
	}
	first, second := run(), run()
	if age := time.Since(time.Unix(0, int64(binary.LittleEndian.Uint64(first)))); age < -time.Second || age > time.Minute {
		t.Error("the clock is wrong by", age)
	}
	if bytes.Equal(first[8:16], second[8:16]) {
		t.Error("two runs got the same random numbers")
	}
	if string(first[16:]) != "56789abc" {
		t.Errorf("read %q after a seek", first[16:])
	}
}

func TestPortableSleepEndsWithItsJob(t *testing.T) {
	// It sleeps for an hour.
	const module = "0061736d01000000010c0260047f7f7f7f017f60000002260116776173695f736e617073686f745f70726576696577310b706f6c6c5f6f6e656f66660000030201010503010001071302066d656d6f72790200065f737461727400010a11010f00410041c000410141e00010001a0b0b0e010041180b0800a0b83046030000"
	ctx, stop := context.WithTimeoutCause(t.Context(), 100*time.Millisecond, programTimedOut)
	defer stop()
	if err := runPortable(ctx, portableWork(t, module)); !errors.Is(err, programTimedOut) {
		t.Fatal(err)
	}
}

// largeModule takes long to compile and does nothing.
func largeModule() string {
	length := func(n int) string { return string(binary.AppendUvarint(nil, uint64(n))) }
	section := func(id byte, content string) string { return string(id) + length(len(content)) + content }
	const functions, variables = 200, 40
	body := "\x01" + string(byte(variables)) + "\x7f" // All of the type i32.
	for i := range 400 {
		a, b, c := string(byte(i%variables)), string(byte(i*7%variables)), string(byte(i*13%variables))
		// if b {a = b * c + a}
		body += "\x20" + b + "\x04\x40\x20" + b + "\x20" + c + "\x6c\x20" + a + "\x6a\x21" + a + "\x0b"
	}
	body += "\x0b"
	return "\x00asm\x01\x00\x00\x00" +
		section(1, "\x01\x60\x00\x00") + // The type of a function without arguments and results.
		section(3, length(functions)+strings.Repeat("\x00", functions)) +
		section(7, "\x01\x06_start\x00\x00") +
		section(10, length(functions)+strings.Repeat(length(len(body))+body, functions)) +
		section(0, "\x04test"+rand.Text()) // A new module in each test.
}

// Agents usually send the same tool again with other inputs.
func TestPortableToolStartsQuicklyAgain(t *testing.T) {
	module := hex.EncodeToString([]byte(largeModule()))
	run := func() time.Duration {
		t.Helper()
		work := portableWork(t, module)
		start := time.Now()
		if err := runPortable(t.Context(), work); err != nil {
			t.Fatal(err)
		}
		return time.Since(start)
	}
	first := run()
	again := min(run(), run(), run()) // Other programs can delay some of them.
	if t.Logf("%v at first, %v later", first, again); again > first/2 {
		t.Error("compiles the module again")
	}
}

func TestPortableTrapKeepsItsReport(t *testing.T) {
	// A command whose _start runs into an unreachable instruction.
	work := portableWork(t, "0061736d0100000001040160000003020100070a01065f737461727400000a05010300000b")
	if err := runPortable(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	data, err := work.ReadFile("run.json")
	var report portableReport
	if err != nil || json.Unmarshal(data, &report) != nil || report.ExitCode != trapExitCode || !strings.Contains(report.Trap, "unreachable") {
		t.Fatal(string(data), err)
	}
}

func TestRefusedArchiveNamesItsEntry(t *testing.T) {
	long := strings.Repeat("가", 20000)
	for _, tc := range []struct {
		code, entry string
		entries     []zipEntry
	}{
		{"declined.zip-name", "src/aux.c", []zipEntry{{name: "src/main.c"}, {name: "src/aux.c"}}},
		{"declined.zip-name", "src/COM¹.txt", []zipEntry{{name: "src/COM¹.txt"}}},
		{"declined.zip-name", "NUL .txt", []zipEntry{{name: "NUL .txt"}}},
		{"declined.zip-private", "app/.env", []zipEntry{{name: "app/.env"}}},
		{"declined.zip-duplicate", "read.me", []zipEntry{{name: "Read.me"}, {name: "read.me"}}},
		{"declined.zip-type", "link", []zipEntry{{name: "link", content: "/etc/passwd", mode: fs.ModeSymlink | 0777}}},
		{"declined.zip-name", long[:198], []zipEntry{{name: long}}},
	} {
		err := runPortable(t.Context(), portableWork(t, "", tc.entries...))
		why, ok := errors.AsType[reason](err)
		if !ok || why.code != tc.code || why.params["entry"] != tc.entry || !strings.Contains(why.note, tc.entry) || !textWithin(why.note, 2048) {
			t.Errorf("refused %.20q with %.200v", tc.entry, err)
		}
	}
	if why := moduleRejected(errors.New(long)); !textWithin(why.note, 2048) || !utf8.ValidString(why.note) {
		t.Error("a report cannot hold the reason", len(why.note))
	}
}
