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

func TestRequestRechecksWorkspaceBeforePublishing(t *testing.T) {
	catalog := OpenCatalog(filepath.Join(t.TempDir(), "manifest"), "shared-folder")
	bound := true
	session := catalog.Bind(t.TempDir(), ".", new(sync.Mutex), func() string { return "workstation" }, func() bool { return bound })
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

	bound = false
	_, err = session.Request(ctx, request)
	var rejection *Rejection
	if !errors.As(err, &rejection) || rejection.Kind != FolderChanged {
		t.Fatalf("request after the folder changed: %v", err)
	}
	list, err := catalog.List(ctx, Filter{})
	if err != nil || len(list.Handoffs) != 0 {
		t.Fatalf("catalog after rejected write: %+v, %v", list, err)
	}

	bound = true
	job, err := session.Request(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	list, err = catalog.List(ctx, Filter{})
	if err != nil || len(list.Handoffs) != 1 || list.Handoffs[0].ID != job.ID {
		t.Fatalf("catalog after retry: %+v, %v", list, err)
	}
}
