package desktop

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPProjectInspection(t *testing.T) {
	d := testDesktop(t)
	client := mcpSession(t, d, t.TempDir(), "-manage") // Nothing has been registered yet.
	var catalog struct {
		Projects []agentProject      `json:"projects"`
		Spaces   []agentProjectSpace `json:"project_spaces"`
		Manage   bool                `json:"can_manage_projects"`
	}
	mcpCall(t, client, "list_projects", struct{}{}, &catalog)
	if !catalog.Manage || len(catalog.Projects) != 0 || len(catalog.Spaces) != 1 || catalog.Spaces[0].ID != projects.DefaultSpaceID {
		t.Fatal(catalog)
	}
	entry := registerAgentProject(t, d, "Notes")
	folder := entry.Project.Folders[0]
	target := map[string]string{"project_id": entry.ID}
	var detail agentProjectState
	mcpCall(t, client, "get_project", target, &detail)
	if detail.ID != entry.ID || detail.Name != "Notes" || detail.Role != "host" || detail.Sync.Running ||
		len(detail.Folders) != 1 || detail.Folders[0] != agentFolder(folder) || detail.SpaceID != projects.DefaultSpaceID {
		t.Fatal(detail)
	}
	rejectedTool(t, client, "get_project", map[string]string{"project_id": "../projects"})
	rejectedTool(t, client, "get_project", map[string]string{"project_id": strings.Repeat("0", 32)})
	taskRequest(t, d, "PUT", "/api/v1/projects/"+entry.ID+"/tasks/"+strings.Repeat("c", 32), taskStart{"Editor", "Review notes", "."}, 201, nil)
	var tasks struct{ Tasks []AgentTask }
	mcpCall(t, client, "list_project_tasks", target, &tasks)
	if len(tasks.Tasks) != 1 || tasks.Tasks[0].Title != "Review notes" {
		t.Fatal(tasks)
	}
	mcpCall(t, client, "list_project_handoffs", target, nil)

	data := d.projectManifestDir(entry)
	device := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	now := time.Now().UTC()
	before, after := activityHash([]byte("one"), activityBlockSize), activityHash([]byte("two"), activityBlockSize)
	putFixture(t, filepath.Join(data, activityVersionName(before)), "one")
	putFixture(t, filepath.Join(data, activityVersionName(after)), "two")
	batch := ProjectContributor{DeviceID: device, Name: "Editor workstation", Files: []ActivityFile{
		{FolderID: folder.ID, Folder: folder.Name, Path: "a & b.txt", Time: now.AddDate(0, 0, -45), Comparison: "baseline", After: before},
		{FolderID: folder.ID, Folder: folder.Name, Path: "a & b.txt", Time: now, Comparison: "text", Before: before, After: after},
	}}
	if err := manifest.Write(filepath.Join(data, "activity-"+device+"-00000000000000000000.json"), batch); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= indexBatchBudget; i++ {
		name := fmt.Sprintf("activity-%s-%020d.json", device, i)
		if err := manifest.Write(filepath.Join(data, name), ProjectContributor{DeviceID: device, Files: []ActivityFile{}}); err != nil {
			t.Fatal(err)
		}
	}
	var files struct {
		Changes []agentDeviceChange
		Total   int
	}
	mcpCall(t, client, "list_project_activity", target, &files)
	if files.Total != 1 || len(files.Changes) != 1 || files.Changes[0].DeviceID != device || files.Changes[0].Before != before {
		t.Fatal(files)
	}
	history := map[string]any{"project_id": entry.ID, "device_id": device, "folder_id": folder.ID, "path": "a & b.txt", "days": 0, "offset": 1, "limit": 1}
	mcpCall(t, client, "get_file_history", history, &files)
	if files.Total != 2 || len(files.Changes) != 1 || files.Changes[0].Comparison != "baseline" {
		t.Fatal(files)
	}
	var version struct{ Mode, Text string }
	mcpCall(t, client, "get_file_version", map[string]string{"project_id": entry.ID, "hash": after}, &version)
	if version.Mode != "text" || version.Text != "two" {
		t.Fatal(version)
	}
	var diff struct {
		Mode  string
		Hunks [][]agentapi.DiffLine
	}
	mcpCall(t, client, "compare_file_versions", map[string]string{"project_id": entry.ID, "before": before, "after": after}, &diff)
	if diff.Mode != "diff" || len(diff.Hunks) != 1 || len(diff.Hunks[0]) != 2 || diff.Hunks[0][1].Text != "two" {
		t.Fatal(diff)
	}
	d.scanFileConflicts()
	mcpCall(t, client, "list_project_conflicts", target, nil)
	rejectedTool(t, client, "compare_conflict_files", map[string]string{"project_id": entry.ID, "original": folder.Path, "copy": folder.Path})
	rejectedTool(t, client, "list_project_activity", map[string]any{"project_id": entry.ID, "days": -1})
}

func TestProjectAPIManagementBoundaries(t *testing.T) {
	d := testDesktop(t)
	r := httptest.NewRequest("POST", "/api/v1/spaces", strings.NewReader(`{"name":"unauthorized"}`))
	w := httptest.NewRecorder()
	d.agentHandler("private", "manage").ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatal(w.Code)
	}
	credentialRequest(t, d, "manage-token", "POST", "/api/v1/projects", agentapi.CreateProject{Name: "Invalid", FolderPaths: []string{"relative"}}, 400, nil)
	credentialRequest(t, d, "manage-token", "POST", "/api/v1/projects", map[string]any{"binary": "untrusted"}, 400, nil)
	entry := registerAgentProject(t, d, "Outside approval")
	credentialRequest(t, d, "manage-token", "POST", "/api/v1/projects/"+entry.ID+"/admission", map[string]string{"device_id": "invalid"}, 400, nil)
	for _, path := range []string{"/spaces", "/projects", "/projects/" + entry.ID + "/sync/stop", "/projects/" + entry.ID + "/invitations/code", "/projects/" + entry.ID + "/admission"} {
		taskRequest(t, d, "POST", "/api/v1"+path, nil, 403, nil)
	}
	taskRequest(t, d, "GET", "/api/v1/projects/"+entry.ID, nil, 403, nil)
	d.supervisedGuest = &App{engine: &syncEngine{}}
	credentialRequest(t, d, "manage-token", "POST", "/api/v1/spaces", agentapi.CreateSpace{Name: "No host"}, 404, nil)
	session := mcpSession(t, d, t.TempDir(), "-manage")
	result, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(result.Tools, func(tool *mcp.Tool) bool {
		return !tool.Annotations.ReadOnlyHint && !slices.Contains([]string{"complete_local_task", "ask_project_task", "answer_project_task_question"}, tool.Name)
	}) {
		t.Fatal("headless guest advertised desktop controls")
	}
	mcpCall(t, session, "get_project", map[string]string{"project_id": entry.ID}, nil)
}

func TestMCPManageProjectLifecycle(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING")
	}
	t.Setenv("PATH", filepath.Dir(binary)+string(os.PathListSeparator)+os.Getenv("PATH"))
	host, guest := testDesktop(t), testDesktop(t)
	manager := mcpSession(t, host, t.TempDir(), "-manage")
	participant := mcpSession(t, guest, t.TempDir(), "-manage")
	var space agentProjectSpace
	mcpCall(t, manager, "create_project_space", agentapi.CreateSpace{Name: "Studio"}, &space)
	linked := t.TempDir()
	putFixture(t, filepath.Join(linked, "scene.txt"), "project API sync")
	create := agentapi.CreateProject{Name: "Scene", SpaceID: space.ID, FolderPaths: []string{linked}, FolderNames: []string{"Assets"}}
	var created agentProjectState
	mcpCall(t, manager, "create_project", create, &created)
	if created.SpaceID != space.ID || !created.Sync.Running || len(created.Folders) != 2 ||
		created.Folders[0].Path != linked || !projects.ContainsPath(host.joinRoot, created.Folders[1].Path) {
		t.Fatal(created)
	}
	rejectedTool(t, manager, "create_project", create)
	rejectedTool(t, manager, "create_project", agentapi.CreateProject{Name: "Independent", SpaceID: space.ID, FolderPaths: []string{linked}})
	target := map[string]string{"project_id": created.ID}
	mcpCall(t, manager, "stop_sync", target, nil)
	var stopped agentProjectState
	mcpCall(t, manager, "get_project", target, &stopped)
	if stopped.Sync.Running || len(stopped.Folders) != 2 {
		t.Fatal(stopped)
	}
	mcpCall(t, manager, "start_sync", target, nil)
	mcpCall(t, manager, "start_sync", target, nil)
	var invite struct{ Code string }
	mcpCall(t, manager, "create_invite_code", map[string]string{"project_id": created.ID, "host": "127.0.0.1"}, &invite)
	var joined struct{ ID string }
	mcpCall(t, participant, "join_project", agentapi.Join{Code: invite.Code}, &joined)
	guestTarget := map[string]string{"project_id": joined.ID}
	var waiting, pending agentProjectState
	mcpCall(t, participant, "get_project", guestTarget, &waiting)
	mcpCall(t, manager, "get_project", target, &pending)
	if waiting.WaitingDeviceID == "" || pending.Pending["device_id"] != waiting.WaitingDeviceID || len(waiting.Folders) != 0 {
		t.Fatal("expected the same pending device on both instances")
	}
	mcpCall(t, manager, "decide_join_request", map[string]string{"project_id": created.ID, "device_id": waiting.WaitingDeviceID, "decision": "approve"}, nil)
	if err := guest.lookup(joined.ID).refresh(); err != nil {
		t.Fatal(err)
	}
	var member agentProjectState
	mcpCall(t, participant, "get_project", guestTarget, &member)
	if member.Role != "guest" || !member.Sync.Running || len(member.Folders) != 2 || member.Folders[0].Path == linked {
		t.Fatal(member)
	}
	awaitPeer(t, "file in the participant's reported folder", func() bool {
		data, err := os.ReadFile(filepath.Join(member.Folders[0].Path, "scene.txt"))
		return err == nil && string(data) == "project API sync"
	})
	rejectedTool(t, participant, "create_invite_code", map[string]string{"project_id": joined.ID, "host": "127.0.0.1"})
}

func TestMCPDirectInvitation(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING")
	}
	t.Setenv("PATH", filepath.Dir(binary)+string(os.PathListSeparator)+os.Getenv("PATH"))
	host, guest := testDesktop(t), testDesktop(t)
	for _, d := range []*Desktop{host, guest} {
		var err error
		d.nearby, err = newNearbyDiscovery(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		port := 0
		if d == guest {
			port = directInvitePort
		}
		d.nearby.direct, err = listenDirectInbox(d.nearby, "127.0.0.1:"+strconv.Itoa(port))
		if errors.Is(err, syscall.EADDRINUSE) {
			t.Skip("direct invitation port in use by another instance")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	project, err := host.CreateProject("Direct", []string{t.TempDir()}, binary)
	if err != nil {
		t.Fatal(err)
	}
	manager := mcpSession(t, host, t.TempDir(), "-manage")
	recipient := mcpSession(t, guest, t.TempDir(), "-manage")
	now := time.Now()
	lan.ReadPresence(host.nearby.announcement(now, directCapability), func(fields []string) { guest.nearby.acceptFrom(fields, now, "127.0.0.1") })
	lan.ReadPresence(guest.nearby.announcement(now, directCapability), func(fields []string) { host.nearby.acceptFrom(fields, now, "127.0.0.1") })
	var nearby struct {
		Devices []struct {
			ID        string
			CanInvite bool `json:"can_invite"`
		}
		Invitations []struct{ ID, Project string }
	}
	mcpCall(t, manager, "list_nearby_devices", struct{}{}, &nearby)
	if len(nearby.Devices) != 1 || !nearby.Devices[0].CanInvite {
		t.Fatal(nearby)
	}
	mcpCall(t, manager, "invite_device", map[string]string{"project_id": project.Entry.ID, "peer_id": nearby.Devices[0].ID}, nil)
	mcpCall(t, recipient, "list_nearby_devices", struct{}{}, &nearby)
	if len(nearby.Invitations) != 1 || nearby.Invitations[0].Project != "Direct" {
		t.Fatal(nearby)
	}
	var joined struct{ ID string }
	mcpCall(t, recipient, "respond_to_invitation", agentapi.InvitationResponse{InvitationID: nearby.Invitations[0].ID, Decision: "accept"}, &joined)
	var waiting agentProjectState
	mcpCall(t, recipient, "get_project", map[string]string{"project_id": joined.ID}, &waiting)
	if len(waiting.ApprovalCode) != 2 || waiting.WaitingDeviceID == "" {
		t.Fatal("missing recipient approval details")
	}
	decision := map[string]string{"project_id": project.Entry.ID, "device_id": waiting.WaitingDeviceID, "decision": "approve"}
	rejectedTool(t, manager, "decide_join_request", decision)
	decision["approval_code"] = waiting.ApprovalCode
	mcpCall(t, manager, "decide_join_request", decision, nil)
	if err := guest.lookup(joined.ID).refresh(); err != nil {
		t.Fatal(err)
	}
	var member agentProjectState
	mcpCall(t, recipient, "get_project", map[string]string{"project_id": joined.ID}, &member)
	if member.Role != "guest" || !member.Sync.Running {
		t.Fatal("recipient did not join after approval")
	}
}
