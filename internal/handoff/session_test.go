package handoff

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestPrivateArtifactPaths(t *testing.T) {
	for _, name := range []string{"keys/receiver-secret", ".env.local", "sub/.SSH/config", "notes/key.PEM", "sub/.claude/settings.json", "task-hooks/session.json", "sub/client_secret-test.json",
		".env~", ".ssh~old/config", "keys/part~one.pem~1", "credentials.json~previous"} {
		if artifactPath(name) || validArtifactManifest([]File{{Path: name, SHA256: strings.Repeat("0", 64)}}) {
			t.Fatalf("accepted private artifact path %q", name)
		}
	}
	if !artifactPath("notes/public-keywords.md") || !artifactPath("Samples~/guide.txt") {
		t.Fatal("rejected ordinary artifact")
	}
}

// The other PC would wait without an end for a file that sync leaves out.
func TestFilesThatStayHereAreRefused(t *testing.T) {
	s := testPeer(t, "sender")
	writeInput(t, s, ".stignore", []byte("/outputs\n*.log\n"))
	for _, tc := range []struct {
		inputs, outputs []string
		want            string
	}{
		{[]string{"notes.md", "outputs/scene.png"}, nil, "outputs/scene.png stays on this PC, because the rule /outputs in"},
		{nil, []string{"docs/run.log"}, "docs/run.log stays on this PC, because the rule *.log in"},
		{[]string{"docs/.claude/plan.md"}, nil, "docs/.claude/plan.md stays on this PC, because its name is reserved"},
		{[]string{"a.txt", "A.txt"}, nil, "A.txt is listed twice"},
		{nil, []string{"../a.txt"}, "inside the shared folder"},
	} {
		if _, _, err := s.artifactPaths(tc.inputs, tc.outputs); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v %v: %v", tc.inputs, tc.outputs, err)
		}
	}
	worktree := s.Catalog.Bind(s.root, filepath.Join(".claude", "worktrees", "one"), new(sync.Mutex), nil, nil)
	if _, _, err := worktree.artifactPaths([]string{"a.txt"}, nil); err == nil || !strings.Contains(err.Error(), "this working directory stay on this PC") {
		t.Error(err)
	}
}

func TestWorkerChangesAnInput(t *testing.T) {
	ctx := t.Context()
	sender, worker := testPeer(t, "sender"), testPeer(t, "worker")
	key := strings.Repeat("3", 32)
	offer, err := worker.Advertise(ctx, Advertise{WorkerKey: key, Agent: "Builder", Capabilities: "Build", Available: true})
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, worker, sender, "worker", offer.ID)
	writeInput(t, sender, "scene.js", []byte("first"))
	writeInput(t, sender, "guide.md", []byte("guide"))
	request := Request{RequestKey: strings.Repeat("4", 32), WorkerID: offer.ID, Agent: "Editor", Title: "Scene", Instructions: "Improve it", Requirements: "None",
		InputPaths: []string{"scene.js", "guide.md"}, OutputPaths: []string{"scene.js"}}
	job, err := sender.Request(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, sender, worker, "request", job.ID)
	var revision uint64
	report := func(status string) error {
		r, err := worker.Report(ctx, Progress{ID: job.ID, WorkerKey: key, Revision: revision, Status: status, Note: "Report"})
		if err == nil {
			revision = r.Revision
		}
		return err
	}
	writeInput(t, worker, "guide.md", []byte("guide"))
	writeInput(t, worker, "scene.js", []byte("other"))
	if err := report("working"); !errors.Is(err, errInputsPending) {
		t.Fatal("work began with another version", err)
	}
	writeInput(t, worker, "scene.js", []byte("first"))
	if err := errors.Join(report("working"), report("issue")); err != nil {
		t.Fatal(err)
	}
	writeInput(t, worker, "scene.js", []byte("second"))
	writeInput(t, worker, "guide.md", []byte("other"))
	if err := report("working"); !errors.Is(err, errInputsPending) {
		t.Fatal("work went on with another guide", err)
	}
	writeInput(t, worker, "guide.md", []byte("guide"))
	if err := errors.Join(report("working"), report("completed")); err != nil {
		t.Fatal(err)
	}
	copyRecord(t, worker, sender, "report", job.ID)
	for content, ready := range map[string]bool{"first": false, "second": true} {
		writeInput(t, sender, "scene.js", []byte(content))
		if d, err := sender.Lookup(ctx, Lookup{ID: job.ID, Verify: "outputs"}); err != nil || d.State != "completed" || d.Verification.AllReady != ready {
			t.Fatal(content, d, err)
		}
	}

	// Each refusal names the next step.
	reply := Reply{RequestKey: request.RequestKey, Note: "One more change"}
	if _, err := sender.Reply(ctx, reply); err == nil || !strings.Contains(err.Error(), "send a new request with a new request_key") {
		t.Fatal(err)
	}
	if _, err := testPeer(t, "alone").Request(ctx, Request{RequestKey: key, Agent: "Editor", Title: "Scene", Instructions: "Improve it", Requirements: "None", OutputPaths: []string{"scene.js"}}); err == nil || !strings.Contains(err.Error(), "advertise_worker") {
		t.Fatal(err)
	}
}

func TestRequestRechecksWorkspaceBeforePublishing(t *testing.T) {
	catalog := OpenCatalog(filepath.Join(t.TempDir(), "manifest"), "shared-folder")
	var bound error
	session := catalog.Bind(t.TempDir(), ".", new(sync.Mutex), func() string { return "workstation" }, func() error { return bound })
	ctx := t.Context()
	worker, err := session.Advertise(ctx, Advertise{
		WorkerKey: strings.Repeat("1", 32), Agent: "worker", Capabilities: "rendering", Available: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	request := Request{
		RequestKey: strings.Repeat("2", 32), WorkerID: worker.ID, Agent: "requester",
		Title: "Preview", Instructions: "Render a preview", Requirements: "One frame", OutputPaths: []string{"preview.png"},
	}

	bound = ErrUnbound
	_, err = session.Request(ctx, request)
	var rejection *Rejection
	if !errors.As(err, &rejection) || rejection.Kind != FolderChanged {
		t.Fatalf("request after the folder changed: %v", err)
	}
	list, err := catalog.List(ctx, Filter{})
	if err != nil || len(list.Handoffs) != 0 {
		t.Fatalf("catalog after rejected write: %+v, %v", list, err)
	}

	bound = nil
	job, err := session.Request(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	list, err = catalog.List(ctx, Filter{})
	if err != nil || len(list.Handoffs) != 1 || list.Handoffs[0].ID != job.ID {
		t.Fatalf("catalog after retry: %+v, %v", list, err)
	}
}
