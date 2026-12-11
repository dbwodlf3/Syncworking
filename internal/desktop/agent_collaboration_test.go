package desktop

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func registerAgentProject(t *testing.T, d *Desktop, name string) projects.Entry {
	t.Helper()
	project, err := projects.New(name, []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	entry := projects.Entry{ID: project.ID, Project: project, Role: "host"}
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	return entry
}

// Exercised by the two-process Syncthing admission test after both peers join.
func verifyAgentTaskSync(t *testing.T, host, guest *Desktop, hostID, guestID string) {
	t.Helper()
	const hostTask = "d1d3afe12c604411abb8055894d6ad4c"
	const guestTask = "2f8a82444e54472a9cf2d18f9301b98b"
	hostBase := "/api/v1/projects/" + hostID + "/tasks"
	guestBase := "/api/v1/projects/" + guestID + "/tasks"
	taskRequest(t, host, "PUT", hostBase+"/"+hostTask, taskStart{"Editor / Codex", "Update docs", "docs/"}, 201, nil)
	taskRequest(t, guest, "PUT", guestBase+"/"+guestTask, taskStart{"Renderer / Claude", "Update app", "frontend/"}, 201, nil)
	waitTask := func(d *Desktop, base, id, status, note string) {
		t.Helper()
		deadline := time.Now().Add(40 * time.Second)
		for time.Now().Before(deadline) {
			var list struct{ Tasks []AgentTask }
			taskRequest(t, d, "GET", base, nil, 200, &list)
			for _, task := range list.Tasks {
				if task.ID == id && task.Status == status && task.Note == note {
					return
				}
			}
			time.Sleep(125 * time.Millisecond)
		}
		t.Fatalf("peer did not receive task %s with status %s", id, status)
	}
	waitTask(guest, guestBase, hostTask, "working", "")
	waitTask(host, hostBase, guestTask, "working", "")
	progress := taskUpdate{Revision: 1, Status: "working", Note: "Checking links"}
	taskRequest(t, host, "PATCH", hostBase+"/"+hostTask, progress, 200, nil)
	waitTask(guest, guestBase, hostTask, progress.Status, progress.Note)
	done := taskUpdate{Revision: 2, Status: "completed", Note: "Docs ready"}
	taskRequest(t, host, "PATCH", hostBase+"/"+hostTask, done, 200, nil)
	waitTask(guest, guestBase, hostTask, done.Status, done.Note)
	tasks, err := guest.ProjectTasks(guestID)
	if err != nil || len(tasks) != 2 || tasks[0].ID != guestTask || tasks[1].ID != hostTask || tasks[1].Note != done.Note {
		t.Fatalf("desktop task list on receiving peer: %+v, %v", tasks, err)
	}
}

func taskRequest(t *testing.T, d *Desktop, method, path string, payload any, wantStatus int, result any) {
	t.Helper()
	credentialRequest(t, d, "test-token", method, path, payload, wantStatus, result)
}

func credentialRequest(t *testing.T, d *Desktop, token, method, path string, payload any, wantStatus int, result any) {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(data))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	d.agentHandler("test-token", "manage-token").ServeHTTP(w, r)
	if w.Code != wantStatus {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, wantStatus, w.Body.String())
	}
	if result != nil {
		if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentTaskLifecycle(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Team")
	other := registerAgentProject(t, d, "Other")
	const api = "/api/v1/projects"
	const id = "1c10e765284448ff8a0fc8281c491cbd"
	base := api + "/" + entry.ID + "/tasks"
	path := base + "/" + id
	start := taskStart{Agent: "Editor / Codex", Title: "Document setup", Scope: "docs/install.md"}

	w := httptest.NewRecorder()
	d.agentHandler("test-token", "manage-token").ServeHTTP(w, httptest.NewRequest(http.MethodPut, path, nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated task creation returned %d", w.Code)
	}
	var catalog struct{ Projects []agentProject }
	taskRequest(t, d, "GET", api, nil, 200, &catalog)
	if len(catalog.Projects) != 2 || len(catalog.Projects[1].Folders) != 1 || catalog.Projects[1].Folders[0].Path != entry.Project.Folders[0].Path {
		t.Fatalf("project lookup did not expose the local folder: %+v", catalog)
	}
	taskRequest(t, d, "PUT", base+"/invalid", start, 400, nil)
	taskRequest(t, d, "PUT", path, map[string]string{"agent": start.Agent}, 400, nil)
	taskRequest(t, d, "PUT", api+"/"+strings.Repeat("0", 32)+"/tasks/"+id, start, 404, nil)
	var task AgentTask
	taskRequest(t, d, "PUT", path, start, 201, &task)
	if task.ID != id || task.Status != "working" || task.Revision != 1 || task.CreatedAt.IsZero() || task.Device == "" {
		t.Fatalf("unexpected new task: %+v", task)
	}
	taskRequest(t, d, "PUT", path, start, 200, nil)
	taskRequest(t, d, "PUT", path, taskStart{Agent: "Other", Title: start.Title, Scope: start.Scope}, 409, nil)
	progress := taskUpdate{Revision: 1, Status: "working", Note: "Draft ready"}
	taskRequest(t, d, "PATCH", path, progress, 200, &task)
	taskRequest(t, d, "PATCH", path, progress, 200, &task)
	if task.Revision != 2 || task.Note != progress.Note {
		t.Fatalf("retry changed the task: %+v", task)
	}
	taskRequest(t, d, "PATCH", path, taskUpdate{Revision: 1, Status: "working", Note: "Stale progress"}, 409, nil)
	taskRequest(t, d, "PATCH", path, taskUpdate{Revision: 2, Status: "unknown", Note: "Typo"}, 400, nil)
	var list struct{ Tasks []AgentTask }
	taskRequest(t, d, "GET", base+"?status=working", nil, 200, &list)
	if len(list.Tasks) != 1 || list.Tasks[0] != task {
		t.Fatalf("active tasks = %+v", list.Tasks)
	}
	taskRequest(t, d, "GET", api+"/"+other.ID+"/tasks", nil, 200, &list)
	if list.Tasks == nil || len(list.Tasks) != 0 {
		t.Fatal("unexpected tasks in another project", list.Tasks)
	}
	// Only the manifest travels to a peer, not the local writer identity.
	peer := &Desktop{root: t.TempDir(), library: d.library}
	if err := os.CopyFS(peer.projectManifestDir(entry), os.DirFS(d.projectManifestDir(entry))); err != nil {
		t.Fatal(err)
	}
	done := taskUpdate{Revision: 2, Status: "completed", Note: "Reviewed"}
	taskRequest(t, peer, "PATCH", path, done, 409, nil)
	restarted := &Desktop{root: d.root, library: d.library}
	taskRequest(t, restarted, "PATCH", path, done, 200, &task)
	taskRequest(t, restarted, "PUT", path, start, 200, &task)
	if task.Revision != 3 || task.Status != "completed" {
		t.Fatalf("unexpected completed task: %+v", task)
	}
	taskRequest(t, restarted, "PATCH", path, taskUpdate{Revision: 3, Status: "working", Note: "Reopen"}, 409, nil)
	taskRequest(t, restarted, "GET", base+"?status=working", nil, 200, &list)
	if len(list.Tasks) != 0 {
		t.Fatal("completed task still listed as active")
	}
	taskRequest(t, restarted, "GET", base+"?status=completed", nil, 200, &list)
	if len(list.Tasks) != 1 || list.Tasks[0] != task {
		t.Fatal("completed task missing", list.Tasks)
	}
	tasks, err := restarted.ProjectTasks(entry.ID)
	if err != nil || len(tasks) != 1 || tasks[0].AgentTask != task {
		t.Fatalf("desktop and API task lists disagree: %+v, %v", tasks, err)
	}
	if tasks, err := restarted.ProjectTasks(other.ID); err != nil || tasks == nil || len(tasks) != 0 {
		t.Fatalf("unexpected desktop tasks in empty project: %+v, %v", tasks, err)
	}
}

const (
	taskReportingMarker   = "<!-- syncworking:task-reporting -->"
	folderMCPMarker       = "<!-- syncworking:folder-mcp -->"
	taskLifecycleMarker   = "<!-- syncworking:task-lifecycle -->"
	completionCheckMarker = "<!-- syncworking:completion-check -->"
	gitCheckoutMarker     = "<!-- syncworking:git-checkout -->"
	remoteCapacityMarker  = "<!-- syncworking:remote-capacity -->"
	trustedPeersMarker    = "<!-- syncworking:trusted-peers -->"
	sshPairingMarker      = "<!-- syncworking:peer-ssh -->"
)

func TestAddAgentInstructions(t *testing.T) {
	d := &Desktop{library: t.TempDir()}
	entry := registerAgentProject(t, d, "Team")
	folder := entry.Project.Folders[0]
	agents := filepath.Join(folder.Path, "AGENTS.md")
	claude := filepath.Join(folder.Path, "CLAUDE.md")
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	install := func(wantChange bool) {
		t.Helper()
		if changed, err := d.AddAgentInstructions(entry.ID, folder.ID); err != nil || changed != wantChange {
			t.Fatalf("changed=%t, want %t: %v", changed, wantChange, err)
		}
	}
	if _, err := d.AddAgentInstructions(entry.ID, "../another-folder"); err == nil {
		t.Fatal("accepted an unregistered folder")
	}
	install(true)
	install(false)
	if !strings.Contains(read(agents), taskReportingMarker) || read(claude) != "@AGENTS.md\n" {
		t.Fatal("missing generated instructions or Claude import")
	}

	original := "\uFEFF# 팀 규칙\r\n\r\nOnly the release maintainer commits."
	example := "# Claude\n\n```md\n@AGENTS.md\n```"
	write(agents, original)
	write(claude, example)
	install(true)
	if got := read(agents); !strings.HasPrefix(got, original+"\r\n\r\n"+taskReportingMarker) ||
		strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Fatal("existing instructions or line endings changed")
	}
	if got := read(claude); got != example+"\n\n@AGENTS.md\n" {
		t.Fatalf("active import missing after example: %q", got)
	}
	edited := original + "\r\n\r\n" + taskReportingMarker + "\r\n## 우리 팀 보고 규칙\r\n"
	write(agents, edited)
	write(claude, "# Instructions\n@./AGENTS.md\n")
	install(true)
	if got := read(agents); !strings.HasPrefix(got, edited) || strings.Count(got, folderMCPMarker) != 1 {
		t.Fatal("upgrade failed to preserve the team's existing instructions")
	}
	edited = read(agents)
	install(false)
	if read(agents) != edited || read(claude) != "# Instructions\n@./AGENTS.md\n" {
		t.Fatal("reinstall changed team instructions")
	}
	partial := "# Team notes\n\n" + trustedPeersMarker + "\nLocally edited peer instructions.\n"
	write(agents, partial)
	install(true)
	if got := read(agents); !strings.HasPrefix(got, partial) || strings.Count(got, trustedPeersMarker) != 1 ||
		strings.Count(got, folderMCPMarker) != 1 || strings.Count(got, sshPairingMarker) != 1 {
		t.Fatal("filling a missing earlier section duplicated later team guidance")
	}
	install(false)
	old, _, _ := strings.Cut(edited, taskLifecycleMarker)
	write(agents, old)
	install(true)
	upgraded := read(agents)
	if !strings.HasPrefix(upgraded, old) || strings.Count(upgraded, taskLifecycleMarker) != 1 || !strings.Contains(upgraded, "answer_task_question") {
		t.Fatal("existing folder MCP instructions did not receive the lifecycle upgrade")
	}
	install(false)
	old, _, _ = strings.Cut(upgraded, completionCheckMarker)
	write(agents, old)
	install(true)
	if got := read(agents); !strings.HasPrefix(got, old) || strings.Count(got, completionCheckMarker) != 1 || !strings.Contains(got, "task_revision") {
		t.Fatal("existing receiver instructions did not receive the completion check upgrade")
	}
	install(false)

	old, _, _ = strings.Cut(read(agents), gitCheckoutMarker)
	write(agents, old)
	install(true)
	if got := read(agents); !strings.HasPrefix(got, old) || strings.Count(got, gitCheckoutMarker) != 1 || !strings.Contains(got, "git pull --ff-only") {
		t.Fatal("existing team instructions did not receive the Git checkout guidance")
	}
	install(false)
	old, _, _ = strings.Cut(read(agents), remoteCapacityMarker)
	write(agents, old)
	install(true)
	if got := read(agents); !strings.HasPrefix(got, old) || strings.Count(got, remoteCapacityMarker) != 1 || !strings.Contains(got, "ready_remote_only=true") {
		t.Fatal("existing team instructions did not receive the remote capacity guidance")
	}
	install(false)
	old, _, _ = strings.Cut(read(agents), trustedPeersMarker)
	write(agents, old)
	install(true)
	if got := read(agents); !strings.HasPrefix(got, old) || strings.Count(got, trustedPeersMarker) != 1 || !strings.Contains(got, "no_remote_ai=true") {
		t.Fatal("existing team instructions did not receive the trusted peer guidance")
	}
	install(false)
}

func TestAgentInstructionsRespectLinkedFiles(t *testing.T) {
	d := &Desktop{library: t.TempDir()}
	entry := registerAgentProject(t, d, "Team")
	folder := entry.Project.Folders[0]
	outside := filepath.Join(t.TempDir(), "unrelated.md")
	if err := os.WriteFile(outside, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(folder.Path, "CLAUDE.md")
	if err := os.Symlink(outside, claude); err != nil {
		t.Skipf("cannot create test symlink: %v", err)
	}
	if _, err := d.AddAgentInstructions(entry.ID, folder.ID); err == nil {
		t.Fatal("accepted an external instruction link")
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "original" {
		t.Fatal("changed external file", err)
	}
	if err := os.Remove(claude); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("AGENTS.md", claude); err != nil {
		t.Fatal(err)
	}
	if changed, err := d.AddAgentInstructions(entry.ID, folder.ID); err != nil || changed {
		t.Fatal("reinstall followed its own import", changed, err)
	}
}
