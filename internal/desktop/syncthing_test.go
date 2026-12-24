package desktop

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func testIgnoreTemplate(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "stignore.template"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func testApp(t *testing.T, name string, ports *Desktop) *App {
	t.Helper()
	root := t.TempDir()
	library := filepath.Join(root, name, "projects")
	if err := os.MkdirAll(library, 0700); err != nil {
		t.Fatal(err)
	}
	port, err := ports.projectPort(name)
	if err != nil {
		t.Fatal(err)
	}
	app := &App{
		store:  projects.Store{Directory: library, FolderRoot: filepath.Join(root, "received")},
		engine: &syncEngine{ignoreTemplate: testIgnoreTemplate(t), root: filepath.Join(root, name, "profiles"), syncPort: port},
	}
	t.Cleanup(app.Stop)
	return app
}

func testSyncthingPeers(t *testing.T) (*App, *App) {
	t.Helper()
	// Both engines initialize their databases on the same machine. On a cold
	// Windows builder even the first per-folder status read can take 15s.
	// Peers keep distinct LAN ports across restarts, even while both are offline.
	ports := &Desktop{library: t.TempDir()}
	host, guest := testApp(t, "host", ports), testApp(t, "guest", ports)
	host.engine.apiTimeout, guest.engine.apiTimeout = time.Minute, time.Minute
	return host, guest
}

func TestExistingProjectProfilePaths(t *testing.T) {
	d := &Desktop{root: t.TempDir()}
	projectID := strings.Repeat("a", 32)
	// These directory names are part of the on-disk format for existing devices.
	for _, tc := range []struct{ role, entryID, directory string }{
		{"host", projectID, "eea3f18a2a459ec9786d10e2fcdc22cd242b625bb568439b6ecfc50b00b53512"},
		{"guest", projectID + "-" + strings.Repeat("b", 16), "4cbaf17a4da1fecaf746db9491e0ae3eec6e1e6a01488d5a5a6b0dc0a310f285"},
	} {
		entry := projects.Entry{ID: tc.entryID, Role: tc.role}
		want := filepath.Join(d.root, tc.directory, "manifest")
		if got := d.projectManifestDir(entry); got != want {
			t.Errorf("%s manifest = %q, want %q", tc.role, got, want)
		}
	}
}

func TestEngineRejectsSharedExecutable(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	source := registerAgentProject(t, d, "Shared tools")
	target := registerAgentProject(t, d, "Project to open")
	file := filepath.Join(source.Project.Folders[0].Path, "fixture.exe")
	if err := os.WriteFile(file, nil, 0700); err != nil {
		t.Fatal(err)
	}
	app := &App{engine: &syncEngine{}, store: d.registry()}
	_, err := app.startEngine(target.Project.ID, target.ID, "host", file, target.Project.Folders)
	if err == nil || !strings.Contains(err.Error(), "공유 폴더 밖") {
		t.Fatal("accepted a sync engine from another project's share", err)
	}
}

func TestSharedFolderIgnoreUpgrade(t *testing.T) {
	template := strings.ReplaceAll(testIgnoreTemplate(t), "\r\n", "\n")
	required, defaults, ok := strings.Cut(template, projectRulesMarker+"\n")
	if !ok {
		t.Fatal("missing project rules marker")
	}
	for _, name := range []string{
		agentapi.TaskTokenFile, agentapi.ManagementTokenFile, "receiver-secret", "task-hooks", "control-key", "nearby-key",
		".codex", ".claude", ".mcp.json", ".npmrc", ".pypirc", ".docker", ".kube", "*.ppk",
	} {
		if !strings.Contains(required, "\n"+name+"{,~*}\n") {
			t.Fatalf("missing credential exclusion for %s", name)
		}
	}
	if !strings.Contains(required, "\n*.local.*\n") {
		t.Fatal("missing local overrides exclusion")
	}
	legacy := strings.TrimRight(strings.ReplaceAll(legacyIgnoreTemplate, "\r\n", "\n"), "\n")
	custom := "// Project-owned rules.\n/private-work\n!keep.tmp\n*~"
	for _, tc := range []struct{ name, bom, newline, header string }{
		{"full", "", "\n", "// Per-installation agent state."},
		{"unix", "", "\n", "// Local authentication files."},
		{"windows", "\uFEFF", "\r\n", "// Git, local tools, caches, and generated output."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, ".stignore")
			content := func(text string) string { return tc.bom + strings.ReplaceAll(text, "\n", tc.newline) }
			_, common, ok := strings.Cut(legacy, tc.header)
			if !ok {
				t.Fatal("missing previous defaults")
			}
			if err := os.WriteFile(file, []byte(content(tc.header+common+"\n"+custom)), 0600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := prepareIgnores(dir, template); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(file)
				if err != nil || string(got) != content(required+projectRulesMarker+"\n"+custom+"\n"+defaults) {
					t.Fatal("upgrade changed project-owned rules, newline style or encoding", err)
				}
			}
		})
	}
	dir := t.TempDir()
	file := filepath.Join(dir, ".stignore")
	if err := prepareIgnores(dir, template); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != template {
		t.Fatal("new folder did not get the full defaults", err)
	}
	// Project rules and optional defaults can be edited after the protected block.
	edited := required + projectRulesMarker + "\n!keep.tmp\n*.tmp\n"
	if err := os.WriteFile(file, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepareIgnores(dir, template); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != edited {
		t.Fatal("overwrote the folder's own rules", err)
	}
	// Rules written for another tool, or an edited copy of the template, stay as
	// they are below the protected block, where they cannot expose credentials.
	for _, own := range []string{
		custom,
		"\uFEFF" + strings.ReplaceAll(custom, "\n", "\r\n") + "\r\n",
		strings.Replace(template, "\n.env{,~*}\n", "\n!.env\n", 1),
		strings.Replace(template, "\n.npmrc{,~*}\n", "\n!.npmrc\n", 1),
	} {
		rules, marked := strings.CutPrefix(own, "\uFEFF")
		want := required + projectRulesMarker + "\n"
		if marked {
			want = "\uFEFF" + strings.ReplaceAll(want, "\n", "\r\n")
		}
		want += rules
		if err := os.WriteFile(file, []byte(own), 0600); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := prepareIgnores(dir, template); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != want {
				t.Fatal("changed the folder's own rules or lost the protected block", err)
			}
		}
	}
}

func TestManagedIgnoreUpgradePreservesTail(t *testing.T) {
	template := strings.ReplaceAll(testIgnoreTemplate(t), "\r\n", "\n")
	complete, defaults, ok := strings.Cut(template, projectRulesMarker+"\n")
	first, _, found := strings.Cut(complete, credentialRulesMarker+"\n")
	if !ok || !found || !strings.HasSuffix(first, "secrets{,~*}\n\n") {
		t.Fatal("missing boundary after the previous protected rules")
	}
	// The releases 1.0.12 to 1.0.14 look for these 58 lines at the start of the
	// file. New rules follow them, and prepareIgnores has to know both blocks.
	lines := strings.SplitAfter(complete, "\n")
	released := strings.Join(lines[:min(58, len(lines))], "")
	if hash := fmt.Sprintf("%x", sha256.Sum256([]byte(released))); hash != "b66b59221d88dda5cbcd6abd9303b577e2c2b0181ae3135b3b0f9dd52605e200" {
		t.Fatal("changed the protected rules of the earlier releases")
	}
	linux := ignoreTemplateFor("linux", template)
	anyCaseRules, _, _ := strings.Cut(linux, projectRulesMarker+"\n")
	releasedAnyCase, _, _ := strings.Cut(ignoreTemplateFor("linux", released+projectRulesMarker), projectRulesMarker)
	for _, rule := range []string{"(?i)secrets{,~*}", "(?i)*.pem{,~*}", "(?i)*.local.*", credentialRulesMarker} {
		if !strings.Contains(anyCaseRules, "\n"+rule+"\n") {
			t.Fatal("on Linux, names in capitals escape", rule)
		}
	}
	if ignoreTemplateFor("windows", template) != template || !strings.HasSuffix(linux, defaults) {
		t.Fatal("changed rules that need no case")
	}
	// Releases up to 1.0.13 compare the start of the file with their own rules.
	if _, accepted := cutIgnoreRules(linux, complete); !accepted {
		t.Fatal("an earlier release could not open the folder any more")
	}
	for name, upgrade := range map[string]struct{ template, previous, required string }{
		"credentials":          {template, first, complete},
		"any case":             {linux, complete, anyCaseRules},
		"credentials any case": {linux, first, anyCaseRules},
		"1.0.14":               {template, released, complete},
		"1.0.14 any case":      {linux, releasedAnyCase, anyCaseRules},
		"1.0.13 any case":      {linux, released, anyCaseRules},
	} {
		t.Run(name, func(t *testing.T) {
			testIgnoreUpgrade(t, upgrade.template, upgrade.previous, upgrade.required, defaults)
		})
	}
}

func testIgnoreUpgrade(t *testing.T, template, previous, required, defaults string) {
	for _, tc := range []struct{ name, bom, newline, tail string }{
		{"original defaults", "", "\n", "\n\n" + projectRulesMarker + "\n" + defaults},
		{"edited defaults", "\uFEFF", "\r\n", "\r\n\r\n" + projectRulesMarker + "\r\n!keep.tmp\n*.tmp\r\n"},
		{"no marker", "", "\n", "\n!important.txt\r\n!.npmrc"},
		{"no final newline", "\uFEFF", "\r\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, ".stignore")
			content := func(prefix string) string {
				return tc.bom + strings.ReplaceAll(strings.TrimRight(prefix, "\n"), "\n", tc.newline) + tc.tail
			}
			if err := os.WriteFile(file, []byte(content(previous)), 0600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := prepareIgnores(dir, template); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(file)
				if err != nil || string(got) != content(required) {
					t.Fatal("expected one credential block and an unchanged user suffix", err)
				}
			}
		})
	}
}

func TestStaleSyncFolderStartup(t *testing.T) {
	profile, folder := t.TempDir(), t.TempDir()
	project := strings.Repeat("a", 32)
	allowed := &sharedFolders{folders: []projects.Folder{{ID: project + "-01", Path: folder}}}
	configuration := func(path string, paused bool) {
		t.Helper()
		data := fmt.Sprintf(`<configuration><folder id="%s" path="%s"><paused>%t</paused></folder></configuration>`,
			allowed.folders[0].ID, escapeXML(path), paused)
		if err := os.WriteFile(filepath.Join(profile, "config.xml"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	stale := func(shared *sharedFolders) bool {
		t.Helper()
		config, err := readProfileConfig(profile)
		if err != nil {
			t.Fatal(err)
		}
		return config.stale(project, filepath.Join(profile, "manifest"), shared)
	}
	configuration(folder, false)
	if stale(allowed) {
		t.Fatal("known folder should resume normally")
	}
	if !stale(nil) {
		t.Fatal("pending guest started with old folders")
	}
	configuration(t.TempDir(), false)
	if !stale(allowed) {
		t.Fatal("stale folder was allowed to start")
	}
	// The engine must not touch a folder on a missing drive before it is paused.
	allowed.unavailable = map[string]string{allowed.folders[0].ID: "missing"}
	if !stale(allowed) {
		t.Fatal("missing folder was allowed to start")
	}
	found := &sharedFolders{} // A start names only the folders that it has found.
	if !stale(found) {
		t.Fatal("missing folder was allowed to start")
	}
	configuration(t.TempDir(), true)
	if stale(allowed) || stale(found) {
		t.Fatal("a missing folder that is already paused held back the others")
	}
}

func TestPausedStartupProtectsFormerFolderMarkers(t *testing.T) {
	profile, current, former := t.TempDir(), t.TempDir(), t.TempDir()
	manifest := filepath.Join(profile, "manifest")
	expected := sharedFolders{folders: []projects.Folder{{ID: "shared", Path: current}}}.paths("project", manifest)
	for _, tc := range []struct {
		name, id, path string
		fresh, reset   bool
	}{
		{"removed before last shutdown", "removed", former, false, true},
		{"moved to another path", "shared", former, false, true},
		{"unchanged", "shared", current, false, false},
		{"reused after rejoining", "shared", current, true, true},
		{"unchanged manifest", "project-manifest", manifest, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var patched, deleted atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/rest/config/folders/"+tc.id {
					t.Errorf("unexpected path %q", r.URL.Path)
				}
				switch r.Method {
				case http.MethodPatch:
					var settings struct {
						Paused           bool
						Path, MarkerName string
					}
					if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
						t.Error(err)
					}
					files, err := os.ReadDir(settings.Path)
					if !settings.Paused || settings.MarkerName != ".stfolder" || filepath.Dir(settings.Path) != profile ||
						settings.Path == manifest || err != nil || len(files) != 0 {
						t.Errorf("expected a paused folder in a private empty directory, got %+v, %v", settings, err)
					}
					patched.Store(true)
				case http.MethodDelete:
					if !patched.Load() {
						t.Error("the old path was still configured when its index was dropped")
					}
					deleted.Store(true)
				default:
					t.Errorf("unexpected request %s", r.Method)
				}
			}))
			defer server.Close()
			session := &syncSession{
				url: server.URL, client: server.Client(), projectID: "project",
				manifestDir: manifest, pausedStartup: true,
			}
			path, _ := json.Marshal(tc.path)
			folders := map[string]syncConfigRecord{tc.id: {"path": path}}
			if err := session.removeObsoleteFolders(folders, expected, folderIdentities{}, tc.fresh); err != nil {
				t.Fatal(err)
			}
			if patched.Load() != tc.reset || deleted.Load() != tc.reset {
				t.Fatalf("patch = %t, delete = %t, want reset = %t", patched.Load(), deleted.Load(), tc.reset)
			}
			if files, err := os.ReadDir(profile); err != nil || len(files) != 0 {
				t.Fatalf("reset directory was left behind: %v, %v", files, err)
			}
		})
	}
}

// An earlier session can have ended before it resumed a guarded start. A device
// that is paused on its own still has to approve this PC.
func TestOpeningProjectResumesPausedProfile(t *testing.T) {
	d := testDesktop(t)
	managerID, heldID := testDeviceID("B"), testDeviceID("C")
	entry := joinedEntry(t, managerID)
	app, engine := openMember(t, d, entry, testDeviceID("A"), managerID, heldID)
	configure := func(wantHeld bool) {
		t.Helper()
		if err := app.engine.configure(entry.Project); err != nil {
			t.Fatal(err)
		}
		if engine.paused(managerID) || engine.paused(heldID) != wantHeld || engine.pausedFolders() != 0 {
			t.Fatalf("after opening: %+v", engine.config)
		}
	}
	guardedStart := func() {
		for _, kind := range []string{"devices", "folders"} {
			for _, record := range engine.config[kind].([]any) {
				record.(map[string]any)["paused"] = true
			}
		}
	}
	if err := app.engine.pause(heldID); err != nil {
		t.Fatal(err)
	}
	configure(true)
	guardedStart()
	app.engine.active.pausedStartup, app.engine.active.held = true, map[string]bool{heldID: true}
	// The update can take effect although its answer is lost.
	engine.foldersSaved = http.StatusInternalServerError
	if err := app.engine.configure(entry.Project); err == nil {
		t.Fatal("ignored a failed update")
	}
	engine.foldersSaved = http.StatusOK
	app.engine.active.pausedStartup = false // The app restarts.
	configure(true)
	guardedStart()
	// It ended while it was replacing the control folder.
	engine.config["folders"] = slices.DeleteFunc(engine.config["folders"].([]any), func(record any) bool {
		return record.(map[string]any)["id"] == entry.Project.ID+"-manifest"
	})
	configure(true)
	guardedStart()
	app.engine.active.held = nil // An earlier version did not note which one it was.
	configure(false)
}

// A guarded start pauses the other devices too, and can end before it resumes
// them.
func TestHeldDevicesOutlastGuardedStart(t *testing.T) {
	profile, project := t.TempDir(), strings.Repeat("a", 32)
	for _, step := range []struct {
		name          string
		control       string // The control folder in the profile.
		first, second bool   // The devices that the profile lists as paused.
		guarded, held bool   // The kind of the next start, and the first device after it.
	}{
		{"the first device waits for an invitation", "running", true, false, true, true},
		{"the start was cut short", "paused", true, true, true, true},
		{"so was the next one", "paused", true, true, false, true},
		{"so was one that replaced the control folder", "missing", true, true, false, true},
		{"the device was approved", "running", false, false, true, false},
		{"that start was cut short", "paused", true, true, false, false},
		{"so was one that replaced the control folder", "missing", true, true, false, false},
	} {
		folder := ""
		if step.control != "missing" {
			folder = fmt.Sprintf(`<folder id="%s-manifest" path="manifest"><device id="FIRST"/><paused>%t</paused></folder>`, project, step.control == "paused")
		}
		data := fmt.Sprintf(`<configuration>%s<device id="FIRST"><paused>%t</paused></device><device id="SECOND"><paused>%t</paused></device></configuration>`,
			folder, step.first, step.second)
		if err := os.WriteFile(filepath.Join(profile, "config.xml"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		config, err := readProfileConfig(profile)
		if err != nil {
			t.Fatal(err)
		}
		if held, err := config.heldDevices(project, profile, step.guarded); err != nil || held["FIRST"] != step.held || held["SECOND"] {
			t.Fatalf("%s: held %v, %v", step.name, held, err)
		}
	}
}

func TestPeerDisplayNameFromSharedMetadata(t *testing.T) {
	id := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	session := &syncSession{project: projects.Project{ID: "project"}, manifestDir: t.TempDir()}
	path := filepath.Join(session.manifestDir, "device-name-"+id+".json")
	if got := session.peerDisplayName(id); got != "" {
		t.Fatalf("legacy peer without a name record got %q", got)
	}
	for _, data := range []string{`{"name":"wrong shape"}`, `"\n"`, `""`} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if got := session.peerDisplayName(id); got != "" {
			t.Fatalf("invalid name record %s returned %q", data, got)
		}
	}
	if err := os.WriteFile(path, []byte(`"작업실"`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := session.peerDisplayName(id); got != "작업실" {
		t.Fatalf("expected configured device name, got %q", got)
	}
}

func TestProjectAdmissionAndRevocation(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING to a Syncthing 2.x executable")
	}
	host, guest := testSyncthingPeers(t)
	for _, side := range []*App{host, guest} {
		discovery, err := newNearbyDiscovery(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		side.engine.nearby = discovery
	}
	for side, other := range map[*App]*App{host: guest, guest: host} {
		peer := other.engine.nearby.self
		side.engine.nearby.online[peer.ID] = nearbyPresence{name: peer.Name, expires: time.Now().Add(time.Hour)}
	}
	host.engine.deviceName = func() string { return "작업실" }
	guestName := "편집 PC"
	guest.engine.deviceName = func() string { return guestName }
	roots := []string{t.TempDir(), t.TempDir()}
	folders := []string{filepath.Join(roots[0], "source & scripts"), filepath.Join(roots[1], "media files")}
	for _, folder := range folders {
		if err := os.Mkdir(folder, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "baseline.txt"), []byte("already here"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	hostState, err := createSessionProject(host, "Design", folders, binary)
	if err != nil {
		t.Fatal(err)
	}
	if len(hostState.Entry.Project.Folders) != 2 {
		t.Fatal("project did not register both directories")
	}
	setupInvite := func() InvitationResult {
		t.Helper()
		result, err := host.CreateCode("127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := setupInvite()
	waiting, err := joinSessionProject(guest, first.Code, binary)
	if err != nil || waiting.WaitingID == "" {
		t.Fatalf("expected pending admission: %v", err)
	}
	before, err := host.Status()
	if err != nil || before.Pending == nil || len(before.Sync.Peers) != 0 {
		t.Fatalf("unapproved guest was added: %v", err)
	}
	if before.Pending.Name != guestName {
		t.Fatalf("request showed %q instead of the configured guest name", before.Pending.Name)
	}
	if err := guest.engine.revoke(waiting.WaitingID); err == nil {
		t.Fatal("guest could remove its own device")
	}
	if _, err := guest.DecideGuest(waiting.WaitingID, true); err == nil {
		t.Fatal("guest could approve its own request")
	}
	if _, err := host.DecideGuest(waiting.WaitingID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := guest.CheckJoin(); !errors.Is(err, errAdmissionClosed) {
		t.Fatalf("expected rejection, got %v", err)
	}

	second := setupInvite()
	waiting, err = joinSessionProject(guest, second.Code, binary)
	if err != nil || waiting.WaitingID == "" {
		t.Fatalf("expected pending admission: %v", err)
	}
	code, err := parseCode(second.Code)
	if err != nil {
		t.Fatal(err)
	}
	changed := code
	changed.Fingerprint = strings.Repeat("0", 64)
	if _, err := changed.requestJoin(waiting.WaitingID, "guest", guest.engine.syncPort); err == nil {
		t.Fatal("certificate mismatch accepted")
	}
	if _, err := host.DecideGuest(waiting.WaitingID, true); err != nil {
		t.Fatal(err)
	}
	public, err := code.requestJoin(waiting.WaitingID, "guest", guest.engine.syncPort)
	if err != nil || len(public.Folders) != 2 {
		t.Fatalf("approved manifest unavailable: %v", err)
	}
	for _, folder := range public.Folders {
		if folder.Path != "" {
			t.Fatal("host local path exposed")
		}
	}
	joined, err := guest.CheckJoin()
	if err != nil || joined.Entry == nil {
		t.Fatalf("guest could not finish setup: %v", err)
	}
	if len(joined.Entry.Project.Folders) != 2 {
		t.Fatal("guest did not configure both project folders")
	}
	if _, err := code.requestJoin(hostState.Sync.DeviceID, "second", guest.engine.syncPort); err == nil {
		t.Fatal("code was accepted for a different device")
	}

	// An existing peer has no discovery tag until its first metadata sync.
	guestDiscoveryID := guest.engine.nearby.self.ID
	guestPresence := host.engine.nearby.online[guestDiscoveryID]
	guestPresence.address = "127.0.0.1"
	host.engine.nearby.online[guestDiscoveryID] = guestPresence
	connectedBy := time.Now().Add(40 * time.Second)
	for {
		state, err := host.Status()
		if err != nil {
			t.Fatal(err)
		}
		if len(state.Sync.Peers) == 1 && state.Sync.Peers[0].Connected {
			if peer := state.Sync.Peers[0]; peer.NearbyID != guestDiscoveryID {
				t.Fatalf("live project connection did not identify the legacy guest: %+v", peer)
			}
			break
		}
		if time.Now().After(connectedBy) {
			t.Fatal("guest did not establish its project connection")
		}
		time.Sleep(200 * time.Millisecond)
	}
	guestPresence.address = ""
	host.engine.nearby.online[guestDiscoveryID] = guestPresence

	// Name changes reach existing members even before anyone edits a project file.
	for _, side := range []*App{host, guest} {
		if err := side.refresh(); err != nil {
			t.Fatal(err)
		}
	}
	waitForPeer := func(side *App, id, name, nearbyID string) {
		t.Helper()
		deadline := time.Now().Add(40 * time.Second)
		for {
			state, err := side.Status()
			if err != nil {
				t.Fatal(err)
			}
			peers := state.Sync.Peers
			if len(peers) == 1 && peers[0].ID == id && peers[0].DisplayName == name && peers[0].NearbyID == nearbyID {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected peer %s named %q, got %+v", id, name, peers)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	waitForPeer(host, joined.Sync.DeviceID, guestName, guest.engine.nearby.self.ID)
	waitForPeer(guest, hostState.Sync.DeviceID, "작업실", host.engine.nearby.self.ID)
	guestName = "Studio PC"
	if err := guest.refresh(); err != nil {
		t.Fatal(err)
	}
	waitForPeer(host, joined.Sync.DeviceID, guestName, guest.engine.nearby.self.ID)

	write := func(file, contents string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	waitFor := func(file, want string) {
		t.Helper()
		deadline := time.Now().Add(40 * time.Second)
		for time.Now().Before(deadline) {
			if contents, err := os.ReadFile(file); err == nil && string(contents) == want {
				return
			}
			time.Sleep(125 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", file)
	}
	guestFolders := joined.Entry.Project.Folders
	privateFiles := []string{".env", agentapi.TaskTokenFile, agentapi.ManagementTokenFile}
	for i, folder := range folders {
		waitFor(filepath.Join(guestFolders[i].Path, "baseline.txt"), "already here")
		for _, name := range privateFiles {
			write(filepath.Join(folder, name), "private fixture")
		}
		write(filepath.Join(folder, "shared.txt"), "host edit")
		waitFor(filepath.Join(guestFolders[i].Path, "shared.txt"), "host edit")
		write(filepath.Join(guestFolders[i].Path, "shared.txt"), "guest edit")
		waitFor(filepath.Join(folder, "shared.txt"), "guest edit")
		for _, name := range privateFiles {
			if _, err := os.Stat(filepath.Join(guestFolders[i].Path, name)); !os.IsNotExist(err) {
				t.Fatalf("ignored file %s was shared: %v", name, err)
			}
		}
	}
	hostActivity := &Desktop{root: host.engine.root, library: host.store.Directory, ignoreTemplate: host.engine.ignoreTemplate}
	guestActivity := &Desktop{root: guest.engine.root, library: guest.store.Directory, ignoreTemplate: guest.engine.ignoreTemplate,
		sessions: map[string]*App{joined.Entry.ID: guest}, lastProjectPath: filepath.Join(t.TempDir(), "last-project.json"), releaseVersion: "v1.2.2"}
	t.Cleanup(hostActivity.activityIndexes.close)
	t.Cleanup(guestActivity.activityIndexes.close)
	deadline := time.Now().Add(20 * time.Second)
	for {
		for _, side := range []*App{host, guest} {
			if err := side.engine.publishDeviceMetadata(); err != nil {
				t.Fatal(err)
			}
		}
		ready := true
		for _, query := range []struct {
			desktop *Desktop
			entryID string
		}{{hostActivity, hostState.Entry.ID}, {guestActivity, joined.Entry.ID}} {
			report, err := query.desktop.ProjectActivity(query.entryID, 7)
			if err != nil {
				t.Fatal(err)
			}
			if len(report.Contributors) != 2 {
				ready = false
				continue
			}
			for _, person := range report.Contributors {
				if person.DeviceID != hostState.Sync.DeviceID && person.DeviceID != joined.Sync.DeviceID {
					t.Fatalf("unexpected device: %+v", person)
				}
				for _, file := range person.Files {
					if file.Path != "shared.txt" {
						t.Fatalf("initial inventory or ignored file counted: %+v", file)
					}
				}
				ready = ready && len(person.Files) == 2
			}
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("both devices did not report activity for both folders")
		}
		time.Sleep(125 * time.Millisecond)
	}
	if _, err := guest.RevokeGuest(hostState.Sync.DeviceID); err == nil {
		t.Fatal("guest could revoke another device")
	}
	verifyActivityHistorySync(t, host, guestActivity, hostState, joined.Entry.ID)
	verifyAgentTaskSync(t, hostActivity, guestActivity, hostState.Entry.ID, joined.Entry.ID)
	verifyMCPPeerHandoff(t, hostActivity, guestActivity, hostState.Entry.ID, folders[0], guestFolders[0].Path)
	checkLocalSettings := configureAdmittedAgents(t, hostActivity, guestActivity, *hostState.Entry, *joined.Entry)
	if changed, err := hostActivity.AddAgentInstructions(hostState.Entry.ID, hostState.Entry.Project.Folders[0].ID); err != nil || !changed {
		t.Fatal("could not install agent instructions", err)
	}
	waitFor(filepath.Join(guestFolders[0].Path, "CLAUDE.md"), "@AGENTS.md\n")
	instructions, err := os.ReadFile(filepath.Join(folders[0], "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(filepath.Join(guestFolders[0].Path, "AGENTS.md"), string(instructions))
	checkLocalSettings()
	scanFirstFolder := func(app *App) {
		t.Helper()
		if err := app.engine.active.api(http.MethodPost, "db/scan?folder="+hostState.Entry.Project.Folders[0].ID, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	hostFile := filepath.Join(hostState.Entry.Project.Folders[0].Path, "shared.txt")
	guestFile := filepath.Join(guestFolders[0].Path, "shared.txt")
	guest.Stop()
	waitForPeer(host, joined.Sync.DeviceID, guestName, guest.engine.nearby.self.ID)
	write(hostFile, "host offline edit")
	scanFirstFolder(host)
	host.Stop()
	if _, err := guest.OpenProject(joined.Entry.ID, binary); err != nil {
		t.Fatal(err)
	}
	write(guestFile, "guest offline edit")
	scanFirstFolder(guest)
	reopened, err := host.OpenProject(hostState.Entry.ID, binary)
	if err != nil || reopened.Sync.DeviceID != hostState.Sync.DeviceID || len(reopened.Sync.Peers) != 1 {
		t.Fatalf("host could not restore the project and its membership: %v", err)
	}
	for _, side := range []struct {
		app  *App
		id   string
		file string
	}{{host, reopened.Entry.ID, hostFile}, {guest, joined.Entry.ID, guestFile}} {
		desktop := &Desktop{root: side.app.engine.root, library: side.app.store.Directory}
		deadline := time.Now().Add(40 * time.Second)
		for {
			desktop.scanFileConflicts()
			projects, err := desktop.Projects()
			if err != nil {
				t.Fatal(err)
			}
			conflicts := projects.FileConflicts[side.id]
			if len(conflicts) == 1 && conflicts[0].Original == side.file && len(conflicts[0].Copies) == 1 {
				copyPath := conflicts[0].Copies[0]
				if _, err := os.Stat(copyPath); err != nil {
					t.Fatal(err)
				}
				verifySyncedConflictThroughMCP(t, desktop, side.file, copyPath)
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("conflict copy for %s not listed: %+v", side.file, conflicts)
			}
			time.Sleep(125 * time.Millisecond)
		}
	}
	revoked, err := host.RevokeGuest(waiting.WaitingID)
	if err != nil || len(revoked.Sync.Peers) != 0 {
		t.Fatalf("host did not revoke the guest: %v", err)
	}
	for _, folder := range folders {
		write(filepath.Join(folder, "after-revocation.txt"), "must stay on host")
	}
	for _, folder := range reopened.Entry.Project.Folders {
		if err := host.engine.active.api(http.MethodPost, "db/scan?folder="+folder.ID, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, folder := range guestFolders {
		if _, err := os.Stat(filepath.Join(folder.Path, "after-revocation.txt")); !os.IsNotExist(err) {
			t.Fatal("revoked guest received new content")
		}
	}
}
