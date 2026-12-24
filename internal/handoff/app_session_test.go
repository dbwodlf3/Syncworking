package handoff

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAppWaitChild(t *testing.T) {
	switch os.Args[len(os.Args)-1] {
	case "syncworking-app-log-fixture":
		if err := os.WriteFile("logged.local", nil, 0600); err != nil {
			t.Fatal(err)
		}
		fmt.Println("fixture result")
	case "syncworking-app-wait-fixture":
		if err := os.WriteFile("started.local", []byte("running"), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Minute)
	}
}

func openTestApp(t *testing.T) (a, b *Session, service LocalService, key, id string) {
	t.Helper()
	a, b = testPeer(t, "sender"), testPeer(t, "receiver")
	folder := strings.Repeat("a", 32) + "-01"
	a.folderID, b.folderID = folder, folder
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := Program{Name: "fixture", Description: "A long action", Executable: exe, Adapter: "actions", TimeoutSeconds: 120,
		Actions: map[string]AppAction{
			"wait": {Args: []string{"-test.run=^TestAppWaitChild$", "--", "syncworking-app-wait-fixture"}},
			"log":  {Args: []string{"-test.run=^TestAppWaitChild$", "--", "syncworking-app-log-fixture"}},
		}}
	state := t.TempDir()
	writeProgramConfig(t, state, folder, []Program{p})
	services, _, err := LoadPrograms(state, folder, []string{b.root})
	if err != nil || len(services) != 1 {
		t.Fatal(services, err)
	}
	service = services[0]
	worker, err := b.OfferLocal("B", service)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, b, a, "worker", worker.ID)
	key = strings.Repeat("b", 32)
	opened, err := a.OpenApp(t.Context(), OpenApp{SessionKey: key, Service: service.Kind, Agent: "Editor", Title: "Check app"})
	if err != nil || opened.State != "opening" {
		t.Fatal(opened, err)
	}
	id = opened.ID
	copyRecord(t, a, b, "request", id)
	return
}

func TestAppAuthenticatesControlsResultsAndStop(t *testing.T) {
	a, b, service, key, id := openTestApp(t)
	ctx := t.Context()
	if _, err := a.RunApp(ctx, AppScript{SessionKey: key, Script: "wait()"}); err == nil {
		t.Fatal("accepted a script before the ready receipt")
	}
	d, err := b.detail(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.writeAppResult(service.key(b.folderID, "B"), d, AppResult{Status: "ready"}); err != nil {
		t.Fatal(err)
	}
	step := b.stepID(id, 0)
	copyRecord(t, b, a, "app-result", step)
	r, _, _ := readRecord[AppResult](a.Catalog, "app-result", step)
	r.Value.Log = "altered by a third party"
	if err := saveRecord(a, "app-result", step, r); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RunApp(ctx, AppScript{SessionKey: key, Script: "wait()"}); err == nil {
		t.Fatal("accepted a tampered ready receipt")
	}
	copyRecord(t, b, a, "app-result", step)
	state, err := a.RunApp(ctx, AppScript{SessionKey: key, Script: "wait()"})
	if err != nil || state.Sequence != 1 {
		t.Fatal(state, err)
	}
	record, _ := a.job(id)
	record.Value.App.Script = "unregistered()"
	if err := saveRecord(b, "request", id, record); err != nil {
		t.Fatal(err)
	}
	if _, err := b.detail(id); err == nil {
		t.Fatal("accepted a modified script")
	}
	copyRecord(t, a, b, "request", id)
	if _, err := b.RunApp(ctx, AppScript{SessionKey: key, Script: "wait()"}); err == nil {
		t.Fatal("accepted control from another installation")
	}
	if err := b.StopLocalApp(id); err == nil {
		t.Fatal("accepted a public ID without a local stop permit")
	}
	if err := a.StopLocalApp(id); err != nil {
		t.Fatal(err)
	}
	copyRecord(t, a, b, "app-stop", id)
	if stopped, err := b.stopPending(d.Request); err != nil || !stopped {
		t.Fatal(stopped, err)
	}
	permit, _, _ := readRecord[[]byte](b.Catalog, "app-stop", id)
	permit.Value[0] ^= 1
	if err := saveRecord(b, "app-stop", id, permit); err != nil {
		t.Fatal(err)
	}
	if stopped, _ := b.stopPending(d.Request); stopped {
		t.Fatal("accepted a forged stop")
	}
}

func waitForAppTest(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the local app")
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// Another program can read a record for longer than a write waits.
func TestHeldRecordDoesNotEndTheApp(t *testing.T) {
	a, b, service, key, id := openTestApp(t)
	done := make(chan error, 1)
	go func() { done <- b.Receive(t.Context(), "B", service, id) }()
	reported := func(code string) func() bool {
		return func() bool {
			d, err := b.detail(id)
			return err == nil && d.Report.Code == code
		}
	}
	waitForAppTest(t, reported("working.ready"))
	copyRecord(t, b, a, "app-result", b.stepID(id, 0))
	if _, err := a.RunApp(t.Context(), AppScript{SessionKey: key, Script: "log()"}); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(b.path("report", id))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	copyRecord(t, a, b, "request", id)
	waitForAppTest(t, func() bool {
		_, err := os.Stat(b.path("app-result", b.stepID(id, 1)))
		return err == nil
	})
	select {
	case err := <-done:
		t.Fatal("the session ended because its record was open elsewhere", err)
	case <-time.After(1200 * time.Millisecond):
	}
	reader.Close()
	waitForAppTest(t, reported("working.step"))
	if err := b.StopLocalApp(id); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if row := onlyRow(t, b); row.Code != "completed.app" {
		t.Fatalf("listed as %+v", row)
	}
}

func TestStopExecutingAppAndPreserveInterruptedClaim(t *testing.T) {
	for _, mode := range []string{"stop", "restart", "withdraw", "withdraw-after-action"} {
		t.Run(mode, func(t *testing.T) {
			a, b, p, key, id := openTestApp(t)
			script := "wait()"
			if mode == "withdraw-after-action" {
				script = "log()"
				b.SharedPaths = func() ([]string, error) {
					hits, err := filepath.Glob(filepath.Join(p.Program.directory, "app-*", "logged.local"))
					if len(hits) != 0 {
						return []string{filepath.Dir(p.Program.Executable)}, nil
					}
					return []string{b.root}, err
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			var receiveErr error
			go func() {
				defer close(done)
				receiveErr = b.Receive(ctx, "B", p, id)
			}()
			t.Cleanup(func() { cancel(); <-done })
			// Until it has reported this, the receiver reads the request that changes below.
			waitForAppTest(t, func() bool {
				d, err := b.detail(id)
				return err == nil && d.Report.Code == "working.ready"
			})
			copyRecord(t, b, a, "app-result", b.stepID(id, 0))
			if _, err := a.RunApp(ctx, AppScript{SessionKey: key, Script: script}); err != nil {
				t.Fatal(err)
			}
			copyRecord(t, a, b, "request", id)
			if mode != "withdraw-after-action" {
				waitForAppTest(t, func() bool {
					hits, _ := filepath.Glob(filepath.Join(p.Program.directory, "app-*", "started.local"))
					return len(hits) == 1
				})
			}
			switch mode {
			case "restart":
				cancel()
			case "withdraw":
				writeProgramConfig(t, p.Program.state, b.folderID, nil)
			case "stop":
				if err := b.StopLocalApp(id); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				t.Fatal("a running native app was not interrupted")
			}
			if mode == "restart" {
				if err := b.Receive(t.Context(), "B", p, id); err != nil {
					t.Fatal(err)
				}
			} else if receiveErr != nil {
				t.Fatal(receiveErr)
			}
			state, err := b.GetApp(t.Context(), AppLookup{ID: id})
			if err != nil || (mode == "stop" && (state.State != "completed" || state.Result == nil || state.Result.Status != "cancelled")) ||
				(mode == "restart" && (state.State != "declined" || !strings.Contains(state.Note, "previous app process"))) ||
				(strings.HasPrefix(mode, "withdraw") && (state.State != "declined" || state.Note != programWithdrawn.note)) {
				t.Fatal(state, err)
			}
			codes := map[string]string{"stop": "completed.app", "restart": "interrupted.app", "withdraw": "declined.withdrawn", "withdraw-after-action": "declined.withdrawn"}
			if row := onlyRow(t, b); row.Code != codes[mode] || b.CanCancel(row) {
				t.Fatalf("listed as %+v", row)
			}
			if mode == "withdraw-after-action" && (state.Result == nil || state.Result.Status != "cancelled" || state.Result.Log != "" || len(state.Result.Outputs) != 0) {
				t.Fatal("revoked action published its result", state.Result)
			}
			if hits, _ := filepath.Glob(filepath.Join(p.Program.directory, "app-*", "started.local")); len(hits) != 0 {
				t.Fatal("left an active workspace", hits)
			}
		})
	}
}

func TestAppScriptIsData(t *testing.T) {
	for _, source := range []string{"# only", "render()\nimport os", "move(name,1,2,3)", "render(other())", "wait({})", strings.Repeat("wait()\n", 33)} {
		if _, line, err := parseAppScript(source); err == nil || line < 1 {
			t.Fatalf("accepted %q", source)
		}
	}
	calls, _, err := parseAppScript("# frame preview\r\n\n move(\"Cube\", 1.5, -2, 0)\nrender() ")
	if err != nil || len(calls) != 2 || calls[0].Line != 3 || len(calls[0].Args) != 4 {
		t.Fatal(calls, err)
	}
}
