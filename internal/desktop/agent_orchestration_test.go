package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/hostload"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// This executable plays the provider in the two-installation test. It checks the
// private profile, process isolation, stdin and the actual output contract.
func TestMain(m *testing.M) {
	if os.Getenv("SYNCWORKING_MODEL_FIXTURE") != "" && len(os.Args) > 1 && os.Args[1] == "app-server" {
		os.Stdout.WriteString("{\"id\":1,\"result\":{}}\n{\"id\":2,\"result\":{\"rateLimits\":{\"primary\":{\"usedPercent\":25}}}}\n")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	if parent := os.Getenv("SYNCWORKING_MODEL_FIXTURE"); parent != "" && len(os.Args) > 1 && (os.Args[1] == "login" || os.Args[1] == "exec") {
		home := os.Getenv("CODEX_HOME")
		if filepath.Dir(home) != parent {
			os.Exit(2)
		}
		if os.Args[1] == "login" {
			os.Exit(0)
		}
		data, err := io.ReadAll(os.Stdin)
		dir, _ := os.Getwd()
		index := slices.Index(os.Args, "--output-last-message")
		if err != nil || !strings.HasPrefix(filepath.Base(dir), "turn-") || !strings.Contains(string(data), "scene abc") || index < 0 || !slices.Contains(os.Args, "read-only") {
			os.Exit(3)
		}
		if err := os.WriteFile(os.Args[index+1], []byte("Result from "+filepath.Base(home)), 0600); err != nil {
			os.Exit(4)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testAccount(alias, home string) SessionAccount {
	return SessionAccount{Provider: "codex", Alias: alias, Home: home, Enabled: true, Slots: 1, DailyLimit: 4, Timeout: 60, Tags: []string{alias}}
}
func testSessionResources() *hostload.Snapshot {
	idle, free := 80, uint64(8192)
	return &hostload.Snapshot{SampledAt: time.Now().UTC(), LogicalCPUs: 8, CPUIdlePercent: &idle, AvailableMemoryMiB: &free, TotalMemoryMiB: 16384}
}

func TestManagedSessionsAcrossPeers(t *testing.T) {
	testProgramPeers(t, "sessions")
}

func verifyManagedPeers(t *testing.T, host, guest *Desktop, created, joined projects.Entry, client *mcp.ClientSession) {
	t.Helper()
	host.stateDir, guest.stateDir = t.TempDir(), t.TempDir()
	home := t.TempDir()
	t.Setenv("SYNCWORKING_MODEL_FIXTURE", home)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	host.modelPool.load, guest.modelPool.load = testSessionResources, testSessionResources
	guest.modelPool.clients = func([]string) map[string]agentworker.Installation {
		return map[string]agentworker.Installation{"codex": {Name: "codex", Path: exe}}
	}
	first, other := created.Project.Folders[0], joined.Project.Folders[0]
	if err := host.SetSessionSettings(created.ID, first.ID, SessionSettings{Auto: true, Limit: 2}); err != nil {
		t.Fatal(err)
	}
	settings := SessionSettings{Limit: 3}
	for _, name := range []string{"ui", "docs"} {
		path := filepath.Join(home, name)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		settings.Accounts = append(settings.Accounts, testAccount(name, path))
	}
	if err := guest.SetSessionSettings(joined.ID, other.ID, settings); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	for i, d := range []*Desktop{host, guest} {
		r := &folderReceiver{desktop: d, secret: []string{"sending", "receiving"}[i], state: d.stateDir}
		wg.Go(func() { r.monitor(ctx) })
	}
	key := strings.Repeat("1", 32)
	var task TaskReport
	mcpCall(t, client, "start_task", map[string]any{"task_key": key, "agent": "Lead", "title": "Implement the scene", "profile": handoff.AgentProfile{Tool: "Claude", AccountAlias: "lead"}}, &task)
	if task.Delegation == nil || !task.Delegation.Auto {
		t.Fatal("lead did not receive policy", task)
	}
	awaitPeer(t, "two session accounts", func() bool {
		var board agentapi.Cluster
		mcpCall(t, client, "get_cluster", handoff.Empty{}, &board)
		return board.Counts.ReadyAccounts == 2 && len(board.Workers) > 0 && slices.ContainsFunc(board.Workers, func(w agentapi.ClusterWorker) bool {
			return w.Seat != nil && w.Seat.Provider.Known && w.Seat.Provider.RemainingPercent == 75
		})
	})
	in := handoff.Orchestrate{TaskKey: key}
	for _, name := range []string{"ui", "docs"} {
		in.Units = append(in.Units, handoff.SessionUnit{Ref: name, Title: "Build " + name, Instructions: "Write the result", Independent: true, Effort: "standard", InputPaths: []string{"scene.txt"}, OutputName: name + ".md", RequiredTags: []string{name}})
	}
	var result handoff.Distribution
	mcpCall(t, client, "orchestrate_work", in, &result)
	if len(result.Parts) != 2 {
		t.Fatal(result)
	}
	for _, part := range result.Parts {
		if part.Decision != "dispatched" || part.WorkerProfile.AccountAlias != part.Ref {
			t.Fatal(result)
		}
	}
	awaitPeer(t, "session output delivery to the lead", func() bool {
		var tracked handoff.List
		mcpCall(t, client, "manage_sessions", handoff.SessionControl{TaskKey: key}, &tracked)
		if len(tracked.Handoffs) != 2 {
			return false
		}
		for _, item := range tracked.Handoffs {
			if item.State == "declined" || item.Status == "declined" {
				t.Fatal(item)
			}
			if item.State != "completed" || item.Delivery == nil {
				return false
			}
		}
		return true
	})
	mcpCall(t, client, "orchestrate_work", in, &result)
	for _, part := range result.Parts {
		if part.Decision != "existing" {
			t.Fatal("duplicate billing on retry", part)
		}
		data, err := os.ReadFile(filepath.Join(first.Path, part.Output))
		if err != nil || string(data) != "Result from "+part.Ref {
			t.Fatal("wrong account", string(data), err)
		}
	}
	board, err := host.ProjectCluster(created.ID)
	if err != nil || len(board.Sessions) != 2 || board.Sessions[0].Session.RootID != task.ID {
		t.Fatal("missing tree", board, err)
	}
	raw, _ := json.Marshal(board)
	if strings.Contains(string(raw), home) || strings.Contains(string(raw), key) {
		t.Fatal("leaked private configuration")
	}
	mcpCall(t, client, "complete_task", map[string]any{"task_key": key, "note": "Verified both outputs"}, nil)
	for _, a := range settings.Accounts {
		account, _, err := a.binding(nil)
		if err != nil {
			t.Fatal(err)
		}
		usage, err := readUsage(filepath.Join(guest.accountDirectory(), "usage-"+account+".local.json"), time.Now())
		if err != nil || usage.Calls != 1 {
			t.Fatal("unexpected local charge", usage, err)
		}
	}
}

func TestSessionOwnerAndSolo(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), stateDir: t.TempDir()}
	entry := registerAgentProject(t, d, "Development")
	folder := entry.Project.Folders[0]
	client := mcpSession(t, d, folder.Path)
	settings, err := d.SessionSettings(entry.ID, folder.ID)
	if err != nil || settings.Auto || len(settings.Accounts) > 0 {
		t.Fatal("sessions were not opt-in")
	}
	var task TaskReport
	key := strings.Repeat("b", 32)
	mcpCall(t, client, "start_task", map[string]any{"agent": "Primary", "task_key": key, "title": "Just edit"}, &task)
	plan := handoff.Orchestrate{TaskKey: key, Mode: "parallel", Units: []handoff.SessionUnit{{Title: "One", Ref: "unit", Effort: "heavy", Independent: true, Instructions: "Report"}}}
	var out handoff.Distribution
	mcpCall(t, client, "orchestrate_work", plan, &out)
	if out.Reason != "disabled" {
		t.Fatal(out)
	}
	settings.Auto = true
	if err = d.SetSessionSettings(entry.ID, folder.ID, settings); err != nil {
		t.Fatal(err)
	}
	if err = d.KeepTaskSolo(entry.ID, folder.ID, task.ID, task.Revision+1); err == nil {
		t.Fatal("stale revision accepted")
	}
	if err = d.KeepTaskSolo(entry.ID, folder.ID, task.ID, task.Revision); err != nil {
		t.Fatal(err)
	}
	mcpCall(t, client, "orchestrate_work", plan, &out)
	if out.Reason != "solo" {
		t.Fatal("human solo request ignored", out)
	}
	start := map[string]any{"agent": "Primary", "task_key": key, "title": "My job", "solo": true}
	mcpCall(t, client, "start_task", start, &task)
	delete(start, "solo")
	mcpCall(t, client, "start_task", start, &task)
	if !task.Solo || task.Delegation.Auto {
		t.Fatal("solo was not sticky", task)
	}
	mcpCall(t, client, "orchestrate_work", plan, &out)
	if out.Reason != "solo" || out.Parts[0].Decision != "local" {
		t.Fatal(out)
	}
	plan.TaskKey = task.ID
	rejectedTool(t, client, "orchestrate_work", plan)
	rejectedTool(t, client, "manage_sessions", handoff.SessionControl{TaskKey: task.ID, Action: "cancel_all"})
	rejectedTool(t, client, "orchestrate_work", map[string]any{"task_key": key, "executable": "untrusted"})
	mcpCall(t, client, "complete_task", map[string]any{"task_key": key, "note": "Done"}, nil)
	plan.TaskKey = key
	rejectedTool(t, client, "orchestrate_work", plan)
}

func TestSessionBudgetsAndDirectoryIsolation(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), stateDir: t.TempDir()}
	entry := registerAgentProject(t, d, "Studio")
	folder := entry.Project.Folders[0]
	profile := testAccount("one", t.TempDir())
	save := func(accounts ...SessionAccount) error {
		return d.SetSessionSettings(entry.ID, folder.ID, SessionSettings{Limit: 3, Accounts: accounts})
	}
	if err := save(profile, testAccount("two", profile.Home)); err == nil {
		t.Fatal("duplicate account")
	}
	if err := save(testAccount("one", folder.Path)); err == nil {
		t.Fatal("shared login profile")
	}
	if err := save(testAccount("name@example.org", profile.Home)); err == nil {
		t.Fatal("email alias")
	}
	if err := save(profile); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(d.accountDirectory(), "limit.local.json")
	p := &d.modelPool
	done, ok := p.reserve("one", 1)
	if !ok {
		t.Fatal("first reservation")
	}
	if _, ok := p.reserve("one", 1); ok {
		t.Fatal("overbooking")
	}
	other, ok := p.reserve("two", 1)
	if !ok {
		t.Fatal("unrelated account blocked")
	}
	done()
	other()
	var okCalls atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if p.debit(file, 3) == nil {
				okCalls.Add(1)
			}
		})
	}
	wg.Wait()
	if okCalls.Load() != 3 {
		t.Fatal("daily cap", okCalls.Load())
	}
	var restarted sessionPool
	if err := restarted.debit(file, 3); !errors.Is(err, agentworker.ErrQuota) {
		t.Fatal("lost budget on restart", err)
	}
	restarted.pause(file)
	if seat := restarted.seat("one", file, profile, "ready"); seat.Status != "cooldown" || seat.Remaining != 1 {
		t.Fatal(seat)
	}
}

func TestClusterGPUReading(t *testing.T) {
	now := time.Now()
	g := parseSessionGPU("invalid\n2000, 4096, 12\n6000, 16384, 40\n9000, 8000, 15", now)
	if g.FreeMiB != 6000 || g.IdlePercent != 60 || g.Meets(7000, now) || !g.Meets(6000, now) || g.Meets(1, now.Add(10*time.Minute)) {
		t.Fatal(g)
	}
}

func TestDamagedSessionUsageDoesNotRestoreBudget(t *testing.T) {
	file := filepath.Join(t.TempDir(), "usage.local.json")
	day := time.Now().UTC().Format(time.DateOnly)
	pool := new(sessionPool)
	for _, data := range []string{
		"{", "null", "{}", `{"day":"` + day + `"}`, `{"day":"invalid","calls":1}`,
		`{"day":"` + day + `","calls":-1}`, `{"day":"9999-12-31","calls":0}`,
	} {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		for login, want := range map[string]string{"ready": "unavailable", "checking": "checking", "signed_out": "signed_out"} {
			seat := pool.seat("one", file, SessionAccount{DailyLimit: 2, Slots: 1}, login)
			if seat.Status != want || seat.Remaining != 0 {
				t.Errorf("advertised a damaged budget for %s: %+v", login, seat)
			}
		}
		if err := pool.debit(file, 2); err == nil {
			t.Errorf("charged against an unreadable daily record: %s", data)
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != data {
			t.Error("replaced a damaged usage record")
		}
	}
}

func TestSessionUsageRollsOverAtUTCMidnight(t *testing.T) {
	file := filepath.Join(t.TempDir(), "usage.local.json")
	putFixture(t, file, `{"day":"2026-01-01","calls":2,"cooldown":"2026-01-02T00:10:00Z"}`)
	end := time.Date(2026, 1, 1, 23, 59, 59, 0, time.UTC)
	for offset, want := range []int{2, 0} {
		now := end.Add(time.Duration(offset) * time.Second).In(time.FixedZone("local", 3600))
		if usage, err := readUsage(file, now); err != nil || usage.Calls != want || !usage.Cooldown.After(now) {
			t.Fatalf("unexpected rollover at %v: %+v, %v", now, usage, err)
		}
	}
}

func TestUnreadableSessionSettingsKeepQueuedRequests(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), stateDir: t.TempDir()}
	entry := registerAgentProject(t, d, "Sessions")
	dir, folder := d.projectManifestDir(entry), entry.Project.Folders[0].ID
	writer, err := manifest.WriterID(dir)
	if err != nil {
		t.Fatal(err)
	}
	id, root := strings.Repeat("a", 32), strings.Repeat("b", 32)
	job := handoff.Job{ID: id, WorkerID: strings.Repeat("c", 32), Service: handoff.ModelSession, CreatedAt: time.Now().UTC(),
		WorkerProfile: handoff.AgentProfile{Tool: "Codex", AccountAlias: "one"}, OutputPaths: []string{"handoffs/" + id + "/result.md"},
		Session: &handoff.SessionLink{Depth: 1, Reason: "parallel", Ref: "review", RootID: root, ParentID: root, RootTitle: "Review"}}
	record := map[string]any{"owner": strings.Repeat("d", 24), "target": writer, "value": job}
	if err := manifest.Write(filepath.Join(dir, "request-"+folder+"."+id+".json"), record); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(d.accountDirectory(), 0700); err != nil {
		t.Fatal(err)
	}
	r := folderReceiver{desktop: d, secret: "test"}
	for settings, want := range map[string]int{"{": 0, `{"limit":3,"accounts":[]}`: 1} {
		putFixture(t, d.settingsPath(entry.ID, folder), settings)
		work, err := r.collect(t.Context())
		if err != nil || len(work) != want || want == 1 && work[0].lane != checkLane {
			t.Errorf("settings %q: got %d jobs, want %d: %v", settings, len(work), want, err)
		}
	}
}
