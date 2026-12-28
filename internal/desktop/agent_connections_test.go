package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/dbwodlf3/Syncworking/internal/agentsetup"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Called after two Syncthing processes have completed the normal invitation.
// A subsequently synchronized project file provides the transfer checkpoint.
func configureAdmittedAgents(t *testing.T, host, guest *Desktop, hostEntry, guestEntry projects.Entry) func() {
	t.Helper()
	claude := os.Getenv("SYNCWORKING_TEST_CLAUDE")
	if claude == "" {
		return func() {}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	t.Setenv("DISABLE_AUTOUPDATER", "1")
	for _, peer := range []struct {
		d     *Desktop
		entry projects.Entry
		name  string
	}{{host, hostEntry, "codex"}, {guest, guestEntry, "claude"}} {
		monitor, err := newConnectionMonitor(peer.d, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		path := monitor.program
		if peer.name == "claude" {
			path = claude
		}
		monitor.detect = func(...string) []agentworker.Installation {
			return []agentworker.Installation{{Name: peer.name, Path: path}}
		}
		monitor.login = func(agentworker.Installation, context.Context, string) string { return "signed-in" }
		monitor.scan(t.Context(), time.Now())
		for _, folder := range peer.entry.Project.Folders {
			rows := peer.d.agentConnections[peer.entry.ID][folder.ID]
			configured := false
			for _, row := range rows {
				if row.Client == peer.name && row.State == "configured" {
					configured = true
				}
			}
			if !configured {
				t.Fatal("missing local setup on enrolled peer", peer.name, rows)
			}
		}
	}
	return func() {
		t.Helper()
		for i, folder := range hostEntry.Project.Folders {
			for _, path := range []string{filepath.Join(folder.Path, ".claude", "settings.local.json"), filepath.Join(guestEntry.Project.Folders[i].Path, ".codex", "config.toml")} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("client settings crossed the sync connection", err)
				}
			}
		}
	}
}

func TestSetupFollowsLocalRegistrationAndLogin(t *testing.T) {
	t.Setenv("SYNCWORKING_ALLOW_MODEL_REVIEW", "")
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), ignoreTemplate: testIgnoreTemplate(t)}
	m, err := newConnectionMonitor(d, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	codex := agentworker.Installation{Name: "codex", Path: m.program}
	detections := 0
	m.detect = func(...string) []agentworker.Installation { detections++; return []agentworker.Installation{codex} }
	signedIn := false
	m.login = func(agentworker.Installation, context.Context, string) string {
		if signedIn {
			return "signed-in"
		}
		return "signed-out"
	}
	now := time.Now()
	m.scan(t.Context(), now)
	if detections != 0 {
		t.Fatal("probed before local enrollment")
	}
	entry := registerAgentProject(t, d, "Automatic connections")
	folder := entry.Project.Folders[0]
	status := func() agentsetup.Status {
		t.Helper()
		p, err := d.Projects()
		if err != nil {
			t.Fatal(err)
		}
		rows := p.AgentConnections[entry.ID][folder.ID]
		if len(rows) != 2 || rows[1].State != "not-found" {
			t.Fatal(rows)
		}
		return rows[0]
	}
	m.scan(t.Context(), now)
	if status().State != "signed-out" {
		t.Fatal(status())
	}
	if _, err := os.Stat(filepath.Join(folder.Path, ".codex")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("signed-out client was configured")
	}
	signedIn = true
	now = now.Add(time.Minute)
	m.scan(t.Context(), now)
	if status().State != "configured" || status().MCP || status().Hook {
		t.Fatal(status())
	}
	if len(d.signedInAgents) != 0 {
		t.Fatal("local client login enabled background model calls")
	}
	t.Setenv("SYNCWORKING_ALLOW_MODEL_REVIEW", "1")
	m.scan(t.Context(), now)
	if len(d.signedInAgents) != 1 {
		t.Fatal("local opt-in did not enable the signed-in review agent")
	}
	if _, err := os.Stat(filepath.Join(folder.Path, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("configured a missing client")
	}
	config := filepath.Join(folder.Path, ".codex", "config.toml")
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	m.scan(t.Context(), now)
	after, err := os.ReadFile(config)
	if err != nil || !bytes.Equal(before, after) || detections != 2 {
		t.Fatal("repeated discovery or configuration", err)
	}
	if !bytes.Contains(after, []byte(folder.ID)) {
		t.Fatal("missing pinned folder")
	}
	if err = d.registry().Remove(entry.ID); err != nil {
		t.Fatal(err)
	}
	newProject, err := projects.New("Rejoined", []string{folder.Path})
	if err != nil {
		t.Fatal(err)
	}
	entry = projects.Entry{ID: newProject.ID, Project: newProject, Role: "host"}
	folder = newProject.Folders[0]
	if err = d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	m.scan(t.Context(), now.Add(time.Second))
	rejoined, err := os.ReadFile(config)
	if err != nil || status().State != "configured" || !bytes.Contains(rejoined, []byte(folder.ID)) {
		t.Fatal("did not rebind the same folder on re-enrollment", err, status())
	}
	if err = d.registry().Remove(entry.ID); err != nil {
		t.Fatal(err)
	}
	m.scan(t.Context(), now.Add(2*time.Second))
	if _, err = os.Stat(filepath.Dir(config)); !errors.Is(err, os.ErrNotExist) || len(m.receipts()) != 0 {
		t.Fatal("a disconnected project kept its client settings", err)
	}
}

// This test executable stands in for the Claude CLI. It fails while something
// holds the lock that opening and changing projects needs.
func init() {
	library := os.Getenv("SYNCWORKING_FIXTURE_LIBRARY")
	if library == "" {
		return
	}
	lock, err := os.OpenFile(filepath.Join(library, "folder-changes.lock"), os.O_RDWR, 0600)
	if err != nil {
		os.Exit(2)
	}
	if free, err := process.TryLock(lock); err != nil || !free {
		os.Exit(3)
	}
	doc := map[string]any{}
	if i := slices.Index(os.Args, "add-json"); i >= 0 {
		folder, _ := os.Getwd()
		servers := map[string]any{"syncworking": json.RawMessage(os.Args[i+4])}
		doc["projects"] = map[string]any{filepath.ToSlash(folder): map[string]any{"mcpServers": servers}}
	}
	if atomicfile.WriteJSON(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json"), doc) != nil {
		os.Exit(4)
	}
	os.Exit(0)
}

func TestClaudeSetupLeavesTheProjectLibraryOpen(t *testing.T) {
	d, m, entry := setUpCodex(t)
	private := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", private)
	m.detect = func(...string) []agentworker.Installation {
		return []agentworker.Installation{{Name: "claude", Path: m.program}}
	}
	folder := entry.Project.Folders[0]
	check := func(state string, registered bool) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(private, ".claude.json"))
		if err != nil {
			t.Fatal(err)
		}
		if row := d.agentConnections[entry.ID][folder.ID][1]; row.State != state || bytes.Contains(data, []byte(folder.ID)) != registered {
			t.Fatal(row, string(data))
		}
	}
	t.Setenv("SYNCWORKING_FIXTURE_LIBRARY", d.library)
	m.scan(t.Context(), time.Now())
	check("configured", true)
	if err := d.RemoveAgentSetup(entry.ID, folder.ID, "claude"); err != nil {
		t.Fatal(err)
	}
	check("removed", false)
}

func setUpCodex(t *testing.T) (*Desktop, *connectionMonitor, projects.Entry) {
	t.Helper()
	t.Setenv("SYNCWORKING_ALLOW_MODEL_REVIEW", "")
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), ignoreTemplate: testIgnoreTemplate(t)}
	m, err := newConnectionMonitor(d, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.detect = func(...string) []agentworker.Installation {
		return []agentworker.Installation{{Name: "codex", Path: m.program}}
	}
	m.login = func(agentworker.Installation, context.Context, string) string { return "signed-in" }
	d.agentMonitor = m
	return d, m, registerAgentProject(t, d, "Connected folder")
}

func codexState(t *testing.T, d *Desktop, entry projects.Entry) (state string, settings bool) {
	t.Helper()
	folder := entry.Project.Folders[0]
	rows := d.agentConnections[entry.ID][folder.ID]
	if len(rows) != 2 || rows[0].Client != "codex" {
		t.Fatal(rows)
	}
	_, err := os.Stat(filepath.Join(folder.Path, ".codex", "config.toml"))
	return rows[0].State, err == nil
}

func TestDisconnectedClientStaysDisconnected(t *testing.T) {
	d, m, entry := setUpCodex(t)
	folder := entry.Project.Folders[0]
	now := time.Now()
	m.scan(t.Context(), now)
	if state, settings := codexState(t, d, entry); state != "configured" || !settings {
		t.Fatal(state, settings)
	}
	if err := d.RemoveAgentSetup(entry.ID, folder.ID, "codex"); err != nil {
		t.Fatal(err)
	}
	for _, later := range []time.Duration{0, 2 * time.Hour} {
		m.scan(t.Context(), now.Add(later))
		if state, settings := codexState(t, d, entry); state != "removed" || settings {
			t.Fatal(state, settings)
		}
	}
	if err := d.RestoreAgentSetup(entry.ID, folder.ID, "codex"); err != nil {
		t.Fatal(err)
	}
	if state, settings := codexState(t, d, entry); state != "configured" || !settings {
		t.Fatal(state, settings)
	}
	// Settings that a person changed stay, and the error says so.
	hooks := filepath.Join(folder.Path, ".codex", "hooks.json")
	data, err := os.ReadFile(hooks)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hooks, bytes.Replace(data, []byte("-task-hook"), []byte("--task-hook"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveAgentSetup(entry.ID, folder.ID, "codex"); !errors.Is(err, agentsetup.ErrKept) {
		t.Fatal(err)
	}
	if state, settings := codexState(t, d, entry); state != "removed" || settings {
		t.Fatal(state, settings)
	}
	if err := d.RemoveAgentSetup(entry.ID, "missing", "codex"); err == nil {
		t.Fatal("accepted an unknown folder")
	}
}

// The settings and the decision about them follow the folder, wherever it was.
func TestRelocatedFolderKeepsItsSetup(t *testing.T) {
	d, m, entry := setUpCodex(t)
	folder := &entry.Project.Folders[0]
	places := map[string]string{"first": folder.Path}
	login, now := "signed-in", time.Now()
	m.login = func(agentworker.Installation, context.Context, string) string { return login }
	m.scan(t.Context(), now)
	for i, step := range []struct {
		action, place string
		state         string
	}{
		{"move", "second", "configured"},
		{"move", "third", "configured"},
		{"move", "first", "configured"},
		{"copy", "fourth", "configured"},
		{"copy while signed out", "fifth", "configured"},
		{"disconnect", "", "removed"},
		{"move", "sixth", "removed"},
		{"copy", "seventh", "removed"},
		{"move", "second", "removed"},
		{"connect", "", "configured"},
		{"move", "third", "configured"},
	} {
		var err error
		from := folder.Path
		if step.place != "" {
			if places[step.place] == "" {
				places[step.place] = filepath.Join(t.TempDir(), step.place)
			}
			folder.Path = places[step.place]
			if step.action == "move" {
				err = os.Rename(from, folder.Path)
			} else {
				err = os.CopyFS(folder.Path, os.DirFS(from))
			}
			err = errors.Join(err, d.registry().Save(entry))
		}
		switch step.action {
		case "disconnect":
			err = d.RemoveAgentSetup(entry.ID, folder.ID, "codex")
		case "connect":
			err = d.RestoreAgentSetup(entry.ID, folder.ID, "codex")
		case "copy while signed out":
			login = "signed-out"
			now = now.Add(time.Second)
			m.scan(t.Context(), now)
			if state, _ := codexState(t, d, entry); state != "signed-out" {
				t.Fatal(state)
			}
			login = "signed-in"
		}
		if err != nil {
			t.Fatal(i, step, err)
		}
		for range 2 {
			now = now.Add(2 * time.Hour)
			m.scan(t.Context(), now)
			state, settings := codexState(t, d, entry)
			if state != step.state || settings != (state == "configured") {
				t.Fatal(i, step, state, settings)
			}
		}
		if data, err := os.ReadFile(filepath.Join(folder.Path, ".codex", "config.toml")); err == nil && !bytes.Contains(data, []byte(filepath.Base(folder.Path))) {
			t.Fatalf("%d %v: the settings name another place\n%s", i, step, data)
		}
		if _, err := os.Stat(filepath.Join(from, ".codex")); from != folder.Path && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(i, step, "the former folder kept the client settings", err)
		}
	}
}

// Another registration of the same project makes its own decisions.
func TestFolderRegisteredTwiceHasTwoSetups(t *testing.T) {
	d, m, entry := setUpCodex(t)
	other := entry
	other.ID = entry.ID + "-0123456789abcdef"
	other.Role, other.HostID, other.LocalName = "guest", testDeviceID("B"), "Second copy"
	other.Project = entry.Project.ForSharing()
	other.Project.Folders[0].Path = t.TempDir()
	if err := d.registry().Save(other); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	m.scan(t.Context(), now)
	if err := d.RemoveAgentSetup(entry.ID, entry.Project.Folders[0].ID, "codex"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		now = now.Add(2 * time.Hour)
		m.scan(t.Context(), now)
		if state, settings := codexState(t, d, entry); state != "removed" || settings {
			t.Fatal(state, settings)
		}
		if state, settings := codexState(t, d, other); state != "configured" || !settings {
			t.Fatal(state, settings)
		}
	}
}

// A damaged project file hides which folders the project still shares.
func TestDamagedProjectKeepsItsSetup(t *testing.T) {
	d, m, entry := setUpCodex(t)
	settings := filepath.Join(entry.Project.Folders[0].Path, ".codex", "config.toml")
	file := filepath.Join(d.library, entry.ID+".json")
	now := time.Now()
	check := func(kept bool) {
		t.Helper()
		m.scan(t.Context(), now)
		now = now.Add(2 * time.Hour)
		if _, err := os.Stat(settings); (err == nil) != kept {
			t.Fatal(err)
		}
	}
	check(true)
	if err := os.WriteFile(file, make([]byte, 300), 0600); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	check(false)
}

// An open settings directory would keep Windows from recycling the folder.
func TestRecyclingWithdrawsTheSetupFirst(t *testing.T) {
	d, m, entry := setUpCodex(t)
	m.scan(t.Context(), time.Now())
	if state, settings := codexState(t, d, entry); state != "configured" || !settings {
		t.Fatal(state, settings)
	}
	if err := d.RemoveProject(entry.ID); err != nil {
		t.Fatal(err)
	}
	if len(m.wake) != 1 {
		t.Fatal("the settings would stay until the next scheduled check")
	}
	// This folder is not a managed copy, so nothing reaches the Recycle Bin.
	if _, err := d.RecycleLocalCopy(LocalCopy{Path: entry.Project.Folders[0].Path}); err == nil {
		t.Fatal("recycled a linked folder")
	}
	if _, err := os.Stat(filepath.Join(entry.Project.Folders[0].Path, ".codex")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the client settings are still in the folder", err)
	}
}

// Receipts of v1.0.13 name neither the folder nor the client.
func TestEarlierReceiptsAreRenewed(t *testing.T) {
	for _, change := range []string{"the app moved", "the folder moved", "the project left"} {
		t.Run(change, func(t *testing.T) {
			d, m, entry := setUpCodex(t)
			m.scan(t.Context(), time.Now())
			folder := &entry.Project.Folders[0]
			receipt := m.receipts()[0]
			earlier := map[string]string{"Program": receipt.Program, "StateDir": receipt.StateDir, "FolderID": receipt.FolderID}
			if err := atomicfile.WriteJSON(m.receiptFile("codex", receipt.Folder), earlier); err != nil {
				t.Fatal(err)
			}
			m.attempts = nil
			if change != "the app moved" {
				m.scan(t.Context(), time.Now())
			}
			var err error
			before := folder.Path
			switch change {
			case "the app moved": // Only the receipt tells that the settings are its own.
				m.program = filepath.Join(t.TempDir(), "moved.exe")
				err = os.WriteFile(m.program, nil, 0700)
			case "the folder moved":
				folder.Path = filepath.Join(t.TempDir(), "moved")
				err = errors.Join(os.Rename(before, folder.Path), d.registry().Save(entry))
			case "the project left":
				err = d.registry().Remove(entry.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			m.scan(t.Context(), time.Now())
			if change != "the project left" {
				if state, _ := codexState(t, d, entry); state != "configured" {
					t.Fatal(state)
				}
				if err := d.RemoveAgentSetup(entry.ID, folder.ID, "codex"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := os.Stat(filepath.Join(folder.Path, ".codex")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("the client settings stay", err)
			}
		})
	}
}

// v1.0.13 named a folder as it was registered, also behind a junction.
func TestSetupBehindALinkIsRenewed(t *testing.T) {
	d, m, entry := setUpCodex(t)
	folder := &entry.Project.Folders[0]
	physical := folder.Path
	folder.Path = filepath.Join(t.TempDir(), "link")
	testlink.Directory(t, folder.Path, physical)
	if err := errors.Join(d.registry().Save(entry), prepareIgnores(physical, d.ignoreTemplate)); err != nil {
		t.Fatal(err)
	}
	earlier := m.endpoint(folder.ID, folder.Path)
	if state := agentsetup.Configure(t.Context(), m.detect()[0], earlier, agentsetup.Endpoint{}); state != "configured" {
		t.Fatal(state)
	}
	m.scan(t.Context(), time.Now())
	if state, settings := codexState(t, d, entry); state != "configured" || !settings {
		t.Fatal(state, settings)
	}
	if err := d.RemoveAgentSetup(entry.ID, folder.ID, "codex"); err != nil {
		t.Fatal(err)
	}
	if state, settings := codexState(t, d, entry); state != "removed" || settings {
		t.Fatal(state, settings)
	}
}

func TestDisconnectNamesEntriesThatStay(t *testing.T) {
	d, m, entry := setUpCodex(t)
	folder := entry.Project.Folders[0]
	config := filepath.Join(folder.Path, ".codex", "config.toml")
	const own = "[mcp_servers.syncworking]\ncommand = 'C:\\Portable\\Syncworking.exe'\nargs = [\"mcp\"]\n"
	if err := errors.Join(os.Mkdir(filepath.Dir(config), 0700), os.WriteFile(config, []byte(own), 0600)); err != nil {
		t.Fatal(err)
	}
	m.scan(t.Context(), time.Now())
	if state, _ := codexState(t, d, entry); state != "conflict" {
		t.Fatal(state)
	}
	if err := d.RemoveAgentSetup(entry.ID, folder.ID, "codex"); !errors.Is(err, agentsetup.ErrKept) {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(config); err != nil || string(data) != own {
		t.Fatal(string(data), err)
	}
}

func TestClientChecksBecomeRare(t *testing.T) {
	d, m, entry := setUpCodex(t)
	detections := 0
	login := "signed-out"
	m.detect = func(...string) []agentworker.Installation {
		detections++
		return []agentworker.Installation{{Name: "codex", Path: m.program}}
	}
	m.login = func(agentworker.Installation, context.Context, string) string { return login }
	now := time.Now()
	for end := now.Add(24 * time.Hour); now.Before(end); now = now.Add(time.Minute) {
		m.scan(t.Context(), now)
	}
	if detections < 24 || detections > 30 {
		t.Fatal("client checks in a day without changes", detections)
	}
	login = "signed-in"
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.run(ctx) }()
	d.CheckAgentClients()
	deadline := time.After(5 * time.Second)
	for state := ""; state != "configured"; {
		select {
		case <-deadline:
			t.Fatal("a requested check did not run", state)
		case <-time.After(10 * time.Millisecond):
			p, err := d.Projects()
			if err != nil {
				t.Fatal(err)
			}
			state = p.AgentConnections[entry.ID][entry.Project.Folders[0].ID][0].State
		}
	}
	cancel()
	<-done
}

func TestClientLoginSkipsSharedProjectMetadata(t *testing.T) {
	d, m, entry := setUpCodex(t)
	dir := d.projectManifestDir(entry)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	client := agentworker.Installation{Name: "codex", Path: filepath.Join(dir, "fixture.exe")}
	putFixture(t, client.Path, "stand-in")
	m.detect = func(...string) []agentworker.Installation { return []agentworker.Installation{client} }
	m.login = func(agentworker.Installation, context.Context, string) string {
		t.Error("checked a login with a client in the synchronized manifest")
		return "unavailable"
	}
	m.scan(t.Context(), time.Now())
	if state, _ := codexState(t, d, entry); state != "unsafe-program" {
		t.Fatalf("client status %q", state)
	}
}

func TestQueuedReviewRechecksConsentAndLocation(t *testing.T) {
	d, m, _ := setUpCodex(t)
	d.lastProjectPath = filepath.Join(t.TempDir(), "last-project.json")
	dir := t.TempDir()
	client := agentworker.Installation{Name: "codex", Path: filepath.Join(dir, "fixture.exe")}
	putFixture(t, client.Path, "stand-in")
	m.clients = map[string]detectedClient{"codex": {client, "signed-in"}}
	if err := d.SetModelReview(true); err != nil {
		t.Fatal(err)
	}
	agents := m.reviewers(nil)
	if len(agents) != 1 {
		t.Fatal("no reviewer")
	}
	// An unencodable packet stops the CLI before it can start a process.
	check := func(wantPacket bool) {
		t.Helper()
		_, err := agents[0].Run(t.Context(), "review", make(chan struct{}))
		var encoded *json.UnsupportedTypeError
		if err == nil || errors.As(err, &encoded) != wantPacket {
			t.Fatalf("expected packet processing %t, got %v", wantPacket, err)
		}
	}
	check(true)
	if err := d.SetModelReview(false); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := d.SetModelReview(true); err != nil {
		t.Fatal(err)
	}
	saveTestProject(t, d, dir)
	check(false)
}

func TestModelReviewSetting(t *testing.T) {
	d, m, _ := setUpCodex(t)
	if err := d.SetModelReview(true); err == nil {
		t.Fatal("stored a setting without a place for it")
	}
	d.lastProjectPath = filepath.Join(t.TempDir(), "last-project.json")
	now := time.Now()
	for _, allowed := range []bool{false, true, false} {
		if err := d.SetModelReview(allowed); err != nil {
			t.Fatal(err)
		}
		m.scan(t.Context(), now)
		if got, err := d.ModelReview(); err != nil || got != (ModelReviewSetting{Allowed: allowed}) || (len(d.signedInAgents) == 1) != allowed {
			t.Fatal(got, err, d.signedInAgents)
		}
	}
	t.Setenv("SYNCWORKING_ALLOW_MODEL_REVIEW", "1")
	if got, err := d.ModelReview(); err != nil || got != (ModelReviewSetting{Allowed: true, Fixed: true}) {
		t.Fatal(got, err)
	}
}

// Run the commands as written in the generated Codex TOML, Claude local
// registration and hooks JSON. Both clients use the same ephemeral TLS API.
func TestPackagedAutoConnectionsReportLifecycle(t *testing.T) {
	exe := os.Getenv("SYNCWORKING_TEST_MCP")
	if exe == "" {
		t.Skip("set SYNCWORKING_TEST_MCP to a packaged executable")
	}
	claude := os.Getenv("SYNCWORKING_TEST_CLAUDE")
	for _, name := range []string{"codex", "claude"} {
		t.Run(name, func(t *testing.T) {
			if name == "claude" && claude == "" {
				t.Skip("set SYNCWORKING_TEST_CLAUDE to a native CLI")
			}
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
			t.Setenv("DISABLE_AUTOUPDATER", "1")
			d := &Desktop{root: t.TempDir(), library: t.TempDir(), ignoreTemplate: testIgnoreTemplate(t)}
			entry := registerAgentProject(t, d, "Local agent")
			folder := entry.Project.Folders[0]
			state, _ := mcpTestAPI(t, d)
			monitor, err := newConnectionMonitor(d, state)
			if err != nil {
				t.Fatal(err)
			}
			monitor.program = exe
			clientPath := exe
			if name == "claude" {
				clientPath = claude
			}
			monitor.detect = func(...string) []agentworker.Installation {
				return []agentworker.Installation{{Name: name, Path: clientPath}}
			}
			monitor.login = func(agentworker.Installation, context.Context, string) string { return "signed-in" }
			monitor.scan(t.Context(), time.Now())
			var config struct {
				Command string
				Args    []string
				CWD     string
			}
			hookFile := filepath.Join(folder.Path, ".codex", "hooks.json")
			if name == "codex" {
				var doc struct {
					Servers map[string]struct {
						Command string
						Args    []string
						CWD     string
					} `toml:"mcp_servers"`
				}
				if _, err = toml.DecodeFile(filepath.Join(folder.Path, ".codex", "config.toml"), &doc); err != nil {
					t.Fatal(err)
				}
				config = doc.Servers["syncworking"]
			} else {
				hookFile = filepath.Join(folder.Path, ".claude", "settings.local.json")
				file, err := os.ReadFile(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json"))
				if err != nil {
					t.Fatal(err)
				}
				var doc struct {
					Projects map[string]struct {
						Servers map[string]struct {
							Command string
							Args    []string
							CWD     string
						} `json:"mcpServers"`
					}
				}
				if err = json.Unmarshal(file, &doc); err != nil {
					t.Fatal(err)
				}
				for path, project := range doc.Projects {
					if rel, e := filepath.Rel(folder.Path, filepath.FromSlash(path)); e == nil && rel == "." {
						config = project.Servers["syncworking"]
					}
				}
				t.Setenv("CLAUDE_PROJECT_DIR", folder.Path)
			}
			if config.Command != exe {
				t.Fatal("missing generated executable")
			}
			cmd := exec.Command(config.Command, config.Args...)
			cmd.Dir = config.CWD
			// Exercise both MCP handshake forms supported by the shipped server.
			options := &mcp.ClientSessionOptions{}
			if name == "claude" {
				options.ProtocolVersion = "2025-11-25"
			}
			client := mcp.NewClient(&mcp.Implementation{Name: name, Version: "test"}, nil)
			session, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, options)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			file, err := os.ReadFile(hookFile)
			if err != nil {
				t.Fatal(err)
			}
			var hooks struct {
				Hooks map[string][]struct {
					Handlers []struct {
						Command string
						Args    []string
					} `json:"hooks"`
				}
			}
			if err = json.Unmarshal(file, &hooks); err != nil {
				t.Fatal(err)
			}
			run := func(event, tool, cwd string) string {
				t.Helper()
				h := hooks.Hooks[event][0].Handlers[0]
				var cmd *exec.Cmd
				if name == "codex" {
					cmd = testCodexHookCommand(t.Context(), h.Command)
				} else {
					cmd = exec.CommandContext(t.Context(), h.Command, h.Args...)
				}
				payload, _ := json.Marshal(map[string]string{"hook_event_name": event, "tool_name": tool, "session_id": "s1", "turn_id": "t1", "cwd": cwd})
				cmd.Dir = folder.Path
				cmd.Stdin = bytes.NewReader(payload)
				out, err := cmd.CombinedOutput()
				if err != nil || !json.Valid(out) {
					t.Fatal(event, string(out), err)
				}
				return strings.TrimSpace(string(out))
			}
			key := regexp.MustCompile(`[a-f0-9]{32}`).FindString(run("UserPromptSubmit", "", folder.Path))
			if key == "" {
				t.Fatal("submit did not provide a private key")
			}
			run("PreToolUse", "Write", folder.Path)
			var list struct{ Tasks []AgentTask }
			mcpCall(t, session, "list_tasks", map[string]any{}, &list)
			if len(list.Tasks) != 1 || list.Tasks[0].Status != "working" {
				t.Fatal(list)
			}
			mcpCall(t, session, "complete_task", map[string]string{"task_key": key, "note": "Verified"}, nil)
			if run("Stop", "", folder.Path) != "{}" {
				t.Fatal("completed assignment stayed open")
			}
			if run("UserPromptSubmit", "", t.TempDir()) != "{}" {
				t.Fatal("hook acted outside the enrolled folder")
			}
			monitor.scan(t.Context(), time.Now())
			p, err := d.Projects()
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range p.AgentConnections[entry.ID][folder.ID] {
				if row.Client == name && (row.State != "configured" || !row.MCP || !row.Hook) {
					t.Fatal("missing actual contact", row)
				}
			}
		})
	}
}

// The desktop app holds the login for its own sessions, so its CLI reports
// signed-out here. The folder still needs its MCP server and hooks.
func TestSetupCoversClientSignedInByItsDesktopApp(t *testing.T) {
	t.Setenv("SYNCWORKING_ALLOW_MODEL_REVIEW", "1")
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), ignoreTemplate: testIgnoreTemplate(t)}
	folder := registerAgentProject(t, d, "Desktop client").Project.Folders[0]
	m, err := newConnectionMonitor(d, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.detect = func(...string) []agentworker.Installation {
		return []agentworker.Installation{{Name: "codex", Path: m.program, AppLogin: true}}
	}
	m.login = func(agentworker.Installation, context.Context, string) string { return "signed-out" }
	m.scan(t.Context(), time.Now())
	config, err := os.ReadFile(filepath.Join(folder.Path, ".codex", "config.toml"))
	if err != nil || !bytes.Contains(config, []byte(folder.ID)) {
		t.Fatal("did not connect the desktop app's client", err)
	}
	if len(d.signedInAgents) != 0 {
		t.Fatal("offered model reviews without a usable login")
	}
}
