package desktop

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func TestRejectedComputeProfileIsShown(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Render")
	folder, state := entry.Project.Folders[0].ID, t.TempDir()
	if err := os.Mkdir(filepath.Join(state, "compute"), 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	valid := handoff.Program{Name: "export", Description: "Export the scene", Executable: exe, ProgramFiles: handoff.ProgramFiles{Outputs: []string{"result.txt"}}}
	missing := valid
	missing.Name, missing.Executable = "render", filepath.Join(state, "missing.exe")
	r := folderReceiver{desktop: d, state: state, secret: "receiver"}
	problems := func(profiles ...handoff.Program) (window, agent []handoff.ProfileProblem) {
		t.Helper()
		if err := atomicfile.WriteJSON(filepath.Join(state, "compute", folder+".local.json"), profiles); err != nil {
			t.Fatal(err)
		}
		if _, err := r.collect(t.Context()); err != nil {
			t.Fatal(err)
		}
		list, err := d.Projects()
		if err != nil {
			t.Fatal(err)
		}
		var project struct {
			Problems map[string][]handoff.ProfileProblem `json:"compute_profile_problems"`
		}
		credentialRequest(t, d, "manage-token", "GET", "/api/v1/projects/"+entry.ID, nil, 200, &project)
		return list.ProfileProblems[folder], project.Problems[folder]
	}
	window, agent := problems(valid, missing)
	for _, shown := range [][]handoff.ProfileProblem{window, agent} {
		if len(shown) != 1 || shown[0].Profile != "render" || shown[0].Code != "profile.executable-missing" || shown[0].File != folder+".local.json" {
			t.Fatal(shown)
		}
	}
	if window, agent = problems(valid); len(window)+len(agent) != 0 {
		t.Fatal("still shows a corrected mistake", window, agent)
	}
}

func TestCancelAgentHandoff(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry, other := registerAgentProject(t, d, "Build"), registerAgentProject(t, d, "Other")
	folder := entry.Project.Folders[0]
	client := mcpSession(t, d, folder.Path)
	var worker handoff.Worker
	mcpCall(t, client, "advertise_worker", handoff.Advertise{WorkerKey: strings.Repeat("a", 32), Agent: "Builder", Capabilities: "Build", Available: true}, &worker)
	request := func(key string) handoff.Job {
		t.Helper()
		var job handoff.Job
		mcpCall(t, client, "request_handoff", handoff.Request{RequestKey: strings.Repeat(key, 32), Agent: "Editor", Title: "Build " + key,
			Instructions: "Build it", Requirements: "Build", WorkerID: worker.ID, OutputPaths: []string{key + ".txt"}}, &job)
		return job
	}
	row := func(id string) handoff.Summary {
		t.Helper()
		rows, err := d.ProjectHandoffs(entry.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ID == id {
				return row
			}
		}
		t.Fatal("missing request", id, rows)
		return handoff.Summary{}
	}
	open := request("0")
	first := request("1")
	if r := row(first.ID); !r.CanCancel || r.State != "requested" || r.FolderID != folder.ID {
		t.Fatalf("%+v", r)
	}
	for _, wrong := range [][3]string{{other.ID, folder.ID, first.ID}, {entry.ID, other.Project.Folders[0].ID, first.ID}, {entry.ID, folder.ID, strings.Repeat("0", 32)}} {
		if err := d.CancelAgentHandoff(wrong[0], wrong[1], wrong[2]); err == nil {
			t.Fatal("cancelled something else", wrong)
		}
	}
	for range 2 {
		if err := d.CancelAgentHandoff(entry.ID, folder.ID, first.ID); err != nil {
			t.Fatal(err)
		}
	}
	if r := row(first.ID); r.CanCancel || r.State != "cancelled" || r.Code != "cancelled.receiver" {
		t.Fatalf("%+v", r)
	}
	second := request("2")
	mcpCall(t, client, "cancel_handoff", handoff.CancelRequest{RequestKey: strings.Repeat("2", 32)}, nil)
	rejectedTool(t, client, "cancel_handoff", handoff.CancelRequest{RequestKey: strings.Repeat("3", 32)})
	if r := row(second.ID); r.CanCancel || r.State != "cancelled" || r.Code != "cancelled.requester" {
		t.Fatalf("%+v", r)
	}
	// The receiving PC confirms it, also for versions without cancellation.
	r := folderReceiver{desktop: d, secret: "receiver"}
	work, err := r.collect(t.Context())
	if err != nil || len(work) != 1 || work[0].lane != checkLane {
		t.Fatal(work, err)
	}
	if err := work[0].run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if work, err = r.collect(t.Context()); err != nil || len(work) != 0 {
		t.Fatal("confirms again", work, err)
	}
	var page agentapi.HandoffList
	mcpCall(t, client, "list_handoffs", agentapi.HandoffFilter{ListPage: agentapi.ListPage{Limit: 2}}, &page)
	if page.Total != 3 || len(page.Handoffs) != 2 || page.Handoffs[0].ID != open.ID || page.Handoffs[1].ID != second.ID {
		t.Fatal("an older open request comes before the latest finished one", page)
	}
	if message := rejectedTool(t, client, "list_handoffs", agentapi.HandoffFilter{ListPage: agentapi.ListPage{Limit: 501}}); !strings.Contains(message, "500") {
		t.Fatal("the limit was not named", message)
	}
}

// The app ended during a review. At the next start the agent is signed out.
func TestUnfinishedReviewIsHandedBack(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Review")
	folder, dir := entry.Project.Folders[0], d.projectManifestDir(entry)
	pass := func(agents []agentworker.Agent) []incomingWork {
		t.Helper()
		r := folderReceiver{desktop: d, secret: "receiver", agents: agents}
		work, err := r.collect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return work
	}
	signedIn := []agentworker.Agent{{Name: "claude"}}
	pass(signedIn)
	offers, err := handoff.OpenCatalog(dir, folder.ID).WorkerOffers(t.Context(), handoff.WorkerFilter{}, nil)
	reviewer := slices.IndexFunc(offers.Workers, func(w handoff.WorkerStatus) bool { return w.Service == handoff.Review })
	if err != nil || reviewer < 0 {
		t.Fatal("no reviewer", offers, err)
	}
	owner, err := manifest.LocalWriterID(dir)
	if err != nil {
		t.Fatal(err)
	}
	id, now := strings.Repeat("c", 32), time.Now().UTC()
	job := handoff.Job{ID: id, WorkerID: offers.Workers[reviewer].ID, Service: handoff.Review, CreatedAt: now,
		Inputs: []handoff.File{{Path: "notes.md", Bytes: 5, SHA256: strings.Repeat("0", 64)}}, OutputPaths: []string{}}
	report := handoff.Report{Status: "working", Code: "working.checking", Note: "Checking the inputs", Revision: 1, UpdatedAt: now}
	for kind, record := range map[string]map[string]any{
		"request": {"owner": strings.Repeat("b", 24), "target": owner, "value": job}, // From another PC.
		"report":  {"owner": owner, "value": report},
	} {
		if err := manifest.Write(filepath.Join(dir, kind+"-"+folder.ID+"."+id+".json"), record); err != nil {
			t.Fatal(err)
		}
	}
	if work := pass(nil); len(work) != 0 {
		t.Fatal("decided before the agents were known", work)
	}
	if work := pass(signedIn); len(work) != 1 || work[0].lane != modelLane {
		t.Fatal("a signed-in agent does not resume its review", work)
	}
	work := pass([]agentworker.Agent{})
	if len(work) != 1 || work[0].lane != checkLane {
		t.Fatal("the review waits for nobody", work)
	}
	for range 2 {
		if err := work[0].run(t.Context()); err != nil {
			t.Fatal(err)
		}
		rows, err := d.ProjectHandoffs(entry.ID)
		if err != nil || len(rows) != 1 || rows[0].Code != "issue.review" || rows[0].Revision != 2 {
			t.Fatal(rows, err)
		}
	}
}

// At the start of the app the file of a project can be damaged. Its results
// that wait to be published exist only in the private directory.
func TestUnreadableProjectKeepsItsFinishedRun(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Render")
	r := folderReceiver{desktop: d, state: t.TempDir(), secret: "receiver"}
	id, compute := strings.Repeat("c", 32), filepath.Join(r.state, "compute")
	run := filepath.Join(compute, "run-"+id)
	if err := os.MkdirAll(run, 0700); err != nil {
		t.Fatal(err)
	}
	putFixture(t, filepath.Join(compute, entry.Project.Folders[0].ID+"-"+id+".run.local.json"), `{"Inputs":[]}`)
	putFixture(t, filepath.Join(d.library, entry.ID+".json"), "{")
	r.removeLeftovers()
	if _, err := os.Stat(run); err != nil {
		t.Fatal("deleted the only copy of a result", err)
	}
}
