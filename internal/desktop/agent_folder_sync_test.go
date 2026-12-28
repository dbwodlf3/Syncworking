package desktop

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

// Exercise the local handler without starting an engine, listener or client.
func TestCheckSyncReportsOnlyCachedRootScanStats(t *testing.T) {
	d := &Desktop{library: t.TempDir()}
	entry := registerAgentProject(t, d, "Notes")
	folder := entry.Project.Folders[0]
	docs := filepath.Join(folder.Path, "docs")
	if err := os.Mkdir(docs, 0700); err != nil {
		t.Fatal(err)
	}
	putFixture(t, filepath.Join(docs, "notes.txt"), "text")
	check := func(workspace, body string) agentapi.FolderSync {
		t.Helper()
		query := url.Values{"workspace": {workspace}}
		request := httptest.NewRequest(http.MethodPost, "/?"+query.Encode(), strings.NewReader(body))
		request.SetPathValue("id", entry.ID)
		request.SetPathValue("folder", folder.ID)
		response := httptest.NewRecorder()
		d.agentCheckSync(response, request)
		var result agentapi.FolderSync
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.State != "stopped" {
			t.Fatalf("expected stopped folder: %s", response.Body.String())
		}
		return result
	}
	if check(folder.Path, "{}").ScanStats != nil {
		t.Fatal("request started a scan")
	}
	d.scanFileConflicts()
	first := check(folder.Path, "{}").ScanStats
	if first == nil || first.FullScans != 1 || len(first.LargestTrees) != 1 || first.LargestTrees[0].Path != "docs" {
		t.Fatalf("expected the first snapshot: %+v", first)
	}
	putFixture(t, filepath.Join(docs, "later.txt"), "later")
	if got := check(folder.Path, "{}").ScanStats; got == nil || got.Latest != first.Latest {
		t.Fatal("reading metrics walked the folder again")
	}
	if check(docs, "{}").ScanStats != nil || check(folder.Path, `{"paths":["docs/notes.txt"]}`).ScanStats != nil {
		t.Fatal("exposed folder statistics outside a root status request")
	}
	d.scanFileConflicts()
	next := check(folder.Path, "{}").ScanStats
	if next == nil || next.Previous == nil || *next.Previous != first.Latest || next.Latest.Entries != first.Latest.Entries+1 {
		t.Fatalf("no before/after scan comparison: %+v", next)
	}
}

func TestCheckSyncThroughMCP(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), sessions: map[string]*App{}}
	entry := registerAgentProject(t, d, "Garden")
	folder := entry.Project.Folders[0]
	docs := filepath.Join(folder.Path, "docs")
	if err := os.Mkdir(docs, 0700); err != nil {
		t.Fatal(err)
	}
	client := mcpSession(t, d, docs)
	var result agentapi.FolderSync
	mcpCall(t, client, "check_sync", map[string]any{}, &result)
	if result.State != "stopped" || result.OtherPCs == nil || len(result.OtherPCs) != 0 {
		t.Fatalf("a closed project: %+v", result)
	}

	const (
		self   = "AAAAAAA-BBBBBBB-CCCCCCC-DDDDDDD-EEEEEEE-FFFFFFF-GGGGGGG-HHHHHHH"
		laptop = "LLLLLLL-BBBBBBB-CCCCCCC-DDDDDDD-EEEEEEE-FFFFFFF-GGGGGGG-HHHHHHH"
		tower  = "TTTTTTT-BBBBBBB-CCCCCCC-DDDDDDD-EEEEEEE-FFFFFFF-GGGGGGG-HHHHHHH"
		former = "FFFFFFF-BBBBBBB-CCCCCCC-DDDDDDD-EEEEEEE-FFFFFFF-GGGGGGG-HHHHHHH"
	)
	if err := os.MkdirAll(d.projectManifestDir(entry), 0700); err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{laptop: "Laptop", former: "Old PC"} {
		if err := manifest.Write(filepath.Join(d.projectManifestDir(entry), "device-name-"+id+".json"), name); err != nil {
			t.Fatal(err)
		}
	}
	index := map[string]any{}
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		var reply any
		switch r.URL.Path {
		case "/rest/system/connections":
			reply = map[string]any{"connections": map[string]any{laptop: map[string]any{"connected": true}, tower: map[string]any{"connected": false}}}
		case "/rest/config/devices":
			reply = []map[string]any{{"deviceID": self, "name": "x"}, {"deviceID": laptop, "name": "DESKTOP-1"}, {"deviceID": tower, "name": "Tower"}, {"deviceID": former, "name": "Invited", "paused": true}}
		case "/rest/db/status":
			reply = map[string]any{"state": "syncing", "needTotalItems": 2}
		case "/rest/db/completion":
			missing := map[string]any{"remoteState": "valid"}
			if query.Get("folder") == folder.ID && query.Get("device") == tower {
				missing = map[string]any{"remoteState": "unknown", "needItems": 3, "needDeletes": 1}
			}
			reply = missing
		case "/rest/db/file":
			reply = index[query.Get("file")]
		}
		if reply == nil {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer engine.Close()
	session := &syncSession{url: engine.URL, client: engine.Client(), deviceID: self, project: entry.Project, projectID: entry.Project.ID,
		manifestDir: d.projectManifestDir(entry), done: make(chan struct{})}
	d.mu.Lock()
	d.sessions[entry.ID] = &App{active: &entry, store: d.registry(), engine: &syncEngine{active: session}}
	d.mu.Unlock()

	saved := time.Date(2026, 12, 4, 10, 9, 0, 0, time.UTC)
	// put writes a file and the version of it that the engine knows.
	put := func(name, content, known string, at time.Time, version, modifiedBy string) map[string]any {
		t.Helper()
		if content != "" {
			putFixture(t, filepath.Join(docs, name), content)
			if err := os.Chtimes(filepath.Join(docs, name), at, at); err != nil {
				t.Fatal(err)
			}
		}
		hash, err := hex.DecodeString(activityHash([]byte(known), activityBlockSize))
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"name": `docs\` + name, "type": "FILE_INFO_TYPE_FILE", "size": len(known), "modified": saved, "modifiedBy": modifiedBy, "version": []string{version}, "blocksHash": hash}
	}
	both := func(file map[string]any, on ...string) map[string]any {
		devices := []map[string]any{}
		for _, id := range on {
			devices = append(devices, map[string]any{"id": id})
		}
		return map[string]any{"global": file, "local": file, "availability": devices}
	}
	index["docs/guide.md"] = both(put("guide.md", "text", "text", saved, "1", "LLLLLLL"), laptop)
	index["docs/here.md"] = both(put("here.md", "text", "text", saved, "1", "AAAAAAA"))
	index["docs/old.md"] = both(put("old.md", "text", "text", saved, "1", "FFFFFFF"), laptop)
	index["docs/edited.md"] = both(put("edited.md", "next", "text", saved.Add(time.Minute), "1", "LLLLLLL"), laptop)
	index["docs/rounded.md"] = both(put("rounded.md", "text", "text", saved.Add(time.Second), "1", "LLLLLLL"), laptop)
	index["docs/quick.md"] = both(put("quick.md", "next", "text", saved.Add(time.Second), "1", "LLLLLLL"), laptop)
	index["docs/touched.md"] = both(put("touched.md", "text", "text", saved.Add(time.Minute), "1", "LLLLLLL"), laptop)
	index["docs/removed.md"] = both(put("removed.md", "", "text", saved, "1", "LLLLLLL"), laptop)
	gone := put("gone.md", "", "", saved, "2", "LLLLLLL")
	gone["deleted"] = true
	index["docs/gone.md"] = both(gone, laptop)
	next := put("next.md", "text", "text", saved, "1", "AAAAAAA")
	index["docs/next.md"] = map[string]any{"local": next, "global": put("next.md", "", "newer", saved, "2", "LLLLLLL"), "availability": []map[string]any{{"id": laptop}}}
	index["docs/first.md"] = map[string]any{"local": map[string]any{}, "global": put("first.md", "", "text", saved, "1", "LLLLLLL"), "availability": []map[string]any{{"id": laptop}, {"id": tower, "fromTemporary": true}}}
	// This PC joined after these had been deleted, or another PC ignores them.
	index["docs/former.md"] = map[string]any{"local": map[string]any{}, "global": gone, "availability": []map[string]any{{"id": laptop}}}
	index["docs/again.md"] = index["docs/former.md"]
	putFixture(t, filepath.Join(docs, "again.md"), "text")
	theirs := put("theirs.md", "", "text", saved, "1", "LLLLLLL")
	theirs["invalid"] = true
	index["docs/theirs.md"] = map[string]any{"local": map[string]any{}, "global": theirs}
	ignored := put("ignored.md", "text", "text", saved, "1", "AAAAAAA")
	ignored["ignored"] = true
	index["docs/ignored.md"] = both(ignored)
	putFixture(t, filepath.Join(docs, "new.md"), "text")
	testlink.Directory(t, filepath.Join(docs, "link"), docs)
	putFixture(t, filepath.Join(folder.Path, ".stignore"), "/docs/*.log\n")

	mcpCall(t, client, "check_sync", map[string]any{}, &result)
	if result.State != "syncing" || result.Remaining != 2 || len(result.OtherPCs) != 2 || result.Files != nil {
		t.Fatalf("%+v", result)
	}
	for i, want := range []agentapi.PeerSync{{Device: "Laptop", Connected: true}, {Device: "Tower"}} {
		if got := result.OtherPCs[i]; got.Device != want.Device || got.Connected != want.Connected || got.Remaining == nil || *got.Remaining != 4*i {
			t.Fatal(got)
		}
	}
	own, on := d.activityDeviceName(), []string{"Laptop"}
	for name, want := range map[string]agentapi.FileSync{
		"guide.md": {State: "shared", SavedBy: "Laptop", On: on}, "here.md": {State: "shared", SavedBy: own, On: []string{}}, "old.md": {State: "shared", SavedBy: "Old PC", On: on},
		"rounded.md": {State: "shared", SavedBy: "Laptop", On: on}, "edited.md": {State: "unread"}, "quick.md": {State: "unread"}, "touched.md": {State: "unread"}, "new.md": {State: "unread"}, "removed.md": {State: "unread"},
		"next.md": {State: "arriving", SavedBy: "Laptop", On: on}, "first.md": {State: "arriving", SavedBy: "Laptop", On: on}, "gone.md": {State: "deleted", SavedBy: "Laptop", On: on},
		"former.md": {State: "deleted", SavedBy: "Laptop", On: on}, "again.md": {State: "unread"}, "theirs.md": {State: "unknown"},
		"none.md": {State: "unknown"}, "link/guide.md": {State: "unknown"}, "run.log": {State: "not_shared", Reason: "/docs/*.log"}, "ignored.md": {State: "not_shared", Reason: ".stignore"}, ".env": {State: "not_shared", Reason: ".env"}, ".claude/plan.md": {State: "not_shared", Reason: "shares .claude."}, ".": {State: "directory"},
	} {
		mcpCall(t, client, "check_sync", agentapi.CheckSync{Paths: []string{name}}, &result)
		got := result.Files[0]
		if len(result.Files) != 1 || got.Path != name || got.State != want.State || got.SavedBy != want.SavedBy || !slices.Equal(got.On, want.On) || (got.On == nil) != (want.On == nil) ||
			got.SavedAt.IsZero() == (want.On != nil) || !strings.Contains(got.Reason, want.Reason) {
			t.Errorf("%s: %+v", name, got)
		}
		result = agentapi.FolderSync{}
	}
	if runtime.GOOS == "windows" {
		mcpCall(t, client, "check_sync", agentapi.CheckSync{Paths: []string{"GUIDE.md"}}, &result)
		if result.Files[0].State != "shared" {
			t.Error("capital letters hid a file", result.Files)
		}
	}
	for _, paths := range [][]string{{"../../other"}, {"C:/outside"}, slices.Repeat([]string{"guide.md"}, 21)} {
		if message := rejectedTool(t, client, "check_sync", agentapi.CheckSync{Paths: paths}); !strings.Contains(message, "up to 20 file paths") {
			t.Error(message)
		}
	}
	engine.Close()
	if message := rejectedTool(t, client, "check_sync", map[string]any{}); !strings.Contains(message, "sync engine did not answer") {
		t.Error(message)
	}
	close(session.done)
	mcpCall(t, client, "check_sync", map[string]any{}, &result)
	if result.State != "stopped" {
		t.Error(result)
	}
}
