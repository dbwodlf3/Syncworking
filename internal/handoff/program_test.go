package handoff

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

// The test executable doubles as an installed program on the receiving PC.
func TestRegisteredProgramChild(t *testing.T) {
	if os.Args[len(os.Args)-1] != "syncworking-program-fixture" {
		return
	}
	input, err := os.ReadFile("input.txt")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(".")
	if err != nil || len(entries) != 1 || entries[0].Name() != "input.txt" {
		t.Fatal("unexpected contents of private working directory", entries, err)
	}
	if err := os.WriteFile("result.txt", []byte(strings.ToUpper(string(input))), 0600); err != nil {
		t.Fatal(err)
	}
}

func writeProgramConfig(t *testing.T, state, folder string, programs []Program) string {
	t.Helper()
	dir := filepath.Join(state, "compute")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, folder+".local.json")
	data, err := json.Marshal(programs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

func testProgram(t *testing.T) Program {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Program{Name: "uppercase", Description: "Uppercase the contents of input.txt", Executable: exe,
		Args:         []string{"-test.run=^TestRegisteredProgramChild$", "--", "syncworking-program-fixture"},
		ProgramFiles: ProgramFiles{Inputs: []string{"input.txt"}, Outputs: []string{"result.txt"}}}
}

func TestLoadPrivateProgramSettings(t *testing.T) {
	state, folder := t.TempDir(), strings.Repeat("a", 32)+"-01"
	p := testProgram(t)
	config := writeProgramConfig(t, state, folder, []Program{p})
	services, _, err := LoadPrograms(state, folder, nil)
	if err != nil || len(services) != 1 || services[0].Kind != "compute.uppercase" {
		t.Fatal(services, err)
	}
	first := services[0].key(folder, "receiver")
	p.Args = append(p.Args, "different")
	writeProgramConfig(t, state, folder, []Program{p})
	services, _, err = LoadPrograms(state, folder, nil)
	if err != nil || len(services) != 1 || first == services[0].key(folder, "receiver") {
		t.Fatal("changed executable arguments reused a worker identity", err)
	}
	other, _, err := LoadPrograms(state, strings.Repeat("b", 32)+"-01", nil)
	if err != nil || slices.ContainsFunc(other, func(s LocalService) bool { return s.Kind == "compute.uppercase" }) {
		t.Fatal("profile offered in another folder", err)
	}
	shares := map[string]string{"settings": state, "program": filepath.Dir(p.Executable), "planned": filepath.Join(filepath.Dir(config), "nested-share")}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Dir(config), alias); err == nil {
		shares["planned under alias"] = filepath.Join(alias, "nested-share")
	}
	for name, share := range shares {
		if services, problems, err := LoadPrograms(state, folder, []string{share}); err != nil || len(services) != 0 || len(problems) != 1 {
			t.Errorf("accepted an overlapping share (%s): %v, %v", name, problems, err)
		}
	}
	for _, output := range []string{"../result.txt", "input.TXT", "credentials.json", "con.txt"} {
		p.Outputs = []string{output}
		writeProgramConfig(t, state, folder, []Program{p})
		if services, problems, err := LoadPrograms(state, folder, nil); err != nil || len(services) != 0 || len(problems) != 1 || problems[0].Code != "profile.field" {
			t.Fatal("accepted an invalid file contract", output, problems, err)
		}
	}
	p.Inputs, p.Outputs = []string{}, []string{"result.txt"}
	writeProgramConfig(t, state, folder, []Program{p})
	services, _, err = LoadPrograms(state, folder, nil)
	if err != nil || len(services) != 1 || !services[0].Program.matchInputs(nil) || !validJobShape(services[0].Kind, nil, 0, 1) {
		t.Fatal("a self-contained program needs no input files", err)
	}
}

func TestProgramChosenThroughLink(t *testing.T) {
	state, folder, tools := t.TempDir(), strings.Repeat("a", 32)+"-01", t.TempDir()
	current := filepath.Join(tools, "current")
	for _, version := range []string{"1", "2"} {
		if err := os.Mkdir(filepath.Join(tools, version), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tools, version, "tool"), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	load := func(executable string) *Program {
		t.Helper()
		p := testProgram(t)
		p.Executable = executable
		writeProgramConfig(t, state, folder, []Program{p})
		services, problems, err := LoadPrograms(state, folder, nil)
		if err != nil || len(services) != 1 || services[0].Program.Executable != executable {
			t.Fatal(services, problems, err)
		}
		return services[0].Program
	}
	testlink.Directory(t, current, filepath.Join(tools, "1"))
	first := load(filepath.Join(current, "tool"))
	if load(filepath.Join(tools, "1", "tool")).identity == first.identity {
		t.Error("two names that can start different tools share an identity")
	}
	if err := os.Remove(current); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, current, filepath.Join(tools, "2"))
	if load(filepath.Join(current, "tool")).identity == first.identity {
		t.Error("a changed link kept the identity of the program")
	}
	if services, problems, err := LoadPrograms(state, folder, []string{filepath.Join(tools, "2")}); err != nil || len(services) != 0 || len(problems) != 1 || problems[0].Code != "profile.executable-shared" {
		t.Error("offered a program that a peer can replace", services, problems, err)
	}
}

func TestRegisteredProgramExecution(t *testing.T) {
	ctx := t.Context()
	a, b := testPeer(t, "sender"), testPeer(t, "worker")
	folder := strings.Repeat("a", 32) + "-01"
	a.folderID, b.folderID = folder, folder
	state := t.TempDir()
	writeProgramConfig(t, state, folder, []Program{testProgram(t)})
	services, _, err := LoadPrograms(state, folder, []string{b.root})
	if err != nil || len(services) != 1 {
		t.Fatal(err)
	}
	service := services[0]
	indexed := false
	service.Indexed = func(File) bool { return indexed }
	worker, err := b.OfferLocal("B", service)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, b, a, "worker", worker.ID)
	public, err := os.ReadFile(a.path("worker", worker.ID))
	if err != nil || strings.Contains(string(public), "syncworking-program-fixture") || !strings.Contains(string(public), "result.txt") {
		t.Fatal("worker advertisement did not keep executable settings private", err)
	}
	in := Request{RequestKey: strings.Repeat("1", 32), Agent: "Editor", Title: "Convert text", Instructions: "Use the registered conversion", Requirements: "Text result", Service: service.Kind, InputPaths: []string{"input.txt"}}
	writeInput(t, a, "input.txt", []byte("from sender"))
	wrongInput, wrongOutput := in, in
	wrongInput.InputPaths = []string{"other.txt"}
	wrongOutput.OutputPaths = []string{"chosen.txt"}
	for _, invalid := range []Request{wrongInput, wrongOutput} {
		if _, err := a.Request(ctx, invalid); err == nil {
			t.Fatal("accepted a mismatched file contract")
		}
	}
	writeInput(t, a, ".stignore", []byte("/handoffs/*/result.txt\n"))
	if _, err := a.Request(ctx, in); err == nil || !strings.Contains(err.Error(), "result.txt stays on this PC") {
		t.Fatal("accepted a program result that cannot arrive", err)
	}
	writeInput(t, a, ".stignore", []byte("/outputs\n"))
	job, err := a.Request(ctx, in)
	if err != nil || !slices.Equal(job.OutputPaths, []string{"handoffs/" + job.ID + "/result.txt"}) {
		t.Fatal(job, err)
	}
	if again, err := a.Request(ctx, in); err != nil || again.ID != job.ID {
		t.Fatal(again, err)
	}
	copyRecord(t, a, b, "request", job.ID)
	for _, data := range []string{"from sender", "wrong bytes", "from sender"} {
		writeInput(t, b, "input.txt", []byte(data))
		if err := b.Receive(ctx, "B", service, job.ID); err != nil {
			t.Fatal(err)
		}
		d, err := b.detail(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !indexed || data == "wrong bytes" {
			if d.Report.Status != "issue" || d.Report.Code != waitingInputs.code {
				t.Fatal(d.Report)
			}
		} else if d.Report.Status != "completed" || d.Report.Evidence == nil || !slices.Equal(d.Report.Evidence.Inputs, job.Inputs) {
			t.Fatal(d.Report)
		}
		indexed = true
	}
	target := filepath.FromSlash(job.OutputPaths[0])
	result, err := os.ReadFile(filepath.Join(b.root, target))
	if err != nil || string(result) != "FROM SENDER" {
		t.Fatal(string(result), err)
	}
	copyRecord(t, b, a, "report", job.ID)
	if err := a.ConfirmDelivery(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	d, err := a.detail(job.ID)
	if err != nil || d.Delivery != nil {
		t.Fatal(d, err)
	}
	if err := os.MkdirAll(filepath.Join(a.root, filepath.Dir(target)), 0700); err != nil {
		t.Fatal(err)
	}
	writeInput(t, a, target, result)
	if err := a.ConfirmDelivery(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	d, err = a.detail(job.ID)
	if err != nil || d.Delivery == nil || !slices.Equal(d.Delivery.Outputs, d.Report.Outputs) {
		t.Fatal(d, err)
	}

	// A lost report is recovered from the private receipt. A replaced output
	// must never become the new authoritative result.
	if err := os.Remove(b.path("report", job.ID)); err != nil {
		t.Fatal(err)
	}
	if err := b.Receive(ctx, "B", service, job.ID); err != nil {
		t.Fatal(err)
	}
	d, err = b.detail(job.ID)
	if err != nil || d.Report.Status != "completed" {
		t.Fatal(d.Report, err)
	}
	if err := os.Remove(b.path("report", job.ID)); err != nil {
		t.Fatal(err)
	}
	writeInput(t, b, target, []byte("replacement"))
	if err := b.Receive(ctx, "B", service, job.ID); err != nil {
		t.Fatal(err)
	}
	d, err = b.detail(job.ID)
	if err != nil || d.Report.Status != "declined" || len(d.Report.Outputs) != 0 {
		t.Fatal(d.Report, err)
	}

	in.RequestKey = strings.Repeat("2", 32)
	job, err = a.Request(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, a, b, "request", job.ID)
	dir := service.Program.directory
	lock, err := os.OpenFile(filepath.Join(dir, "runner.local.lock"), os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if locked, err := process.TryLock(lock); !locked || err != nil {
		t.Fatal("lock runner", err)
	}
	if err := os.WriteFile(filepath.Join(dir, folder+"-"+job.ID+".run.local.json"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.Receive(ctx, "B", service, job.ID); err != nil {
		t.Fatal(err)
	}
	d, err = b.detail(job.ID)
	if err != nil || d.Report.Status != "requested" {
		t.Fatal("another receiver touched a live run", d.Report, err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Receive(ctx, "B", service, job.ID); err != nil {
		t.Fatal(err)
	}
	d, err = b.detail(job.ID)
	if err != nil || d.Report.Status != "declined" || d.Report.Code != runInterrupted.code {
		t.Fatal("replayed an interrupted run", d.Report, err)
	}

	// The profile can disappear while a job is queued. Its executable can
	// also become shared while the receiver is staging the verified input.
	for _, tc := range []struct{ stage, key string }{{"queued", "3"}, {"staging", "4"}} {
		in.RequestKey = strings.Repeat(tc.key, 32)
		job, err := a.Request(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		copyRecord(t, a, b, "request", job.ID)
		roots := []string{b.root}
		b.SharedPaths = func() ([]string, error) { return roots, nil }
		if tc.stage == "queued" {
			writeProgramConfig(t, state, folder, nil)
		} else {
			writeProgramConfig(t, state, folder, []Program{testProgram(t)})
			service.Indexed = func(File) bool {
				roots = append(roots, filepath.Dir(service.Program.Executable))
				return true
			}
		}
		if err := b.Receive(ctx, "B", service, job.ID); err != nil {
			t.Fatal(err)
		}
		d, err := b.detail(job.ID)
		if err != nil || d.Report.Status != "declined" {
			t.Fatalf("%s profile change: %+v, %v", tc.stage, d.Report, err)
		}
		if _, err := os.Stat(filepath.Join(dir, folder+"-"+job.ID+".run.local.json")); !os.IsNotExist(err) {
			t.Fatalf("%s profile change left an execution claim: %v", tc.stage, err)
		}
	}
}

func TestPublishAllProgramOutputsTogether(t *testing.T) {
	s := testPeer(t, "receiver")
	s.folderID = strings.Repeat("a", 32) + "-01"
	state := t.TempDir()
	writeProgramConfig(t, state, s.folderID, []Program{testProgram(t)})
	services, _, err := LoadPrograms(state, s.folderID, []string{s.root})
	if err != nil || len(services) != 1 {
		t.Fatal(services, err)
	}
	p := services[0].Program
	workspace, err := s.openProgramWorkspace(t.TempDir(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.close()
	id := strings.Repeat("b", 32)
	names := []string{"first.txt", "second.txt"}
	if err := workspace.work.WriteFile(names[0], []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	publish := func() error {
		_, err := workspace.publish(t.Context(), id, names)
		return err
	}
	if err := publish(); !errors.Is(err, missingOutput(names[1])) {
		t.Fatal("published incomplete results", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.root, "handoffs")); len(entries) != 0 {
		t.Fatal(entries)
	}
	if err := workspace.work.WriteFile(names[1], []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	s.stillBound = func() error { return ErrUnbound }
	if err := publish(); err == nil {
		t.Fatal("published after the folder was unregistered")
	}
	s.stillBound = func() error { return nil }
	// Withdraw the private profile after the output files have been staged.
	s.SharedPaths = func() ([]string, error) {
		staged, err := filepath.Glob(filepath.Join(s.root, "handoffs", "*", names[1]))
		for _, name := range staged {
			if directory := filepath.Base(filepath.Dir(name)); !projects.IsPrivateName(directory) {
				t.Errorf("%s would reach the other PCs", directory)
			}
			writeProgramConfig(t, state, s.folderID, nil)
		}
		return []string{s.root}, err
	}
	if err := publish(); !errors.Is(err, programWithdrawn) {
		t.Fatalf("publishing a withdrawn profile returned %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(s.root, "handoffs")); err != nil || len(entries) != 0 {
		t.Fatal("withdrawal must discard all staged results", entries, err)
	}
	s.SharedPaths = nil
	writeProgramConfig(t, state, s.folderID, []Program{testProgram(t)})
	if err := publish(); err != nil {
		t.Fatal(err)
	}
	if err := publish(); err != nil {
		t.Fatal("did not recognize its own published result", err)
	}
	writeInput(t, s, filepath.Join("handoffs", id, names[1]), []byte("edited"))
	if err := publish(); !errors.Is(err, resultExists) {
		t.Fatal("overwrote an existing result", err)
	}
}

func TestStageProgramInputSize(t *testing.T) {
	s := testPeer(t, "receiver")
	workspace, err := s.openProgramWorkspace(t.TempDir(), &Program{})
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.close()
	writeInput(t, s, "input.txt", []byte("updated"))
	previous := File{Path: "input.txt", Bytes: 3}
	err = workspace.stageInputs(t.Context(), []File{previous})
	info, statErr := workspace.work.Stat("input.txt")
	if !errors.Is(err, waitingInputs) || statErr != nil || info.Size() != 0 {
		t.Fatalf("staging a changed input: %v, staged file: %v (%v)", err, info, statErr)
	}
}
