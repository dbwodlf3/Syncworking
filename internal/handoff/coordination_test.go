package handoff

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/hostload"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func modelOffer(t *testing.T, s *Session, alias string, tags ...string) LocalService {
	t.Helper()
	pct, mib := 80, uint64(8192)
	return LocalService{Kind: ModelSession, Name: "Claude", Capabilities: "test sessions", Tags: tags,
		Resources: &hostload.Snapshot{SampledAt: time.Now(), LogicalCPUs: 8, CPUIdlePercent: &pct, AvailableMemoryMiB: &mib, TotalMemoryMiB: 16384},
		Indexed:   func(File) bool { return true },
		Model: &ModelService{Profile: AgentProfile{Tool: "Claude", AccountAlias: alias}, Identity: alias, Directory: t.TempDir(), Timeout: 20 * time.Second,
			Seat: SessionSeat{Slots: 1, Status: "ready", Remaining: 5, DailyLimit: 5}, Allowed: func() bool { return true },
			Reserve: func() (func(), bool) { return func() {}, true }, Run: func(context.Context, ModelTurn) (string, error) { return "review", nil }},
	}
}

func newPlan(t *testing.T) (*Session, SessionOwner, Orchestrate) {
	t.Helper()
	s := testPeer(t, "Lead PC")
	s.LocalDeviceID = func() string { return "leadpc" }
	key := strings.Repeat("a", 32)
	root := SessionOwner{ID: manifest.ScopedID("task", "shared", key), Title: "Check the UI", Agent: "Lead", Profile: AgentProfile{Tool: "Codex", AccountAlias: "alpha"}, Enabled: true, Limit: 3}
	plan := Orchestrate{TaskKey: key, Units: []SessionUnit{
		{Ref: "ui", Title: "Check keyboard", Instructions: "Write a report", Effort: "standard", Independent: true},
		{Ref: "docs", Title: "Check the help", Instructions: "Write a patch", Effort: "standard", Independent: true},
	}}
	return s, root, plan
}

func TestSelectiveSessions(t *testing.T) {
	s, root, plan := newPlan(t)
	seat := modelOffer(t, s, "one", "ui")
	if _, err := s.OfferLocal("local", seat); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		res, err := s.Orchestrate(t.Context(), root, plan)
		if err != nil || res.Reason != want || slices.ContainsFunc(res.Parts, func(p Placement) bool { return p.ID != "" }) {
			t.Fatal(want, res, err)
		}
		jobs, err := s.List(t.Context(), Filter{})
		if err != nil || len(jobs.Handoffs) > 0 {
			t.Fatal("unexpected paid session", jobs, err)
		}
	}
	plan.Mode = "solo"
	check("solo")
	root.Solo = true
	plan.Mode = "parallel"
	check("solo")
	root.Solo = false
	root.Enabled = false
	check("disabled")
	root.Enabled = true
	plan.Mode = "auto"
	plan.Units[1].Independent = false
	check("simple")
	plan.Units[1].Independent = true
	plan.Units[1].Effort = "small"
	check("simple")
	plan.Units[1].Effort = "standard"
	plan.Preview = true
	check("parallel")
	plan.Preview = false
	plan.Units[1].Ref = plan.Units[0].Ref
	if _, err := s.Orchestrate(t.Context(), root, plan); err == nil {
		t.Fatal("duplicate ref")
	}
	if _, err := s.Request(t.Context(), Request{Service: ModelSession}); err == nil {
		t.Fatal("direct unmanaged request accepted")
	}
}

func TestSessionPlacementAndRetry(t *testing.T) {
	s, root, plan := newPlan(t)
	ctx := t.Context()
	remote := testPeer(t, "Team PC")
	remote.LocalDeviceID = func() string { return "remote" }
	links := map[string]bool{"remote": true}
	s.ConnectedDevices = func() (map[string]bool, error) { return links, nil }
	for _, label := range []string{"a", "b"} {
		p := modelOffer(t, s, label, "ui")
		if _, err := s.OfferLocal("local", p); err != nil {
			t.Fatal(err)
		}
	}
	p := modelOffer(t, remote, "other", "docs")
	p.Model.Seat.GPU = GPUReading{FreeMiB: 3000, TotalMiB: 4096, SampledAt: time.Now().UTC()}
	offer, err := remote.OfferLocal("remote", p)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, remote, s, "worker", offer.ID)
	plan.Units[0].RequiredTags = []string{"ui"}
	plan.Units[1].RequiredTags = []string{"docs"}
	plan.Units[1].MinVRAM = 2048
	plan.Preview = true
	sim, err := s.Orchestrate(ctx, root, plan)
	if err != nil || sim.Parts[0].Decision != "proposed" || sim.Parts[1].WorkerID != offer.ID {
		t.Fatal(sim, err)
	}
	plan.Units[1].MinVRAM = 4096
	no, err := s.Orchestrate(ctx, root, plan)
	if err != nil || no.Parts[1].Reason != "no_capacity" {
		t.Fatal("placed without required VRAM", no, err)
	}
	plan.Units[1].MinVRAM = 2048
	plan.Preview = false
	res, err := s.Orchestrate(ctx, root, plan)
	if err != nil || res.Parts[0].Decision != "dispatched" || res.Parts[1].Decision != "dispatched" || res.Parts[0].WorkerDevice == res.Parts[1].WorkerDevice {
		t.Fatal(res, err)
	}
	links["remote"] = false
	retry, err := s.Orchestrate(ctx, root, plan)
	if err != nil || retry.Parts[0].Decision != "existing" || retry.Parts[1].ID != res.Parts[1].ID {
		t.Fatal("retry moved the job", retry, err)
	}
	plan.Units[0].Title = "different"
	if _, err := s.Orchestrate(ctx, root, plan); err == nil {
		t.Fatal("reused ref changed the work")
	}
	plan.Units[0].Ref = "extra"
	root.Limit = 2
	out, err := s.Orchestrate(ctx, root, plan)
	if err != nil || out.Parts[0].Reason != "limit" {
		t.Fatal(out, err)
	}
	all, err := s.ManageSessions(ctx, root.ID, SessionControl{TaskKey: plan.TaskKey, Action: "cancel_all"})
	if err != nil || len(all.Handoffs) != 2 || slices.ContainsFunc(all.Handoffs, func(j Summary) bool { return j.State != "cancelled" }) {
		t.Fatal(all, err)
	}
}

func TestSessionsPreserveScarceSkillsAndQuota(t *testing.T) {
	s, root, in := newPlan(t)
	ctx := t.Context()
	for i, name := range []string{"expert", "spare", "low", "empty"} {
		p := modelOffer(t, s, name)
		if i == 0 {
			p.Tags = []string{"special"}
		}
		p.Model.Seat.Provider = ProviderHeadroom{Known: true, RemainingPercent: []int{96, 64, 10, 0}[i], Blocked: i == 3, CheckedAt: time.Now().UTC()}
		if _, err := s.OfferLocal("local", p); err != nil {
			t.Fatal(err)
		}
	}
	in.Units[1].RequiredTags = []string{"special"}
	in.Preview = true
	res, err := s.Orchestrate(ctx, root, in)
	if err != nil || res.Parts[0].WorkerProfile.AccountAlias != "spare" || res.Parts[1].WorkerProfile.AccountAlias != "expert" {
		t.Fatal(res, err)
	}
	in.Preview = false
	res, err = s.Orchestrate(ctx, root, in)
	if err != nil || res.Parts[0].Decision != "dispatched" || res.Parts[1].Decision != "dispatched" {
		t.Fatal(res, err)
	}
	in.Units[0].Ref = "new"
	in.Units[1].Title = "conflicting retry"
	if _, err = s.Orchestrate(ctx, root, in); err == nil {
		t.Fatal("mismatched retry allowed")
	}
	list, err := s.List(ctx, Filter{})
	if err != nil || len(list.Handoffs) != 2 {
		t.Fatal("partial dispatch before invalid retry", err, list)
	}
}

func TestSessionPlacementHonorsPinnedAccount(t *testing.T) {
	s, root, plan := newPlan(t)
	plan.Mode, plan.Units = "parallel", plan.Units[:1]
	selected := modelOffer(t, s, "selected")
	other := modelOffer(t, s, "other")
	other.Model.Seat.Slots = 4 // Preferred by automatic selection.
	if _, err := s.OfferLocal("local", other); err != nil {
		t.Fatal(err)
	}
	plan.Units[0].WorkerID = selected.WorkerID(s.folderID, "local")
	for _, preview := range []bool{true, false} {
		plan.Preview = preview
		got, err := s.Orchestrate(t.Context(), root, plan)
		if err != nil || got.Parts[0].Decision != "local" || got.Parts[0].WorkerID != "" {
			t.Fatalf("substituted a different account: %+v, %v", got, err)
		}
	}
	if _, err := s.OfferLocal("local", selected); err != nil {
		t.Fatal(err)
	}
	for _, preview := range []bool{true, false} {
		plan.Preview = preview
		got, err := s.Orchestrate(t.Context(), root, plan)
		if err != nil || got.Parts[0].WorkerID != plan.Units[0].WorkerID {
			t.Fatalf("ignored the selected account: %+v, %v", got, err)
		}
	}
}

func TestSessionCapacityFallback(t *testing.T) {
	s, root, in := newPlan(t)
	remote := testPeer(t, "large")
	remote.LocalDeviceID = func() string { return "peer" }
	s.ConnectedDevices = func() (map[string]bool, error) { return map[string]bool{"peer": true}, nil }
	p := modelOffer(t, remote, "helper")
	w, err := remote.OfferLocal("peer", p)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, remote, s, "worker", w.ID)
	in.Units = in.Units[:1]
	in.Preview = true
	low := uint64(500)
	s.LocalResources = func() *hostload.Snapshot {
		return &hostload.Snapshot{AvailableMemoryMiB: &low, TotalMemoryMiB: 8192, SampledAt: time.Now()}
	}
	res, err := s.Orchestrate(t.Context(), root, in)
	if err != nil || res.Reason != "capacity" || res.Parts[0].WorkerID != w.ID {
		t.Fatal(res, err)
	}
	s.ConnectedDevices = func() (map[string]bool, error) { return nil, errors.New("offline") }
	res, err = s.Orchestrate(t.Context(), root, in)
	if err != nil || res.Reason != "no_capacity" || res.Parts[0].Decision != "local" {
		t.Fatal(res, err)
	}
}

func TestModelSessionTurnAndQuestion(t *testing.T) {
	ctx := t.Context()
	s, root, plan := newPlan(t)
	plan.Mode, plan.Units = "parallel", plan.Units[:1]
	plan.Units[0].InputPaths = []string{"source.txt"}
	writeInput(t, s, "source.txt", []byte("version"))
	p := modelOffer(t, s, "review")
	runs := 0
	p.Model.Run = func(_ context.Context, turn ModelTurn) (string, error) {
		runs++
		if turn.Files["source.txt"] != "version" || turn.OutputName != "result.md" {
			t.Fatal(turn)
		}
		if runs == 1 {
			return "QUESTION Which version?", nil
		}
		if turn.Question != "Which version?" || turn.Reply != "v2" {
			t.Fatal("clarification lost", turn)
		}
		return "reviewed v2", nil
	}
	if _, err := s.OfferLocal("secret", p); err != nil {
		t.Fatal(err)
	}
	placed, err := s.Orchestrate(ctx, root, plan)
	if err != nil || placed.Parts[0].ID == "" {
		t.Fatal(placed, err)
	}
	id := placed.Parts[0].ID
	run := func(want string) {
		t.Helper()
		if err := s.Receive(ctx, "secret", p, id); err != nil {
			t.Fatal(err)
		}
		d, err := s.Lookup(ctx, Lookup{ID: id})
		if err != nil || d.State != want {
			t.Fatal(want, d, err)
		}
	}
	writeInput(t, s, "source.txt", []byte("changed"))
	run("waiting")
	writeInput(t, s, "source.txt", []byte("version"))
	run("issue")
	run("issue")
	if runs != 1 {
		t.Fatal("automatic repeat while waiting", runs)
	}
	if _, err := s.ManageSessions(ctx, root.ID, SessionControl{TaskKey: plan.TaskKey, Action: "reply", Ref: "ui", Note: "v2"}); err != nil {
		t.Fatal(err)
	}
	run("completed")
	run("completed")
	if runs != 2 {
		t.Fatal(runs)
	}
	d, err := s.Lookup(ctx, Lookup{ID: id, Verify: "outputs"})
	if err != nil || !d.Verification.AllReady || d.Request.OutputPaths[0] != "handoffs/"+id+"/result.md" {
		t.Fatal(d, err)
	}
	original, _ := os.ReadFile(filepath.Join(s.root, "source.txt"))
	result, _ := os.ReadFile(filepath.Join(s.root, d.Request.OutputPaths[0]))
	if string(original) != "version" || string(result) != "reviewed v2" {
		t.Fatal("wrong publication")
	}
}

func TestSessionSpecialistAndTree(t *testing.T) {
	s, root, plan := newPlan(t)
	ctx := t.Context()
	root.AllowHelpers = true
	root.Limit = 2
	plan.Units[0].AllowHelper = true
	plan.Units[0].RequiredTags = []string{"ui"}
	p, q := modelOffer(t, s, "first", "ui"), modelOffer(t, s, "second", "docs")
	p.Model.AllowHelpers = true
	p.Model.Run = func(_ context.Context, turn ModelTurn) (string, error) {
		if turn.CanDelegate {
			return `HELP {"title":"Check copy","instructions":"Check labels","tags":["docs"]}`, nil
		}
		if turn.Advice != "review" {
			return "", errors.New("missing helper")
		}
		return "merged", nil
	}
	for _, offer := range []LocalService{p, q} {
		if _, err := s.OfferLocal("secret", offer); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.Orchestrate(ctx, root, plan)
	if err != nil || res.Parts[1].Reason != "limit" {
		t.Fatal(res, err)
	}
	parent := res.Parts[0].ID
	done := make(chan error, 1)
	go func() { done <- s.Receive(ctx, "secret", p, parent) }()
	for until := time.Now().Add(6 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		all, err := s.List(ctx, Filter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(all.Handoffs) == 2 {
			child := all.Handoffs[0]
			if child.ID == parent {
				child = all.Handoffs[1]
			}
			if child.Session.ParentID != parent || child.Session.Depth != 2 || child.Session.AllowHelper || child.Session.RootID != root.ID ||
				child.WorkerProfile != q.Model.Profile || child.Profile != p.Model.Profile {
				t.Fatal(child)
			}
			if err := s.Receive(ctx, "secret", q, child.ID); err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(until) {
			t.Fatal("child did not start", all)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	d, err := s.Lookup(ctx, Lookup{ID: parent, Verify: "outputs"})
	if err != nil || d.State != "completed" || !d.Verification.AllReady {
		t.Fatal(d, err)
	}
}

func TestSessionWithdrawalAndCrash(t *testing.T) {
	for _, stop := range []string{"cancel", "withdraw", "crash"} {
		t.Run(stop, func(t *testing.T) {
			s, root, plan := newPlan(t)
			p := modelOffer(t, s, "one")
			var disabled atomic.Bool
			started := make(chan struct{})
			p.Model.Allowed = func() bool { return !disabled.Load() }
			p.Model.Run = func(ctx context.Context, turn ModelTurn) (string, error) {
				close(started)
				<-ctx.Done()
				return "", ctx.Err()
			}
			_, err := s.OfferLocal("secret", p)
			if err != nil {
				t.Fatal(err)
			}
			out, err := s.Orchestrate(t.Context(), root, plan)
			if err != nil || out.Parts[0].ID == "" {
				t.Fatal(out, err)
			}
			id := out.Parts[0].ID
			if stop == "crash" {
				_, err := s.Report(t.Context(), Progress{ID: id, WorkerKey: p.key(s.folderID, "secret"), Status: "working", Note: "started"})
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Receive(t.Context(), "secret", p, id); err != nil {
					t.Fatal(err)
				}
			} else {
				ended := make(chan error, 1)
				go func() { ended <- s.Receive(t.Context(), "secret", p, id) }()
				select {
				case <-started:
				case <-time.After(4 * time.Second):
					t.Fatal("not started")
				}
				if stop == "cancel" {
					if err := s.CancelLocal(id); err != nil {
						t.Fatal(err)
					}
				} else {
					disabled.Store(true)
				}
				select {
				case <-ended:
				case <-time.After(4 * time.Second):
					t.Fatal("not stopped")
				}
			}
			d, err := s.Lookup(t.Context(), Lookup{ID: id})
			if err != nil || (d.State != "cancelled" && d.State != "interrupted") {
				t.Fatal(d, err)
			}
		})
	}
}
