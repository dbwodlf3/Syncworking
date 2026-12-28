package desktop

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// This part of TestProjectAdmissionAndRevocation sends a real desktop request
// through two independent sync engines to a waiting MCP client.
func verifyClusterAssignment(t *testing.T, host *Desktop, projectID, folderID string, b *mcp.ClientSession, worker handoff.Worker, key string) {
	t.Helper()
	in := AgentAssignment{RequestKey: strings.Repeat("7", 32), WorkerID: worker.ID, Title: "Inspect preview",
		Instructions: "Return the review", InputPaths: []string{"scene.txt"}, OutputPaths: []string{"review.txt"}}
	id, err := host.RequestAgentWork(projectID, folderID, in)
	if err != nil || id == "" {
		t.Fatal("desktop assignment", id, err)
	}
	if retry, err := host.RequestAgentWork(projectID, folderID, in); err != nil || retry != id {
		t.Fatal("retry created a second assignment", retry, err)
	}
	wait := map[string]any{"worker_id": worker.ID, "timeout_seconds": 0}
	awaitPeer(t, "assigned account's inbox", func() bool {
		var result struct{ Notices []agentapi.WorkNotice }
		mcpCall(t, b, "wait_for_work", wait, &result)
		return slices.ContainsFunc(result.Notices, func(n agentapi.WorkNotice) bool { return n.ID == id && n.WorkerID == worker.ID && n.Role == "worker" })
	})
	progress := handoff.Progress{ID: id, WorkerKey: key, Status: "issue", Note: "Which format?"}
	mcpCall(t, b, "report_handoff", progress, nil)
	awaitPeer(t, "question in desktop cluster", func() bool {
		cluster, err := host.ProjectCluster(projectID)
		return err == nil && slices.ContainsFunc(cluster.Work, func(item agentapi.ClusterWork) bool {
			return item.ID == id && item.WorkerProfile == worker.Profile && item.Action == "reply_handoff" && item.Note == progress.Note
		})
	})
	if err := host.ReplyAgentWork(projectID, folderID, id, 0, 0, "Outdated"); err == nil {
		t.Fatal("answered a stale question")
	}
	if err := host.ReplyAgentWork(projectID, folderID, id, 1, 0, "Plain text"); err != nil {
		t.Fatal(err)
	}
	awaitPeer(t, "desktop reply on worker", func() bool {
		var d handoff.Detail
		return mcpTry(t, b, "get_handoff", handoff.Lookup{ID: id}, &d) == "" && d.Request.Reply == "Plain text"
	})
	progress.Status, progress.Note, progress.Revision = "declined", "No time left", 1
	mcpCall(t, b, "report_handoff", progress, nil)
	awaitPeer(t, "declined request on desktop", func() bool {
		cluster, err := host.ProjectCluster(projectID)
		return err == nil && slices.ContainsFunc(cluster.Work, func(item agentapi.ClusterWork) bool {
			return item.ID == id && item.State == "declined" && item.Action == "review_failure"
		})
	})
}

func TestClusterFolderAndAccountIsolation(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Studio")
	first := entry.Project.Folders[0]
	second := projects.Folder{ID: entry.ID + "-02", Name: "Other", Path: t.TempDir()}
	entry.Project.Folders = append(entry.Project.Folders, second)
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	a := mcpSession(t, d, first.Path)
	b := mcpSession(t, d, second.Path)
	manager := mcpSession(t, d, t.TempDir(), "-manage")
	root := "/api/v1/projects/" + entry.ID
	taskRequest(t, d, "POST", root+"/cluster", handoff.Empty{}, 403, nil)
	taskRequest(t, d, "POST", root+"/folders/"+first.ID+"/cluster/get_cluster?workspace="+url.QueryEscape(second.Path), handoff.Empty{}, 403, nil)
	rejectedTool(t, a, "get_cluster", map[string]any{"workspace": second.Path})
	rejectedTool(t, a, "get_cluster", map[string]any{"limit": 501})
	rejectedTool(t, a, "wait_for_work", map[string]any{"worker_id": "no"})
	tool := func(alias string) handoff.AgentProfile {
		return handoff.AgentProfile{Tool: "Codex", AccountAlias: alias}
	}
	taskKey := strings.Repeat("a", 32)
	start := map[string]any{"task_key": taskKey, "title": "Test the form", "agent": "Editor", "profile": tool("first")}
	var task AgentTask
	mcpCall(t, a, "start_task", start, &task)
	mcpCall(t, a, "start_task", start, &task)
	if task.Profile != tool("first") || task.Revision != 1 {
		t.Fatal("repeated start relabelled the account", task)
	}
	start["profile"] = tool("alias@example.test")
	rejectedTool(t, a, "start_task", start)
	mcpCall(t, a, "update_task", map[string]any{"task_key": taskKey, "note": "Form ready", "checkpoint": map[string]any{"next_step": "Test submission"}}, nil)
	offer := handoff.Advertise{Agent: "Codex", Capabilities: "Tests", Available: true}
	workers := make([]handoff.Worker, 2)
	for i, alias := range []string{"first", "second"} {
		offer.Profile, offer.WorkerKey = tool(alias), strings.Repeat([]string{"b", "c"}[i], 32)
		mcpCall(t, a, "advertise_worker", offer, &workers[i])
	}
	offer.Profile = tool("first")
	rejectedTool(t, a, "advertise_worker", offer) // Cannot rebrand an account's inbox.
	in := handoff.Request{WorkerID: workers[1].ID, Agent: "Editor", Profile: tool("first"), Title: "Test submission", RequestKey: strings.Repeat("d", 32),
		Requirements: "Browser", Instructions: "Run the form tests", OutputPaths: []string{"result.txt"}}
	var job handoff.Job
	mcpCall(t, a, "request_handoff", in, &job)
	if job.WorkerProfile != tool("second") || job.Profile != tool("first") {
		t.Fatal("lost account on one end of the handoff", job)
	}
	in.Profile = tool("other")
	rejectedTool(t, a, "request_handoff", in)
	var view agentapi.Cluster
	mcpCall(t, a, "get_cluster", handoff.Empty{}, &view)
	if view.ConnectionsKnown || view.Total != 2 || len(view.Work) != 2 || len(view.Workers) != 2 ||
		view.Work[0].Action != "review_request" || view.Work[0].WorkerID != workers[1].ID || view.Work[1].NextStep != "Test submission" {
		t.Fatal("unexpected cluster", view)
	}
	for _, offer := range view.Workers {
		if !slices.Equal(offer.ShortOf, offer.Resources.Short()) {
			t.Fatal("cluster disagrees with the worker's resource sample")
		}
	}
	data, err := json.Marshal(view)
	if err != nil || strings.Contains(string(data), taskKey) || strings.Contains(string(data), in.RequestKey) ||
		strings.Contains(string(data), offer.WorkerKey) || strings.Contains(string(data), "writer_id") || strings.Contains(string(data), in.Instructions) {
		t.Fatal("cluster exposed private or unneeded fields", err)
	}
	for i, worker := range workers {
		var inbox struct {
			Notices []agentapi.WorkNotice
			Cursor  string
		}
		wait := map[string]any{"worker_id": worker.ID, "timeout_seconds": 0}
		mcpCall(t, a, "wait_for_work", wait, &inbox)
		if len(inbox.Notices) != i || (i == 1 && inbox.Notices[0].ID != job.ID) {
			t.Fatalf("wrong worker's inbox: %d, %+v", i, inbox)
		}
		wait["cursor"] = inbox.Cursor
		mcpCall(t, a, "wait_for_work", wait, &inbox)
		if len(inbox.Notices) != 0 {
			t.Fatal("repeated the same notice")
		}
	}
	var sibling, all agentapi.Cluster
	mcpCall(t, b, "get_cluster", handoff.Empty{}, &sibling)
	mcpCall(t, manager, "get_project_cluster", map[string]any{"project_id": entry.ID, "offset": 1, "limit": 1}, &all)
	if sibling.Total != 0 || len(sibling.Workers) != 0 || all.Total != 2 || len(all.Work) != 1 || all.Work[0].ID != task.ID || len(all.Workers) != 2 ||
		all.Counts != (agentapi.ClusterCounts{Tasks: 1, Handoffs: 1, NeedsAction: 1}) {
		t.Fatal("wrong folder or page", sibling, all)
	}
	if _, err := d.RequestAgentWork(entry.ID, first.ID, AgentAssignment{WorkerID: workers[0].ID, RequestKey: strings.Repeat("e", 32),
		Title: "Duplicate", Instructions: "Requires a remote worker", OutputPaths: []string{"extra.txt"}}); err == nil {
		t.Fatal("desktop silently routed to a local worker")
	}
}

func TestClusterProcessProfile(t *testing.T) {
	t.Setenv("SYNCWORKING_AGENT_TOOL", "Antigravity")
	t.Setenv("SYNCWORKING_ACCOUNT_ALIAS", "작업실-2")
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Studio")
	client := mcpSession(t, d, entry.Project.Folders[0].Path)
	profile := handoff.AgentProfile{Tool: "Antigravity", AccountAlias: "작업실-2"}
	var task AgentTask
	mcpCall(t, client, "start_task", map[string]any{"task_key": strings.Repeat("a", 32), "agent": "Editor", "title": "Check labels"}, &task)
	var worker handoff.Worker
	mcpCall(t, client, "advertise_worker", handoff.Advertise{WorkerKey: strings.Repeat("b", 32), Agent: "Editor", Capabilities: "Review", Available: true}, &worker)
	var request handoff.Job
	in := handoff.Request{WorkerID: worker.ID, Agent: "Editor", Title: "Review", RequestKey: strings.Repeat("c", 32),
		Instructions: "Review the labels", Requirements: "None", OutputPaths: []string{"review.txt"}}
	mcpCall(t, client, "request_handoff", in, &request)
	if task.Profile != profile || worker.Profile != profile || request.Profile != profile || request.WorkerProfile != profile {
		t.Fatal("process profile missing", task.Profile, worker.Profile, request.Profile, request.WorkerProfile)
	}
	in.Profile, in.RequestKey = handoff.AgentProfile{Tool: "Claude", AccountAlias: "guest"}, strings.Repeat("e", 32)
	mcpCall(t, client, "request_handoff", in, &request)
	if request.Profile != in.Profile || request.WorkerProfile != profile {
		t.Fatal("explicit profile did not override process default")
	}
}
