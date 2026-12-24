package desktop

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
)

func TestAutomaticUpdateWaitsForWhatItWouldCutShort(t *testing.T) {
	const target = "v1.2.3"
	soon := time.Now().Add(time.Hour)
	for name, tc := range map[string]struct {
		begin func(*Desktop)
		want  string
	}{
		"nothing":            {func(*Desktop) {}, ""},
		"file check":         {func(d *Desktop) { d.receiving.enter(verifyLane) }, ""},
		"receipt":            {func(d *Desktop) { d.receiving.enter(checkLane) }, ""},
		"program for a peer": {func(d *Desktop) { d.receiving.enter(programLane) }, "work"},
		"app session":        {func(d *Desktop) { d.receiving.enter(appLane) }, "work"},
		"review for a peer":  {func(d *Desktop) { d.receiving.enter(modelLane) }, "work"},
		"remote screen":      {func(d *Desktop) { d.sessions["a"] = &App{viewers: map[string]desktopViewer{"peer": {}}} }, "viewer"},
		"installer":          {func(d *Desktop) { d.installMu.Lock() }, "setup"},
		"join in progress":   {func(d *Desktop) { d.sessions["a"] = &App{waiting: &pendingJoin{}} }, "admission"},
		"request to join": {func(d *Desktop) {
			d.sessions["a"] = &App{invite: admissions{current: &invitation{expires: soon, request: &AdmissionRequest{}}}}
		}, "admission"},
		"invitation": {func(d *Desktop) {
			d.sessions["a"] = &App{invite: admissions{current: &invitation{expires: soon, direct: &SentInvitation{}}}}
		}, "admission"},
		"expired invitation": {func(d *Desktop) {
			d.sessions["a"] = &App{invite: admissions{current: &invitation{direct: &SentInvitation{}}}}
		}, ""},
		"environment transfer": {func(d *Desktop) { d.secretMu.Lock() }, "admission"},
	} {
		t.Run(name, func(t *testing.T) {
			d := &Desktop{library: t.TempDir(), lastProjectPath: filepath.Join(t.TempDir(), "last-project.json"), sessions: map[string]*App{}}
			entry := registerAgentProject(t, d, "Local fixture")
			tc.begin(d)
			if automatic, waiting := d.planUpdate(target); automatic || waiting != "" || d.receiving.isClosed() {
				t.Fatal("a PC with only its own projects was scheduled", waiting)
			}
			entry.Role = "guest"
			if err := d.registry().Save(entry); err != nil {
				t.Fatal(err)
			}
			if automatic, waiting := d.planUpdate(target); !automatic || waiting != tc.want {
				t.Fatalf("waits for %q, want %q (automatic %t)", waiting, tc.want, automatic)
			}
			// Somebody can use a remote screen for hours.
			if d.receiving.enter(programLane) != (tc.want == "viewer") || !d.receiving.enter(checkLane) || !d.receiving.enter(verifyLane) {
				t.Fatal("the receiver must take only short checks while an update waits, unless a person holds it up")
			}
			if _, err := d.saveUpdateProjects(target, true); errors.Is(err, errUpdatePostponed) != (tc.want != "") {
				t.Fatal("automatic restart", err)
			}
			if _, err := d.saveUpdateProjects(target, false); err != nil {
				t.Fatal("a person can always restart", err)
			}
			// That attempt postpones the next one, so the receiver is free again.
			if automatic, _ := d.planUpdate(target); automatic || !d.receiving.enter(programLane) {
				t.Fatal("the receiver still refuses work")
			}
			d.receiving.setClosed(true)
			if automatic, _ := d.planUpdate(""); automatic || d.receiving.isClosed() {
				t.Fatal("a withdrawn update still blocks the receiver")
			}
		})
	}
}

func TestReceiverStartsNoReviewWhileARestartIsDue(t *testing.T) {
	f := newCompletionFixture(t, "Published the approved guide.")
	started, finish := make(chan struct{}), make(chan struct{})
	r := folderReceiver{desktop: f.d, secret: "local", agents: []agentworker.Agent{{Name: "claude", Run: func(context.Context, string, any) (string, error) {
		close(started)
		<-finish
		return "NEEDS_AGENT", nil
	}}}}
	monitor := func() (stop func()) {
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		wg.Go(func() { r.monitor(ctx) })
		return func() { cancel(); wg.Wait() }
	}
	slots := func() map[string]bool {
		ws, problem := f.d.resolveTaskWorkspace(f.entry.Project.Folders[0].Path)
		if problem != nil {
			t.Fatal(problem)
		}
		offers, err := f.d.handoffSession(ws).ListWorkers(t.Context(), handoff.WorkerFilter{})
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		for _, w := range offers.Workers {
			found[w.ExecutionSlot] = true
		}
		return found
	}
	f.d.receiving.setClosed(true)
	stop := monitor()
	awaitPeer(t, "a short check while a restart is due", func() bool { return len(f.row(t).Questions) == 1 })
	select {
	case <-started:
		t.Error("started a review that the restart would end")
	case <-time.After(300 * time.Millisecond):
	}
	if found := slots(); !found["busy"] || found["idle"] {
		t.Errorf("offered capacity before a restart: %v", found)
	}
	stop()
	f.d.receiving.setClosed(false)
	stop = monitor()
	defer stop()
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("the review did not start")
	}
	if got := f.d.interruptions().first(); got != "work" {
		t.Errorf("a running review reads as %q", got)
	}
	close(finish)
	awaitPeer(t, "the end of the review", func() bool { return len(f.d.interruptions()) == 0 })
}
