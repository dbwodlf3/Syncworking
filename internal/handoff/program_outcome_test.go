package handoff

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test executable stands for programs that end in different ways.
func TestProgramOutcomeChild(t *testing.T) {
	switch os.Args[len(os.Args)-1] {
	case "fixture-exit":
		os.Exit(7)
	case "fixture-write":
		if err := os.WriteFile("result.txt", strconv.AppendInt(nil, time.Now().UnixNano(), 10), 0600); err != nil {
			t.Fatal(err)
		}
	case "fixture-wait":
		if err := os.WriteFile("started.local", nil, 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Minute)
	}
}

const programRequestKey = "11111111111111111111111111111111"

// sendProgramJob registers a program on the worker's PC and requests it.
func sendProgramJob(t *testing.T, change func(*Program), action string) (sender, worker *Session, service LocalService, job Job) {
	t.Helper()
	sender, worker = testPeer(t, "sender"), testPeer(t, "worker")
	folder := strings.Repeat("a", 32) + "-01"
	sender.folderID, worker.folderID = folder, folder
	worker.SharedPaths = func() ([]string, error) { return []string{worker.root}, nil }
	p := testProgram(t)
	p.Name, p.Inputs, p.Args = "fixture", []string{}, []string{"-test.run=^TestProgramOutcomeChild$", "--", action}
	change(&p)
	state := t.TempDir()
	worker.State = state
	writeProgramConfig(t, state, folder, []Program{p})
	services, problems, err := LoadPrograms(state, folder, []string{worker.root})
	if err != nil || len(services) != 1 {
		t.Fatal(services, problems, err)
	}
	service = services[0]
	offer, err := worker.OfferLocal("B", service)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, worker, sender, "worker", offer.ID)
	job, err = sender.Request(t.Context(), Request{RequestKey: programRequestKey, Agent: "Editor", Title: "Run it",
		Instructions: "Run the program", Requirements: "None", Service: service.Kind})
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, sender, worker, "request", job.ID)
	return sender, worker, service, job
}

func runDirectories(t *testing.T, service LocalService) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(service.Program.directory, runPrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func onlyRow(t *testing.T, s *Session) Summary {
	t.Helper()
	list, err := s.List(t.Context(), Filter{LocalOnly: true})
	if err != nil || len(list.Handoffs) != 1 {
		t.Fatal(list, err)
	}
	return list.Handoffs[0]
}

func TestProgramOutcomesAreToldApart(t *testing.T) {
	notAProgram := filepath.Join(t.TempDir(), "tool.exe")
	if err := os.WriteFile(notAProgram, []byte("text"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		action, code, state string
		params              map[string]string
		change              func(*Program)
	}{
		{"fixture-write", "completed.program", "completed", nil, func(*Program) {}},
		{"fixture-exit", "failed.exit", "failed", map[string]string{"code": "7"}, func(*Program) {}},
		{"fixture-nothing", "failed.output", "failed", map[string]string{"file": "result.txt"}, func(*Program) {}},
		{"fixture-wait", "timed-out.program", "timed-out", nil, func(p *Program) { p.TimeoutSeconds = 1 }},
		{"fixture-start", "failed.start", "failed", nil, func(p *Program) { p.Executable = notAProgram }},
	} {
		t.Run(tc.action, func(t *testing.T) {
			sender, worker, service, job := sendProgramJob(t, tc.change, tc.action)
			if err := worker.Receive(t.Context(), "B", service, job.ID); err != nil {
				t.Fatal(err)
			}
			copyRecord(t, worker, sender, "report", job.ID)
			row := onlyRow(t, sender)
			if row.Code != tc.code || row.State != tc.state || !maps.Equal(row.Params, tc.params) || row.Note == "" {
				t.Fatalf("reported %+v", row)
			}
			if d, err := sender.Lookup(t.Context(), Lookup{ID: job.ID}); err != nil || d.State != tc.state {
				t.Fatal(d.State, err)
			}
			// Versions without codes know only these two ways to end.
			if row.Status != "completed" && row.Status != "declined" {
				t.Fatal("unknown status", row.Status)
			}
			if left := runDirectories(t, service); len(left) != 0 {
				t.Fatal("kept private files", left)
			}
		})
	}
}

func TestCancelEndsARunningProgram(t *testing.T) {
	for _, code := range []string{"cancelled.requester", "cancelled.receiver"} {
		t.Run(code, func(t *testing.T) {
			sender, worker, service, job := sendProgramJob(t, func(*Program) {}, "fixture-wait")
			done := make(chan error, 1)
			go func() { done <- worker.Receive(t.Context(), "B", service, job.ID) }()
			waitForAppTest(t, func() bool {
				started, _ := filepath.Glob(filepath.Join(service.Program.directory, runPrefix+"*", "started.local"))
				return len(started) == 1
			})
			if code == "cancelled.receiver" {
				if err := worker.CancelLocal(job.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := sender.Cancel(t.Context(), CancelRequest{RequestKey: programRequestKey}); err != nil {
					t.Fatal(err)
				}
				copyRecord(t, sender, worker, "request", job.ID)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the program was not ended")
			}
			copyRecord(t, worker, sender, "report", job.ID)
			for _, side := range []*Session{sender, worker} {
				if row := onlyRow(t, side); row.Code != code || row.State != "cancelled" || row.Status != "declined" || side.CanCancel(row) {
					t.Fatalf("reported %+v", row)
				}
			}
			if left := runDirectories(t, service); len(left) != 0 {
				t.Fatal("kept private files", left)
			}
			if _, err := os.Stat(filepath.Join(worker.root, "handoffs")); !os.IsNotExist(err) {
				t.Fatal("published a cancelled run", err)
			}
		})
	}
}

func TestCancelBeforeAnyPCStartsTheWork(t *testing.T) {
	sender, worker, _, job := sendProgramJob(t, func(*Program) {}, "fixture-write")
	if row := onlyRow(t, sender); !sender.CanCancel(row) || !worker.CanCancel(onlyRow(t, worker)) {
		t.Fatal("no way to cancel a queued job", row)
	}
	var rejection *Rejection
	if _, err := worker.Cancel(t.Context(), CancelRequest{RequestKey: programRequestKey}); !errors.As(err, &rejection) {
		t.Fatal("another PC withdrew the request", err)
	}
	for range 2 {
		cancelled, err := sender.Cancel(t.Context(), CancelRequest{RequestKey: programRequestKey})
		if err != nil || cancelled.CancelledAt == nil {
			t.Fatal(cancelled, err)
		}
	}
	if row := onlyRow(t, sender); row.State != "cancelled" || row.Status != "declined" || sender.CanCancel(row) {
		t.Fatalf("the requester still sees %+v", row)
	}
	copyRecord(t, sender, worker, "request", job.ID)
	if !onlyRow(t, worker).Unconfirmed() {
		t.Fatal("the receiver has nothing to confirm")
	}
	if err := worker.ConfirmCancelled(job.ID); err != nil {
		t.Fatal(err)
	}
	// Versions without codes read this record.
	report, found, err := readRecord[Report](worker.Catalog, "report", job.ID)
	if err != nil || !found || report.Value.Status != "declined" || report.Value.Note != cancelledByRequester.note || onlyRow(t, worker).Unconfirmed() {
		t.Fatal(report, found, err)
	}
	if err := worker.CancelLocal(job.ID); err != nil {
		t.Fatal("cancelling a finished request is not an error for a person", err)
	}
}

func TestCancelledInteractiveWorkIsRefused(t *testing.T) {
	sender, worker := testPeer(t, "sender"), testPeer(t, "worker")
	key := strings.Repeat("2", 32)
	offer, err := worker.Advertise(t.Context(), Advertise{WorkerKey: key, Agent: "Builder", Capabilities: "Build", Available: true})
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, worker, sender, "worker", offer.ID)
	in := Request{RequestKey: programRequestKey, Agent: "Editor", Title: "Build", Requirements: "Build", Instructions: "Build it", OutputPaths: []string{"result.txt"}}
	job, err := sender.Request(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, sender, worker, "request", job.ID)
	accepted := Progress{ID: job.ID, WorkerKey: key, Status: "working", Note: "Started"}
	for range 2 {
		if _, err := worker.Report(t.Context(), accepted); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sender.Cancel(t.Context(), CancelRequest{RequestKey: in.RequestKey}); err != nil {
		t.Fatal(err)
	}
	copyRecord(t, sender, worker, "request", job.ID)
	var rejection *Rejection
	if _, err := worker.Report(t.Context(), accepted); !errors.As(err, &rejection) || !strings.Contains(rejection.Message, "cancelled") {
		t.Fatal("the worker was not told that its work is cancelled", err)
	}
	if _, err := sender.Reply(t.Context(), Reply{RequestKey: in.RequestKey, Note: "Please continue"}); !errors.As(err, &rejection) {
		t.Fatal("replied to a cancelled request", err)
	}
}

func TestFinishedResultWaitsUntilItCanBePublished(t *testing.T) {
	for name, meet := range map[string]func(t *testing.T, worker *Session, service LocalService, job Job) (remove func() error){
		"a file has its name": blockResults,
		// The drive of the shared folder disappears while the program works.
		"the folder is away": func(t *testing.T, worker *Session, service LocalService, job Job) func() error {
			away := worker.root + ".away"
			worker.stillBound = func() error {
				if d, err := worker.detail(job.ID); err == nil && d.Report.Code == preparingProgram.code {
					if err := os.Rename(worker.root, away); err != nil && !errors.Is(err, os.ErrNotExist) {
						t.Error(err)
					}
				}
				return nil
			}
			return func() error { return os.Rename(away, worker.root) }
		},
		// A virus scanner opens the claim, so the receipt of the run cannot replace it.
		"nor is the receipt saved": func(t *testing.T, worker *Session, service LocalService, job Job) func() error {
			opened := make(chan *os.File)
			go func() {
				for {
					if claim, err := os.Open(filepath.Join(service.Program.directory, worker.folderID+"-"+job.ID+runClaimSuffix)); err == nil {
						opened <- claim
						return
					}
				}
			}()
			unblock := blockResults(t, worker, service, job)
			return func() error { return errors.Join((<-opened).Close(), unblock()) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			sender, worker, service, job := sendProgramJob(t, func(*Program) {}, "fixture-write")
			remove := meet(t, worker, service, job)
			if err := worker.Receive(t.Context(), "B", service, job.ID); err == nil {
				t.Fatal("published through the obstacle")
			}
			copyRecord(t, worker, sender, "report", job.ID)
			if row := onlyRow(t, sender); row.Code != publishingResult.code || row.Status != "working" {
				t.Fatalf("reported %+v", row)
			}
			kept := runDirectories(t, service)
			if len(kept) != 1 {
				t.Fatal("discarded the only copy of the result", kept)
			}
			want, err := os.ReadFile(filepath.Join(kept[0], "result.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if err := remove(); err != nil {
				t.Fatal(err)
			}
			if err := worker.Receive(t.Context(), "B", service, job.ID); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(worker.root, filepath.FromSlash(job.OutputPaths[0])))
			if err != nil || string(got) != string(want) {
				t.Fatalf("published %q instead of the finished result %q: %v", got, want, err)
			}
			if d, err := worker.detail(job.ID); err != nil || d.Report.Code != programCompleted.code || len(runDirectories(t, service)) != 0 {
				t.Fatal(d.Report, err)
			}
		})
	}
}

func blockResults(t *testing.T, worker *Session, _ LocalService, _ Job) (unblock func() error) {
	t.Helper()
	writeInput(t, worker, "handoffs", nil)
	return func() error { return os.Remove(filepath.Join(worker.root, "handoffs")) }
}

func TestEndedRequestLeavesNoPrivateResult(t *testing.T) {
	for code, end := range map[string]func(sender, worker *Session, job Job) error{
		cancelledByReceiver.code: func(_, worker *Session, job Job) error { return worker.CancelLocal(job.ID) },
		cancelledByRequester.code: func(sender, worker *Session, job Job) error {
			if _, err := sender.Cancel(t.Context(), CancelRequest{RequestKey: programRequestKey}); err != nil {
				return err
			}
			copyRecord(t, sender, worker, "request", job.ID)
			return worker.ConfirmCancelled(job.ID)
		},
		programWithdrawn.code: func(_, worker *Session, job Job) error {
			writeProgramConfig(t, worker.State, worker.folderID, nil)
			return worker.DeclineWithdrawn("B", job.ID)
		},
	} {
		sender, worker, service, job := sendProgramJob(t, func(*Program) {}, "fixture-write")
		blockResults(t, worker, service, job)
		if err := worker.Receive(t.Context(), "B", service, job.ID); err == nil || len(runDirectories(t, service)) != 1 {
			t.Fatal("no result waits for its request", err)
		}
		if err := end(sender, worker, job); err != nil || onlyRow(t, worker).Code != code {
			t.Fatal(onlyRow(t, worker), err)
		}
		if left := runDirectories(t, service); len(left) != 0 {
			t.Errorf("%s keeps the private result until the next start", code)
		}
	}
}

func TestUnreachableFolderKeepsItsWork(t *testing.T) {
	_, worker, service, _ := sendProgramJob(t, func(*Program) {}, "fixture-write")
	away := errors.New("the drive is away")
	worker.stillBound = func() error { return away }
	if err := worker.checkOffered(service.Program); err != away {
		t.Fatal("decided about a folder that cannot be reached", err)
	}
	worker.stillBound = func() error { return ErrUnbound }
	if err := worker.checkOffered(service.Program); !errors.Is(err, programWithdrawn) {
		t.Fatal("still works for a folder that this PC stopped sharing", err)
	}
}

// An update replaces the program's file, or its drive is away.
func TestMissingProgramKeepsItsRequests(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "tool.exe")
	if err := os.WriteFile(exe, nil, 0700); err != nil {
		t.Fatal(err)
	}
	_, worker, service, job := sendProgramJob(t, func(p *Program) { p.Executable = exe }, "fixture-write")
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"checked":  worker.checkOffered(service.Program),
		"received": worker.Receive(t.Context(), "B", service, job.ID),
		"declined": worker.DeclineWithdrawn("B", job.ID),
	} {
		if err != errProgramAway || onlyRow(t, worker).Status != "requested" {
			t.Errorf("%s without the program's file: %v, %+v", name, err, onlyRow(t, worker))
		}
	}
	// Nor does another program that is missing keep the request of a removed one.
	other := *service.Program
	other.Name = "other"
	writeProgramConfig(t, worker.State, worker.folderID, []Program{other})
	if err := worker.DeclineWithdrawn("B", job.ID); err != nil || onlyRow(t, worker).Code != programWithdrawn.code {
		t.Fatal("left a request that nothing serves", err)
	}
}

func TestUnreadableProfileDecidesNothing(t *testing.T) {
	sender, worker, service, job := sendProgramJob(t, func(*Program) {}, "fixture-write")
	profile := filepath.Join(service.Program.directory, worker.folderID+".local.json")
	if err := os.WriteFile(profile, []byte("["), 0600); err != nil {
		t.Fatal(err)
	}
	if err := worker.checkOffered(service.Program); err == nil || errors.Is(err, programWithdrawn) {
		t.Fatal("a half-saved profile withdrew its program", err)
	}
	if err := worker.Receive(t.Context(), "B", service, job.ID); err == nil {
		t.Fatal("started a program without its settings")
	}
	if err := worker.DeclineWithdrawn("B", job.ID); err == nil {
		t.Fatal("declined without the settings")
	}
	if row := onlyRow(t, worker); row.Status != "requested" {
		t.Fatalf("reported %+v", row)
	}
	writeProgramConfig(t, service.Program.state, worker.folderID, []Program{*service.Program})
	if err := worker.DeclineWithdrawn("B", job.ID); err != nil || onlyRow(t, worker).Status != "requested" {
		t.Fatal("declined a program that is offered", err)
	}
	writeProgramConfig(t, service.Program.state, worker.folderID, []Program{})
	sender.SharedPaths, sender.State = worker.SharedPaths, worker.State
	if err := sender.DeclineWithdrawn("A", job.ID); err != nil || onlyRow(t, sender).Status != "requested" {
		t.Fatal("declined a request that another PC received", err)
	}
	if err := worker.DeclineWithdrawn("B", job.ID); err != nil || onlyRow(t, worker).Code != programWithdrawn.code {
		t.Fatal("left a request that nothing serves", err)
	}
}
