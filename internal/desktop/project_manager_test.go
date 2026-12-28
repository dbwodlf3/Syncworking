package desktop

import (
	"cmp"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

func testDeviceID(letter string) string {
	return strings.TrimSuffix(strings.Repeat(strings.Repeat(letter, 7)+"-", 8), "-")
}

// membershipEngine keeps the part of a Syncthing configuration that changes
// when devices join and leave a project.
type membershipEngine struct {
	mu           sync.Mutex
	config       map[string]any
	connected    map[string]string // The folder state that each connected device reports.
	stalled      string            // Requests with this in their address get no answer in time.
	answers      int               // So many of them still get one.
	address      string            // Of the connected devices.
	synced       []string          // Devices whose files were seen here.
	deletions    int               // Local deletions that those devices have not received.
	lists        map[[2]string]int // Replaces the two above with one number per folder and device.
	files        map[string]string // What a folder has, in the engine's words.
	index        map[string]string // What the engine knows about local files that are missing.
	remembered   int               // Every deletion in the local index of a folder.
	folderState  string            // Of those that are not paused. They are still being scanned without it.
	watchError   string
	scans        int
	scanStatus   int
	saveStatus   int
	foldersSaved int // The answer after the folders changed.
	stop         func()
}

func (engine *membershipEngine) devices() []string {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	var ids []string
	for _, device := range engine.config["devices"].([]any) {
		ids = append(ids, device.(map[string]any)["deviceID"].(string))
	}
	return ids
}

func (engine *membershipEngine) paused(id string) bool {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return slices.ContainsFunc(engine.config["devices"].([]any), func(device any) bool {
		return device.(map[string]any)["deviceID"] == id && device.(map[string]any)["paused"] == true
	})
}

func (engine *membershipEngine) pausedFolders() (count int) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	for _, folder := range engine.config["folders"].([]any) {
		if folder.(map[string]any)["paused"] == true {
			count++
		}
	}
	return count
}

func (engine *membershipEngine) pauseFolder(id string, paused bool) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	engine.folder(id)["paused"] = paused
}

// folder is called with the engine locked.
func (engine *membershipEngine) folder(id string) map[string]any {
	for _, folder := range engine.config["folders"].([]any) {
		if record := folder.(map[string]any); record["id"] == id {
			return record
		}
	}
	return nil
}

func (engine *membershipEngine) connect(ids ...string) {
	engine.setConnected("valid", ids...)
}

// refuse imitates a device that removed this one. It still accepts connections
// for a moment.
func (engine *membershipEngine) refuse(id string) {
	engine.setConnected("unknown", id)
}

func (engine *membershipEngine) setConnected(state string, ids ...string) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	engine.connected = map[string]string{}
	for _, id := range ids {
		engine.connected[id] = state
	}
}

func (engine *membershipEngine) stall(address string) { engine.stallAfter(0, address) }

func (engine *membershipEngine) stallAfter(answers int, address string) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	engine.answers, engine.stalled = answers, address
}

func (engine *membershipEngine) isBusy(r *http.Request) bool {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.stalled == "" || !strings.Contains(r.URL.String(), engine.stalled) {
		return false
	}
	engine.answers--
	return engine.answers < 0
}

func (engine *membershipEngine) shares(id string) bool {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return engine.connected[id] == "valid"
}

func (engine *membershipEngine) setFolders(scanStatus, deletions int) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	engine.scanStatus, engine.deletions = scanStatus, deletions
}

func (engine *membershipEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	endpoint := strings.TrimPrefix(r.URL.Path, "/rest/")
	if id, ok := strings.CutPrefix(endpoint, "config/devices/"); ok && r.Method == http.MethodDelete {
		engine.config["devices"] = slices.DeleteFunc(engine.config["devices"].([]any), func(device any) bool {
			return device.(map[string]any)["deviceID"] == id
		})
		return
	} else if ok && r.Method == http.MethodPatch {
		for _, device := range engine.config["devices"].([]any) {
			if record := device.(map[string]any); record["deviceID"] == id && json.NewDecoder(r.Body).Decode(&record) != nil {
				w.WriteHeader(http.StatusBadRequest)
			}
		}
		return
	}
	switch r.Method + " " + endpoint {
	case "GET system/ping":
		fmt.Fprint(w, "{}")
	case "POST system/shutdown":
		engine.stop()
	case "POST db/scan":
		engine.scans++
		w.WriteHeader(engine.scanStatus)
	case "GET db/status":
		if engine.folder(r.URL.Query().Get("folder"))["paused"] == true {
			fmt.Fprint(w, `{"localDeleted":0,"state":""}`) // This is no error for the engine.
			return
		}
		fmt.Fprintf(w, `{"localDeleted":%d,"state":%q,"watchError":%q}`, engine.remembered, cmp.Or(engine.folderState, "scanning"), engine.watchError)
	case "GET db/browse":
		if files, ok := engine.files[r.URL.Query().Get("folder")]; ok {
			fmt.Fprint(w, files)
		} else {
			w.WriteHeader(http.StatusInternalServerError)
		}
	case "GET db/file":
		if local, ok := engine.index[r.URL.Query().Get("file")]; !ok {
			http.NotFound(w, r)
		} else if local != "" {
			fmt.Fprintf(w, `{"local":%s,"global":{"version":["AAAAAAA:9","BBBBBBB:9"]}}`, local) // Another PC has a newer one.
		} else {
			w.WriteHeader(http.StatusInternalServerError)
		}
	case "GET db/completion":
		id := r.URL.Query().Get("device")
		if engine.folder(r.URL.Query().Get("folder"))["paused"] == true {
			http.NotFound(w, r)
			return
		}
		completion := map[string]any{"remoteState": cmp.Or(engine.connected[id], "unknown")}
		deletions, listed := engine.deletions, slices.Contains(engine.synced, id)
		if engine.lists != nil {
			deletions, listed = engine.lists[[2]string{r.URL.Query().Get("folder"), id}]
		}
		if listed {
			completion["sequence"], completion["needDeletes"] = 1, deletions
		}
		_ = json.NewEncoder(w).Encode(completion)
	case "GET system/connections":
		links := map[string]any{}
		for id := range engine.connected {
			links[id] = map[string]any{"connected": true, "type": "tcp-client", "address": engine.address}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"connections": links})
	case "GET config/devices":
		_ = json.NewEncoder(w).Encode(engine.config["devices"])
	case "GET config/folders":
		_ = json.NewEncoder(w).Encode(engine.config["folders"])
	case "PUT config/folders":
		var folders []any
		if json.NewDecoder(r.Body).Decode(&folders) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		engine.config["folders"] = folders
		w.WriteHeader(engine.foldersSaved)
	case "GET config/defaults/folder":
		fmt.Fprint(w, "{}")
	case "POST system/resume":
		for _, device := range engine.config["devices"].([]any) {
			if record := device.(map[string]any); record["deviceID"] == r.URL.Query().Get("device") {
				record["paused"] = false
			}
		}
	case "GET config":
		_ = json.NewEncoder(w).Encode(engine.config)
	case "PUT config":
		config := map[string]any{}
		if json.NewDecoder(r.Body).Decode(&config) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if w.WriteHeader(engine.saveStatus); engine.saveStatus == http.StatusOK {
			engine.config = config
		}
	default:
		http.NotFound(w, r)
	}
}

// openMember registers a running project with a test engine that lists the
// given devices. The first one is this PC.
func openMember(t *testing.T, d *Desktop, entry projects.Entry, devices ...string) (*App, *membershipEngine) {
	t.Helper()
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	profile := projectProfilePath(d.root, entry.Role, entry.ID)
	session := &syncSession{
		projectID: entry.Project.ID, project: entry.Project, role: entry.Role, deviceID: devices[0], port: 22001,
		manifestDir: filepath.Join(profile, "manifest"), done: make(chan struct{}),
	}
	if err := os.MkdirAll(session.manifestDir, 0700); err != nil {
		t.Fatal(err)
	}
	activityTestDevice(t, profile)
	var members, folders []any
	for _, id := range devices {
		members = append(members, map[string]any{"deviceID": id})
	}
	for id, path := range (sharedFolders{folders: entry.Project.Folders}).paths(entry.Project.ID, session.manifestDir) {
		folders = append(folders, map[string]any{"id": id, "path": path, "devices": members})
	}
	engine := &membershipEngine{address: "127.0.0.1:22001", scanStatus: http.StatusOK, saveStatus: http.StatusOK, foldersSaved: http.StatusOK, synced: devices[1:], config: map[string]any{
		"devices": members, "folders": folders, "defaults": map[string]any{"device": map[string]any{}},
	}}
	api := httptest.NewServer(engine)
	t.Cleanup(api.Close)
	session.url, session.client = api.URL, &http.Client{Transport: impatientClient{api.Client().Transport, engine.isBusy}}
	ws := &App{store: d.registry(), active: &entry, engine: &syncEngine{
		root: d.root, active: session, syncPort: 22001, ignoreTemplate: d.ignoreTemplate, activityIndexes: &d.activityIndexes,
	}}
	d.sessions[entry.ID] = ws
	// There is no engine process to stop at the end of the test.
	engine.stop = sync.OnceFunc(func() { close(session.done) })
	t.Cleanup(engine.stop)
	return ws, engine
}

func joinedEntry(t *testing.T, managerID string) projects.Entry {
	t.Helper()
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, err := projects.New("Team", []string{folder})
	if err != nil {
		t.Fatal(err)
	}
	return projects.Entry{
		ID: guestEntryID(connectionCode{ProjectID: project.ID, DeviceID: managerID}), SpaceID: projects.DefaultSpaceID,
		Role: "guest", HostID: managerID, Project: project,
	}
}

// earlierVersion imitates a Manager that cannot list its files.
func earlierVersion(answer http.HandlerFunc) http.Handler {
	server := http.NewServeMux()
	server.HandleFunc("/files", http.NotFound)
	server.HandleFunc("/", answer)
	return server
}

// testInvitation creates the code that a Manager with an admission server
// gives out.
func testInvitation(t *testing.T, manager *httptest.Server, projectID, deviceID string) string {
	t.Helper()
	address := manager.Listener.Addr().(*net.TCPAddr)
	return encodeInvitation(t, connectionCode{
		Host: address.IP.String(), InvitePort: address.Port, SyncPort: 22001, DeviceID: deviceID, ProjectID: projectID,
		Token:       base64.RawURLEncoding.EncodeToString(make([]byte, 24)),
		Fingerprint: fmt.Sprintf("%x", sha256.Sum256(manager.Certificate().Raw)), Expires: time.Now().Add(time.Minute).Unix(),
	})
}

func encodeInvitation(t *testing.T, code connectionCode) string {
	t.Helper()
	raw, err := json.Marshal(code)
	if err != nil {
		t.Fatal(err)
	}
	return codePrefix + base64.RawURLEncoding.EncodeToString(raw)
}

func TestTakeOverProject(t *testing.T) {
	d := testDesktop(t)
	self, managerID := testDeviceID("A"), testDeviceID("B")
	entry := joinedEntry(t, managerID)
	entry.HostID = "" // Older entries do not name the Manager.
	if _, err := d.TakeOverProject(entry.ID); !errors.Is(err, errSyncStopped) {
		t.Fatalf("took over a stopped project: %v", err)
	}
	ws, engine := openMember(t, d, entry, self, managerID)

	engine.connect(managerID)
	state, err := d.Status(entry.ID)
	if err != nil || state.ManagerAway || !state.Sync.Peers[0].Manager {
		t.Fatalf("connected Manager not recognized: %+v, %v", state, err)
	}
	if _, err := d.TakeOverProject(entry.ID); !errors.Is(err, errManagerConnected) {
		t.Fatalf("took over from a connected Manager: %v", err)
	}
	if _, err := ws.CreateCode("127.0.0.1"); err == nil {
		t.Fatal("a guest created an invitation")
	}

	engine.refuse(managerID)
	if state, err = d.Status(entry.ID); err != nil || state.ManagerAway || state.Sync.Peers[0].Connected {
		t.Fatalf("offered a takeover during a short disconnection: %+v, %v", state, err)
	}
	earlier := time.Now().Add(-managerAwayDelay)
	ws.managerMissing, ws.managerChecked = earlier, earlier
	if state, err = d.Status(entry.ID); err != nil || state.ManagerAway {
		t.Fatalf("counted time in which nobody looked for the Manager: %v", err)
	}
	ws.managerMissing = earlier
	if state, err = d.Status(entry.ID); err != nil || !state.ManagerAway {
		t.Fatalf("did not notice the missing Manager: %v", err)
	}
	engine.setFolders(http.StatusInternalServerError, 2) // A takeover does not wait for a scan.
	folder := entry.Project.Folders[0]
	warning := Deletions{Count: 2, Folders: map[string]int{folder.ID: 2}, Unchecked: []string{folder.Name}}
	if deletions, err := d.UnsentDeletions(entry.ID); err != nil || !reflect.DeepEqual(deletions, warning) {
		t.Fatalf("deletions to warn about: %+v, %v", deletions, err)
	}
	if state, err = d.TakeOverProject(entry.ID); err != nil || state.ManagerAway || state.Sync.Peers[0].Manager {
		t.Fatalf("takeover state: %+v, %v", state, err)
	}
	want := entry
	want.HostID, want.Manages = managerID, true
	saved, err := d.registry().Read(entry.ID)
	if err != nil || !reflect.DeepEqual(saved, want) || !reflect.DeepEqual(*state.Entry, want) {
		t.Fatalf("takeover changed the registration:\nsaved %+v\nwant  %+v, %v", saved, want, err)
	}
	if got := engine.devices(); !slices.Equal(got, []string{self, managerID}) {
		t.Fatalf("takeover changed the devices: %v", got)
	}
	if role := agentProjectDetail(entry.ID, state).Role; role != "host" {
		t.Fatalf("agents see role %q after the takeover", role)
	}
	if _, err := ws.CreateCode("127.0.0.1"); err != nil {
		t.Fatalf("the new Manager cannot invite: %v", err)
	}
	ws.invite.close()
	if _, err := d.TakeOverProject(entry.ID); err != nil {
		t.Fatalf("repeated takeover: %v", err)
	}
	if _, err := d.RevokeGuest(entry.ID, managerID); err != nil || !slices.Equal(engine.devices(), []string{self}) {
		t.Fatalf("the new Manager cannot remove the previous one: %v, %v", engine.devices(), err)
	}
}

func TestReconnectProjectToAnotherManager(t *testing.T) {
	d := testDesktop(t)
	self, managerID, nextID := testDeviceID("A"), testDeviceID("B"), testDeviceID("C")
	entry := joinedEntry(t, managerID)
	ws, engine := openMember(t, d, entry, self, managerID)
	if err := manifest.Write(filepath.Join(d.projectManifestDir(entry), "device-name-"+nextID+".json"), "Studio PC"); err != nil {
		t.Fatal(err)
	}

	var response atomic.Int32
	next := httptest.NewTLSServer(earlierVersion(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(response.Load()))
		// The inviting PC can have renamed the project or changed its folders.
		renamed := entry.Project.ForSharing()
		renamed.Name = "Renamed elsewhere"
		_ = json.NewEncoder(w).Encode(renamed)
	}))
	defer next.Close()
	invite := func(deviceID string) string {
		t.Helper()
		return testInvitation(t, next, entry.Project.ID, deviceID)
	}
	request := func(status int) {
		t.Helper()
		response.Store(http.StatusAccepted)
		if id, err := d.ReconnectProject(invite(nextID), ""); err != nil || id != entry.ID {
			t.Fatalf("reconnect request: %q, %v", id, err)
		}
		state, err := d.Status(entry.ID)
		if err != nil || state.Entry == nil || state.WaitingID != self {
			t.Fatalf("the project left the screen while waiting: %+v, %v", state, err)
		}
		if list, err := d.Projects(); err != nil || len(list.Joins) != 0 || list.States[entry.ID] != stateOffline {
			t.Fatalf("a reconnecting project is listed as a new one: %+v, %v", list, err)
		}
		response.Store(int32(status))
	}
	poll := func() { _ = d.pollReconnect(ws) }
	unchanged := func(joinError string) {
		t.Helper()
		state, err := d.Status(entry.ID)
		if err != nil || state.Entry == nil || !reflect.DeepEqual(*state.Entry, entry) || state.WaitingID != "" || state.JoinError != joinError {
			t.Fatalf("unexpected state: %+v, %v", state, err)
		}
		if info := agentProjectDetail(entry.ID, state); info.JoinError != joinError || info.WaitingDeviceID != "" {
			t.Fatalf("an agent cannot tell why the request ended: %+v", info)
		}
		if got := engine.devices(); !slices.Equal(got, []string{self, managerID}) {
			t.Fatalf("devices changed without an approval: %v", got)
		}
	}

	known, err := d.InvitedProject(invite(nextID))
	if want := (&KnownProject{Name: "Team", Inviter: "Studio PC", DeviceID: nextID, Recorded: true}); err != nil || !reflect.DeepEqual(known, want) {
		t.Fatalf("invited project: %+v, %v", known, err)
	}
	pair := sshPair{peer: managerID, manifest: d.projectManifestDir(entry)}
	if err := errors.Join(os.MkdirAll(pair.localDir(), 0700), atomicfile.WriteJSON(pair.approvalPath(), sshHostApproval{})); err != nil {
		t.Fatal(err)
	}
	for id, replaced := range map[string]bool{nextID: true, managerID: false} {
		if known, err = d.InvitedProject(invite(id)); err != nil || known.SignsIn != replaced {
			t.Fatalf("the current Manager can sign in here: %+v, %v", known, err)
		}
	}
	if err := os.RemoveAll(pair.localDir()); err != nil {
		t.Fatal(err)
	}
	if known, err = d.InvitedProject(invite(managerID)); err != nil || !known.Current || known.Connected || known.Recorded {
		t.Fatalf("invitation from the current Manager: %+v, %v", known, err)
	}
	if _, err := d.InvitedProject(invite(self)); !errors.Is(err, errOwnInvitation) {
		t.Fatalf("own invitation: %v", err)
	}
	if _, err := d.InvitedProject(strings.Repeat("0", 64)); err == nil {
		t.Fatal("found an invitation that was never received")
	}
	if _, err := d.JoinInSpace(projects.DefaultSpaceID, invite(nextID), ""); !errors.Is(err, errProjectOnThisPC) || len(d.sessions) != 1 {
		t.Fatalf("registered the same project twice: %v", err)
	}
	engine.connect(managerID)
	if _, err := d.ReconnectProject(invite(nextID), ""); !errors.Is(err, errAlreadyInProject) {
		t.Fatalf("left a connected Manager: %v", err)
	}
	engine.connect()
	response.Store(http.StatusServiceUnavailable)
	if _, err := d.ReconnectProject(invite(nextID), ""); err == nil {
		t.Fatal("ignored a failed request")
	}
	unchanged("")

	listed := func(want string) {
		t.Helper()
		if list, err := d.Projects(); err != nil || list.States[entry.ID] != want {
			t.Fatalf("project listed as %q, %v; want %q", list.States[entry.ID], err, want)
		}
	}
	request(http.StatusForbidden)
	listed(stateOffline)
	poll()
	unchanged(errAdmissionClosed.Error())
	listed(stateError)
	d.CancelReconnect(entry.ID)
	unchanged("")
	listed(stateOffline)

	request(http.StatusOK)
	d.CancelReconnect(entry.ID)
	poll()
	unchanged("")

	// The person agreed to leave an absent Manager. It can come back first.
	request(http.StatusOK)
	engine.connect(managerID)
	poll()
	unchanged(errManagerReturned.Error())
	listed(stateScanning)
	if known, err = d.InvitedProject(invite(managerID)); err != nil || !known.Current || !known.Connected {
		t.Fatalf("invitation from the connected Manager: %+v, %v", known, err)
	}
	engine.connect()

	// If it comes back while a person is asked, it gets the deletions first.
	engine.setFolders(http.StatusOK, 3)
	request(http.StatusOK)
	poll()
	if state, err := d.Status(entry.ID); err != nil || state.JoinDeletions != 3 || !state.ManagerCanReturn {
		t.Fatalf("the question hides what happens without an answer: %+v, %v", state, err)
	}
	engine.connect(managerID)
	poll()
	unchanged(errDeletionsSent.Error())
	listed(stateError)
	d.CancelReconnect(entry.ID)
	unchanged("")
	listed(stateScanning)
	engine.connect()

	request(http.StatusServiceUnavailable)
	poll()
	if state, err := d.Status(entry.ID); err != nil || state.WaitingID == "" || state.JoinError == "" {
		t.Fatalf("a failed request ended the wait: %+v, %v", state, err)
	}
	if !slices.Contains(d.interruptions(), "admission") {
		t.Fatal("an update would drop the request")
	}
	// Files deleted here would disappear from the other PCs too. The approval
	// holds until a person accepts the number that the check found.
	approved := func(deletions int, joinError string) {
		t.Helper()
		poll()
		state, err := d.Status(entry.ID)
		if err != nil || !state.JoinChecking || state.JoinDeletions != deletions || state.JoinError != joinError || state.Entry.HostID != managerID {
			t.Fatalf("approved request: %+v, %v", state, err)
		}
		if info := agentProjectDetail(entry.ID, state); info.JoinDeletions != deletions || info.JoinError != joinError || info.WaitingDeviceID != self {
			t.Fatalf("an agent cannot tell what the request waits for: %+v", info)
		}
		if list, err := d.Projects(); err != nil || slices.Contains(list.Requests, Request{Kind: requestDeletions, ProjectID: entry.ID, DeviceID: nextID}) != (deletions > 0) {
			t.Fatalf("questions for the person: %v, %v", list.Requests, err)
		}
		if got := engine.devices(); !slices.Equal(got, []string{self, managerID}) {
			t.Fatalf("connected before the check: %v", got)
		}
	}
	response.Store(http.StatusOK)
	engine.setFolders(http.StatusInternalServerError, 0)
	approved(0, errProjectFolder.Error())
	response.Store(http.StatusForbidden) // The code can expire after the approval.
	engine.setFolders(http.StatusOK, 3)
	approved(0, errProjectFolder.Error()) // An unplugged drive is not read over and over.
	ws.reconnect.retry = time.Time{}
	approved(3, "")
	d.ConfirmReconnect(entry.ID, 2)
	approved(3, "")
	d.ConfirmReconnect(entry.ID, 3)
	// Remote access setup can hold its lock for minutes. The project stays usable.
	d.remoteSetupMu.Lock()
	approved(0, "")
	d.remoteSetupMu.Unlock()
	engine.saveStatus = http.StatusInternalServerError
	poll()
	failed := ws.joinError
	if failed == "" {
		t.Fatal("ignored a failed change")
	}
	approved(0, failed)
	engine.saveStatus, ws.reconnect.retry = http.StatusOK, time.Time{}
	poll()
	want := entry
	want.HostID = nextID
	state, err := d.Status(entry.ID)
	if err != nil || state.WaitingID != "" || state.JoinError != "" || !reflect.DeepEqual(*state.Entry, want) {
		t.Fatalf("approved project: %+v, %v", state, err)
	}
	if saved, err := d.registry().Read(entry.ID); err != nil || !reflect.DeepEqual(saved, want) {
		t.Fatalf("saved project: %+v, %v", saved, err)
	}
	if got := engine.devices(); !slices.Equal(got, []string{self, nextID}) {
		t.Fatalf("the previous Manager kept its access: %v", got)
	}

	// A PC that manages the project keeps the devices it admitted.
	if _, err := d.TakeOverProject(entry.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{managerID, nextID} {
		if known, err := d.InvitedProject(invite(id)); err != nil || !known.Manages || known.Current {
			t.Fatalf("invitation between Managers: %+v, %v", known, err)
		}
	}
	response.Store(http.StatusOK)
	engine.setFolders(http.StatusOK, 0)
	// This PC removed its first Manager. Nothing tells which files that one has.
	engine.synced, engine.remembered = []string{nextID}, 4
	accept := func(stalled string) {
		t.Helper()
		if _, err := d.ReconnectProject(invite(managerID), ""); err != nil {
			t.Fatal(err)
		}
		engine.stall(stalled)
		if state, err = d.Status(entry.ID); err != nil || state.WaitingID != self || state.JoinDeletions != 0 {
			t.Fatalf("invitation from the first Manager: %+v, %v", state, err)
		}
	}
	asked := func(canReturn bool) {
		t.Helper()
		if state, err = d.Status(entry.ID); err != nil || state.JoinDeletions != engine.remembered || state.ManagerCanReturn != canReturn {
			t.Fatalf("question about the deletions: %+v, %v", state, err)
		}
	}
	returned := func() {
		t.Helper()
		engine.connect(nextID)
		if state, err = d.Status(entry.ID); err != nil || state.WaitingID != "" || state.JoinError != errDeletionsSent.Error() {
			t.Fatalf("the question outlived its answer: %+v, %v", state, err)
		}
	}
	// The one before the takeover is still a device and passes the deletions on.
	accept("")
	poll()
	asked(true)
	returned()
	// If it was connected before, it has them already. The question then stays,
	// also if a busy engine never confirmed that, and after a new connection.
	accept("db/completion?folder=" + entry.Project.ID + "-manifest")
	poll()
	asked(false)
	engine.stall("")
	asked(false)
	engine.connect()
	asked(false)
	engine.connect(nextID)
	asked(false)
	// The question is not about what is deleted here later, but the next one is.
	engine.setFolders(http.StatusOK, 1)
	engine.connect()
	asked(false)
	engine.connect(nextID)
	asked(false)
	d.ConfirmReconnect(entry.ID, engine.remembered)
	engine.remembered++
	if settled, err := d.settleDeletions(ws, ws.reconnect); settled || err != nil {
		t.Fatalf("connects without a question about the later deletions: %v", err)
	}
	engine.connect()
	asked(true)
	d.CancelReconnect(entry.ID)
	engine.connect(nextID)
	// A folder that was unavailable there gets them only after it is back.
	accept("")
	poll()
	asked(false)
	engine.connect()
	asked(true)
	returned()
	// The engine tells nothing about a folder that is unavailable here.
	engine.setFolders(http.StatusOK, 0)
	accept("")
	poll()
	asked(false)
	engine.pauseFolder(entry.Project.Folders[0].ID, true)
	engine.connect()
	asked(true)
	returned()
	engine.pauseFolder(entry.Project.Folders[0].ID, false)
	accept("")
	poll()
	asked(false)
	d.ConfirmReconnect(entry.ID, engine.remembered)
	poll()
	if state, err = d.Status(entry.ID); err != nil || state.WaitingID != "" || state.Entry.HostID != nextID || !state.Entry.Manages {
		t.Fatalf("connected Managers: %+v, %v", state, err)
	}
	if got := engine.devices(); !slices.Equal(got, []string{self, nextID, managerID}) {
		t.Fatalf("a Manager lost a device: %v", got)
	}
}

// A Manager that removed this PC is still a device here. It must not connect
// before files that were deleted here in the meantime are settled, however the
// request ends.
func TestReconnectToRegisteredManager(t *testing.T) {
	d := testDesktop(t)
	self, managerID := testDeviceID("A"), testDeviceID("B")
	entry := joinedEntry(t, managerID)
	ws, engine := openMember(t, d, entry, self, managerID)
	var requests, response atomic.Int32
	var cancelled atomic.Value // The path that a person cancels the request on.
	cancelled.Store("")
	var connects atomic.Bool // The Manager connects right before it gets the request.
	const noAnswer = 0
	manager := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == cancelled.Load() {
			d.CancelReconnect(entry.ID)
		}
		if r.URL.Path != "/join" {
			if connects.Load() {
				engine.connect(managerID)
			}
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		if !engine.paused(managerID) && !engine.shares(managerID) {
			t.Error("the Manager got the request before it was paused")
		}
		status := int(response.Load())
		if status == noAnswer {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(entry.Project.ForSharing())
	}))
	defer manager.Close()
	accept := func(status int) {
		t.Helper()
		requests.Store(0)
		response.Store(int32(status))
		if _, err := d.ReconnectProject(testInvitation(t, manager, entry.Project.ID, managerID), ""); err != nil {
			t.Fatal(err)
		}
	}
	const waiting, checking, ended = "waiting", "checking", "ended"
	poll := func(wantRequests int32, wantStage string, wantDeletions int, wantPaused bool) {
		t.Helper()
		err := d.pollReconnect(ws)
		state, statusErr := d.Status(entry.ID)
		if err != nil || statusErr != nil || state.JoinError != "" || state.ManagerCanReturn {
			t.Fatalf("%+v, %v, %v", state, err, statusErr)
		}
		stage := ended
		if state.JoinChecking {
			stage = checking
		} else if state.WaitingID != "" {
			stage = waiting
		}
		if requests.Load() != wantRequests || stage != wantStage || state.JoinDeletions != wantDeletions || engine.paused(managerID) != wantPaused {
			t.Fatalf("%d requests, %s, %d deletions, paused %t; want %d, %s, %d, %t", requests.Load(), stage, state.JoinDeletions,
				engine.paused(managerID), wantRequests, wantStage, wantDeletions, wantPaused)
		}
		if got := engine.devices(); !slices.Equal(got, []string{self, managerID}) {
			t.Fatalf("devices: %v", got)
		}
		// Home needs to know it too, because nothing else brings this project back.
		list, err := d.Projects()
		invite, listed := state.Sync.Peers[0].NeedsInvite, list.Devices[entry.ID].NeedsInvite
		if want := wantPaused && stage == ended; err != nil || invite != want || listed != want {
			t.Fatalf("asks for an invitation: %t, in the list: %t, %v", invite, listed, err)
		}
	}
	missing := func() { ws.managerMissing = time.Now().Add(-memberReturnDelay) }

	engine.refuse(managerID)
	engine.setFolders(http.StatusOK, 2)
	accept(http.StatusAccepted)
	poll(0, checking, 0, false) // A member that only stopped the project would connect now.
	missing()
	cancelled.Store("/")
	poll(0, ended, 0, false)
	accept(http.StatusAccepted)
	missing()
	cancelled.Store("/join")
	poll(1, ended, 0, true)
	cancelled.Store("")
	// This PC can approve the other one instead, while it manages the project.
	approve := func() {
		t.Helper()
		if err := ws.engine.pair(managerID, "127.0.0.1:22000"); err != nil || engine.paused(managerID) {
			t.Fatal("an approved device stays paused", err)
		}
	}
	approve()
	accept(http.StatusAccepted)
	poll(1, waiting, 0, true)
	poll(2, waiting, 0, true)
	d.CancelReconnect(entry.ID)
	response.Store(http.StatusOK)
	poll(2, ended, 0, true)

	accept(http.StatusAccepted)
	response.Store(http.StatusForbidden)
	err := d.pollReconnect(ws)
	state, statusErr := d.Status(entry.ID)
	if !errors.Is(err, errAdmissionClosed) || statusErr != nil || state.JoinError != err.Error() || !state.Sync.Peers[0].NeedsInvite {
		t.Fatalf("declined request: %+v, %v, %v", state, err, statusErr)
	}

	accept(http.StatusAccepted)
	poll(2, waiting, 0, true)
	response.Store(http.StatusOK)
	poll(3, checking, 2, true)
	approve()
	engine.connect(managerID)
	poll(3, ended, 0, false)

	// The Manager can have a request that it did not answer in time.
	engine.refuse(managerID)
	accept(noAnswer)
	missing()
	if err := d.pollReconnect(ws); err == nil || requests.Load() != 1 || !engine.paused(managerID) {
		t.Fatalf("%d requests, paused %t: %v", requests.Load(), engine.paused(managerID), err)
	}
	d.CancelReconnect(entry.ID)
	approve()
	// It never got one that could not be sent.
	hangsUp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hangsUp.Close()
	go func() {
		for {
			conn, err := hangsUp.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	unreachable, err := parseCode(testInvitation(t, manager, entry.Project.ID, managerID))
	if err != nil {
		t.Fatal(err)
	}
	restarted := unreachable
	unreachable.InvitePort = hangsUp.Addr().(*net.TCPAddr).Port
	restarted.Fingerprint = strings.Repeat("0", len(restarted.Fingerprint))
	for code, end := range map[connectionCode]error{unreachable: errCodeExpired, restarted: errAdmissionClosed} {
		if _, err := d.ReconnectProject(encodeInvitation(t, code), ""); err != nil {
			t.Fatal(err)
		}
		missing()
		err := d.pollReconnect(ws)
		if code == unreachable {
			if err == nil || ws.reconnect == nil || engine.paused(managerID) {
				t.Fatal("gave up a Manager that can come back", err)
			}
			ws.reconnect.code.Expires, ws.reconnect.failures = 0, 29
			err = d.pollReconnect(ws)
		}
		if !errors.Is(err, end) || ws.reconnect != nil || ws.joinError != end.Error() || engine.paused(managerID) {
			t.Fatal("changed a Manager that was not asked", err, ws.joinError)
		}
	}

	engine.refuse(managerID)
	accept(http.StatusAccepted)
	missing()
	poll(1, waiting, 0, true)
	response.Store(http.StatusOK)
	poll(2, checking, 2, true)
	d.ConfirmReconnect(entry.ID, 2)
	engine.setFolders(http.StatusOK, 3)
	poll(2, checking, 3, true)
	d.ConfirmReconnect(entry.ID, 3)
	poll(2, ended, 0, false)

	// The deletions already reached a Manager that is connected.
	scans := engine.scans
	engine.connect(managerID)
	accept(http.StatusOK)
	poll(1, ended, 0, false)
	accept(http.StatusAccepted)
	poll(1, waiting, 0, false)
	response.Store(http.StatusForbidden)
	poll(2, ended, 0, false)
	engine.refuse(managerID)
	accept(http.StatusOK)
	missing()
	connects.Store(true)
	poll(1, ended, 0, false)
	connects.Store(false)
	if engine.scans != scans {
		t.Fatal("checked the files of a connected member")
	}
	// It can still list this PC without a connection.
	engine.refuse(managerID)
	accept(http.StatusOK)
	missing()
	poll(1, checking, 3, true)
	d.ConfirmReconnect(entry.ID, 3)
	poll(1, ended, 0, false)

	// A PC that took over can remove the previous Manager during a request.
	if _, err := d.TakeOverProject(entry.ID); err != nil {
		t.Fatal(err)
	}
	accept(http.StatusAccepted)
	missing()
	poll(1, waiting, 0, true)
	if state, err := d.RevokeGuest(entry.ID, managerID); err != nil || state.WaitingID != "" {
		t.Fatalf("the request outlived the device: %+v, %v", state, err)
	}
	response.Store(http.StatusOK)
	if err := d.pollReconnect(ws); err != nil || !slices.Equal(engine.devices(), []string{self}) {
		t.Fatalf("added a removed device again: %v, %v", engine.devices(), err)
	}
}

// The first request can get lost, for example while the network returns. A
// person can accept the same invitation again.
func TestLostReconnectKeepsInvitation(t *testing.T) {
	d := testDesktop(t)
	self, managerID, nextID := testDeviceID("A"), testDeviceID("B"), testDeviceID("C")
	entry := joinedEntry(t, managerID)
	ws, _ := openMember(t, d, entry, self, managerID)
	var lost, declined atomic.Bool
	next := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/decline":
			declined.Store(true)
		case lost.Load():
			panic(http.ErrAbortHandler)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer next.Close()
	invitation := testInvitation(t, next, entry.Project.ID, nextID)

	lost.Store(true)
	var unreachable unreachableError
	if _, err := d.ReconnectProject(invitation, ""); !errors.As(err, &unreachable) {
		t.Fatalf("a lost request: %v", err)
	}
	time.Sleep(200 * time.Millisecond) // This PC would decline it in the background.
	if state, err := d.Status(entry.ID); err != nil || state.WaitingID != "" || state.JoinError != "" || declined.Load() {
		t.Fatalf("after a lost request: declined %t, %+v, %v", declined.Load(), state, err)
	}
	lost.Store(false)
	if _, err := d.ReconnectProject(invitation, ""); err != nil || ws.reconnect == nil {
		t.Fatalf("accepted the invitation again: %v", err)
	}
	d.CancelReconnect(entry.ID)
	awaitPeerFor(t, 5*time.Second, "the withdrawal", declined.Load)
}

// A Manager that removed this PC still accepts connections for a moment. An
// engine that is busy with a scan does not tell that apart from its return.
func TestReconnectWhileEngineIsBusy(t *testing.T) {
	d := testDesktop(t)
	self, managerID, nextID := testDeviceID("A"), testDeviceID("B"), testDeviceID("C")
	entry := joinedEntry(t, managerID)
	ws, engine := openMember(t, d, entry, self, managerID)
	var requests atomic.Int32
	inviter := httptest.NewTLSServer(earlierVersion(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/join" {
			requests.Add(1)
		}
		_ = json.NewEncoder(w).Encode(entry.Project.ForSharing())
	}))
	defer inviter.Close()
	accept := func(id string) {
		t.Helper()
		engine.stall("")
		engine.refuse(managerID)
		if _, err := d.ReconnectProject(testInvitation(t, inviter, entry.Project.ID, id), ""); err != nil {
			t.Fatal(err)
		}
		engine.stall("db/completion?folder=" + entry.Project.ID + "-manifest")
		ws.managerMissing = time.Now().Add(-memberReturnDelay)
	}

	// The Manager itself invites this PC again. Without a pause it would connect
	// before the deletions are settled. A Manager that is back needs none. The
	// same holds between two Managers.
	for _, manages := range []bool{true, false} {
		ws.active.Manages = manages
		accept(managerID)
		if err := d.pollReconnect(ws); err != nil || requests.Load() != 0 || engine.paused(managerID) {
			t.Fatalf("manages %t: %d requests, paused %t before the engine could tell: %v", manages, requests.Load(), engine.paused(managerID), err)
		}
		d.CancelReconnect(entry.ID)
	}

	// Another Manager does. The request goes on, but this PC does not leave a
	// Manager that can be back.
	accept(nextID)
	if err := d.pollReconnect(ws); err != nil || ws.reconnect == nil || !ws.reconnect.approved || ws.active.HostID != managerID {
		t.Fatalf("request %+v, Manager %s: %v", ws.reconnect, ws.active.HostID, err)
	}
	engine.stall("")
	if err := d.pollReconnect(ws); err != nil || ws.reconnect != nil || ws.active.HostID != nextID {
		t.Fatalf("request %+v, Manager %s: %v", ws.reconnect, ws.active.HostID, err)
	}
}

// The engine can exit while this PC checks the connection. It has to pause the
// Manager before that one gets the request.
func TestReconnectDuringEngineExit(t *testing.T) {
	d := testDesktop(t)
	self, managerID := testDeviceID("A"), testDeviceID("B")
	entry := joinedEntry(t, managerID)
	ws, engine := openMember(t, d, entry, self, managerID)
	var asked atomic.Bool
	manager := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		engine.stop()
		if r.URL.Path == "/join" {
			asked.Store(true)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer manager.Close()
	if _, err := d.ReconnectProject(testInvitation(t, manager, entry.Project.ID, managerID), ""); err != nil {
		t.Fatal(err)
	}
	ws.managerMissing = time.Now().Add(-memberReturnDelay)
	if err := d.pollReconnect(ws); !errors.Is(err, errSyncExited) || asked.Load() {
		t.Fatalf("asked %t: %v", asked.Load(), err)
	}
}

// Two PCs that both manage a project can accept an invitation from each other.
func TestManagersInviteEachOther(t *testing.T) {
	d := testDesktop(t)
	self, otherID := testDeviceID("A"), testDeviceID("B")
	entry := joinedEntry(t, otherID)
	entry.Manages = true
	ws, engine := openMember(t, d, entry, self, otherID)
	t.Cleanup(ws.invite.close)
	engine.setFolders(http.StatusOK, 2)
	var response atomic.Int32
	other := httptest.NewTLSServer(earlierVersion(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(int(response.Load()))
		_ = json.NewEncoder(w).Encode(entry.Project.ForSharing())
	}))
	defer other.Close()
	acceptBoth := func() {
		t.Helper()
		response.Store(http.StatusAccepted)
		if _, err := d.ReconnectProject(testInvitation(t, other, entry.Project.ID, otherID), ""); err != nil {
			t.Fatal(err)
		}
		ws.managerMissing = time.Now().Add(-memberReturnDelay)
		if err := d.pollReconnect(ws); err != nil || !engine.paused(otherID) {
			t.Fatal("the other PC was not paused", err)
		}
		if _, err := createTestCode(t, ws).requestJoin(otherID, "Other PC", 22001); err != nil || ws.invite.pending() == nil {
			t.Fatal("no join request", err)
		}
	}
	refused := func() {
		t.Helper()
		if _, err := d.DecideGuest(entry.ID, otherID, true); !errors.Is(err, errOwnRequestOpen) || !engine.paused(otherID) {
			t.Fatal("connected before the deletions were settled", err)
		}
	}

	acceptBoth()
	refused()
	d.CancelReconnect(entry.ID)
	if _, err := d.DecideGuest(entry.ID, otherID, true); err != nil || engine.paused(otherID) {
		t.Fatal("an approved device stays paused", err)
	}

	acceptBoth()
	response.Store(http.StatusOK)
	if err := d.pollReconnect(ws); err != nil {
		t.Fatal(err)
	}
	refused()
	if state, err := d.DecideGuest(entry.ID, otherID, false); err != nil || state.JoinDeletions != 2 || state.ManagerCanReturn {
		t.Fatalf("the question is gone: %+v, %v", state, err)
	}
}

// The app can close after the engine follows a new Manager and before the
// project names it.
func TestInterruptedManagerChange(t *testing.T) {
	d := testDesktop(t)
	self, managerID, nextID := testDeviceID("A"), testDeviceID("B"), testDeviceID("C")
	entry := joinedEntry(t, managerID)
	ws, engine := openMember(t, d, entry, self, nextID)
	engine.connect(nextID)
	if state, err := d.Status(entry.ID); err != nil || !state.Sync.Peers[0].Manager {
		t.Fatalf("the new Manager was not recognized: %+v, %v", state, err)
	}
	next := httptest.NewTLSServer(earlierVersion(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(entry.Project.ForSharing())
	}))
	defer next.Close()
	if _, err := d.ReconnectProject(testInvitation(t, next, entry.Project.ID, nextID), ""); err != nil {
		t.Fatal(err)
	}
	if err := d.pollReconnect(ws); err != nil || ws.active.HostID != nextID || ws.reconnect != nil {
		t.Fatalf("Manager %s after another invitation, want %s: %v", ws.active.HostID, nextID, err)
	}
}

func TestUnsentDeletions(t *testing.T) {
	d := testDesktop(t)
	self, managerID, nextID, strangerID := testDeviceID("A"), testDeviceID("B"), testDeviceID("C"), testDeviceID("D")
	entry := joinedEntry(t, managerID)
	notes := entry.Project.Folders[0]
	assets := projects.Folder{ID: entry.Project.ID + "-02", Name: "Assets", Path: t.TempDir()}
	entry.Project.Folders = append(entry.Project.Folders, assets)
	ws, engine := openMember(t, d, entry, self, managerID, nextID)
	engine.remembered, engine.folderState = 7, "idle"
	var takeover *pendingReconnect // Nobody invites this PC.
	from := func(id string, files map[string][]listedItem) *pendingReconnect {
		return &pendingReconnect{pendingJoin: pendingJoin{code: connectionCode{DeviceID: id}}, files: files}
	}
	count := func(what string, request *pendingReconnect, lists map[[2]string]int, want int, unchecked ...string) {
		t.Helper()
		engine.mu.Lock()
		engine.lists = lists
		engine.mu.Unlock()
		deletions, err := ws.unsentDeletions(request)
		inFolders := 0
		for _, items := range deletions.Folders {
			inFolders += items
		}
		if err != nil || deletions.Count != want || inFolders != want || !slices.Equal(deletions.Unchecked, unchecked) {
			t.Fatalf("%s: %+v, %v; want %d and %q", what, deletions, err, want, unchecked)
		}
	}
	fromManager := map[[2]string]int{{notes.ID, managerID}: 2, {assets.ID, managerID}: 1}
	count("a list of every folder", takeover, fromManager, 3)
	// The question names only the folders that lose something.
	count("a folder without deletions", takeover, map[[2]string]int{{notes.ID, managerID}: 0, {assets.ID, managerID}: 1}, 1)
	if deletions, err := ws.unsentDeletions(takeover); err != nil || !maps.Equal(deletions.Folders, map[string]int{assets.ID: 1}) {
		t.Fatalf("by folder: %+v, %v", deletions, err)
	}
	// Whoever left earlier does not know the files that came later.
	count("lists of different age", takeover, map[[2]string]int{{notes.ID, managerID}: 2, {notes.ID, nextID}: 0, {assets.ID, managerID}: 0, {assets.ID, nextID}: 4}, 6)
	count("a folder that was located elsewhere", takeover, map[[2]string]int{{notes.ID, managerID}: 2}, 9)
	count("nothing to compare with", takeover, map[[2]string]int{}, 14)

	// An earlier version does not tell which files it has. Only its own list
	// can show that they are no more than those of the previous Manager.
	count("an inviting PC with an old list", from(managerID, nil), fromManager, 3)
	count("an inviting PC without a list", from(strangerID, nil), fromManager, 14)

	moved := t.TempDir() // Syncthing does not follow the link to it.
	testlink.Directory(t, filepath.Join(notes.Path, "moved"), moved)
	if err := os.Mkdir(filepath.Join(assets.Path, "photos"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(notes.Path, "kept.txt"), filepath.Join(moved, "plan.txt"), filepath.Join(assets.Path, "photos", "c.png")} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	engine.index = map[string]string{
		"docs": `{"deleted":true}`, "docs/old.txt": `{"deleted":true}`, "moved/plan.txt": `{"deleted":true}`, "photos/a & b.png": `{"deleted":true}`,
		"build.log": `{"deleted":true,"ignored":true,"invalid":true}`, "coming.txt": `{"name":""}`, "gone everywhere.txt": `{"deleted":true}`,
	}
	theirs := map[string][]listedItem{
		notes.ID: {
			{Name: "build.log"}, {Name: "coming.txt"}, {Name: "docs", Children: []listedItem{{Name: "new.txt"}, {Name: "old.txt"}}},
			{Name: "kept.txt"}, {Name: "moved", Children: []listedItem{{Name: "plan.txt"}}},
		},
		assets.ID: {{Name: "photos", Children: []listedItem{{Name: "a & b.png"}, {Name: "c.png"}}}},
	}
	count("the files of the inviting PC", from(strangerID, theirs), fromManager, 4)
	count("a folder that is unavailable there", from(strangerID, map[string][]listedItem{notes.ID: theirs[notes.ID], assets.ID: nil}), fromManager, 10)
	// A third PC can have files that only the previous Manager passed on.
	nothing := from(strangerID, map[string][]listedItem{assets.ID: {}}) // One folder is empty and the other is not shared there.
	many := map[[2]string]int{{notes.ID, managerID}: 5}
	count("a previous Manager that never connected", nothing, map[[2]string]int{}, 0)
	count("files that did not reach the inviting PC", nothing, fromManager, 3)
	count("more files on the previous Manager", from(strangerID, theirs), many, 6)
	count("an invitation from the previous Manager", from(managerID, theirs), many, 4)
	count("a second Manager from an earlier version", from(managerID, theirs), map[[2]string]int{{notes.ID, nextID}: 6}, 7)
	// The guests of a Manager can have missed deletions that the others know.
	ws.active.Manages = true
	count("a PC that was the Manager", from(strangerID, theirs), many, 4)
	ws.active.Manages = false
	engine.index["coming.txt"] = ""
	if _, err := ws.unsentDeletions(from(strangerID, theirs)); !errors.Is(err, errProjectFolder) {
		t.Fatalf("passed over a file that the engine cannot tell about: %v", err)
	}
	delete(engine.index, "coming.txt")
	ws.active.Manages = true // No previous Manager is asked about.
	engine.pauseFolder(assets.ID, true)
	if deletions, err := ws.unsentDeletions(from(strangerID, theirs)); !errors.Is(err, errProjectFolder) {
		t.Fatalf("passed over a folder that the engine has just stopped: %+v, %v", deletions, err)
	}
	engine.pauseFolder(assets.ID, false)
	ws.active.Manages = false
	engine.remembered = 0
	engine.stall("db/file")
	count("a PC that never deleted anything", from(strangerID, theirs), map[[2]string]int{}, 0)
	engine.stall("")

	// Its drive can be unplugged for good. That must not prevent a takeover,
	// but the files in it have to be known before this PC connects.
	ws.engine.active.unavailable = map[string]string{assets.ID: "the drive is missing"}
	count("an unavailable folder", takeover, fromManager, 2, "Assets")
	for _, check := range []func() error{ws.engine.scanFolders, func() error { _, err := ws.unsentDeletions(from(strangerID, theirs)); return err }} {
		if err := check(); !errors.Is(err, errProjectFolder) {
			t.Fatalf("connects without an unavailable folder: %v", err)
		}
	}
	ws.engine.active.unavailable = nil
	engine.folderState = "scanning"
	count("folders that are still being scanned", takeover, fromManager, 3, notes.Name, "Assets")
	engine.folderState, engine.watchError = "idle", "too many files to watch"
	count("folders that are only scanned every hour", takeover, fromManager, 3, notes.Name, "Assets")
}

// The inviting PC tells which files it has, so that old deletions that every PC
// knows do not lead to a question.
func TestReconnectComparesFiles(t *testing.T) {
	d := testDesktop(t)
	self, managerID, nextID := testDeviceID("A"), testDeviceID("B"), testDeviceID("C")
	entry := joinedEntry(t, managerID)
	folder := entry.Project.Folders[0]
	ws, engine := openMember(t, d, entry, self, managerID)
	engine.remembered, engine.index = 5, map[string]string{"old.txt": `{"deleted":true}`, "again.txt": `{"deleted":true,"version":["AAAAAAA:5"]}`}
	later := func(age time.Duration) { ws.reconnect.listed, ws.reconnect.retry = time.Now().Add(-age), time.Time{} }
	var answer func(w http.ResponseWriter)
	versions := map[string][]string{"again.txt": {"AAAAAAA:5", "CCCCCCC:6"}} // PC C created it again after its deletion.
	ended := false
	asked := 0
	next := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request joinRequest
		_ = json.NewDecoder(r.Body).Decode(&request)
		if names := request.Items[folder.ID]; names != nil && ended {
			http.Error(w, "Code unavailable", http.StatusForbidden)
		} else if names != nil {
			var items []listedItem
			for _, name := range names {
				items = append(items, listedItem{Name: name, Version: versions[name]})
			}
			_ = json.NewEncoder(w).Encode(map[string][]listedItem{folder.ID: items})
		} else if r.URL.Path == "/files" {
			asked++
			answer(w)
		} else {
			_ = json.NewEncoder(w).Encode(entry.Project.ForSharing())
		}
	}))
	defer next.Close()
	accept := func() {
		t.Helper()
		d.CancelReconnect(entry.ID)
		asked = 0
		if _, err := d.ReconnectProject(testInvitation(t, next, entry.Project.ID, nextID), ""); err != nil || asked != 0 {
			t.Fatalf("waited for the files before the window could go on: asked %d times, %v", asked, err)
		}
	}
	poll := func(wantAsked, wantDeletions int, wantError bool) {
		t.Helper()
		err := d.pollReconnect(ws)
		state, statusErr := d.Status(entry.ID)
		if (err != nil) != wantError || statusErr != nil || !state.JoinChecking || (state.JoinError != "") != wantError ||
			state.JoinDeletions != wantDeletions || asked != wantAsked || !slices.Equal(engine.devices(), []string{self, managerID}) {
			t.Fatalf("asked %d times, %+v, %v, %v; want %d, %d deletions, error %t", asked, state, err, statusErr, wantAsked, wantDeletions, wantError)
		}
	}
	list := func(items ...listedItem) func(w http.ResponseWriter) {
		return func(w http.ResponseWriter) { _ = json.NewEncoder(w).Encode(map[string][]listedItem{folder.ID: items}) }
	}

	silent := func(http.ResponseWriter) { panic(http.ErrAbortHandler) }
	answer = silent
	accept()
	poll(1, 0, true)
	answer = list(listedItem{Name: "new.txt"}, listedItem{Name: "old.txt"})
	poll(2, 1, false)

	// A few requests keep the code open while a folder here is unavailable.
	engine.scanStatus = http.StatusInternalServerError
	d.ConfirmReconnect(entry.ID, 1)
	later(19 * time.Minute)
	poll(2, 0, true)
	later(20 * time.Minute)
	poll(3, 0, true)
	engine.scanStatus = http.StatusOK

	// Another PC brings a file there while this one scans its folders or a
	// person thinks about the question.
	engine.index["late.txt"] = `{"deleted":true}`
	answer = list(listedItem{Name: "again.txt"}, listedItem{Name: "late.txt"}, listedItem{Name: "new.txt"}, listedItem{Name: "old.txt"})
	later(time.Minute)
	poll(4, 2, false)
	// The person can be away for hours. The code stays open, and nothing is
	// checked again before the answer.
	scans := engine.scans
	engine.index["later.txt"] = `{"deleted":true}`
	answer = list(listedItem{Name: "again.txt"}, listedItem{Name: "late.txt"}, listedItem{Name: "later.txt"}, listedItem{Name: "new.txt"}, listedItem{Name: "old.txt"})
	later(19 * time.Minute)
	poll(4, 2, false)
	later(20 * time.Minute)
	poll(5, 2, false)
	if engine.scans != scans {
		t.Fatal("scanned the folders although nobody has answered")
	}
	// The other PC can be off by then. The last answers are better than none.
	engine.index["new.txt"] = `{"deleted":true}`
	answer, ended = silent, true
	later(time.Minute)
	d.ConfirmReconnect(entry.ID, 2)
	poll(6, 4, false)
	// They do not tell about a file that was deleted here once more.
	engine.index["again.txt"] = `{"deleted":true,"version":["AAAAAAA:7"]}`
	later(time.Minute)
	d.ConfirmReconnect(entry.ID, 4)
	poll(7, 5, false)
	delete(engine.index, "new.txt")

	answer = func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) }
	accept()
	poll(1, 5, false)

	// Nothing that was deleted here is left there.
	versions["again.txt"] = []string{"AAAAAAA:7", "CCCCCCC:8"}
	answer, ended = list(listedItem{Name: "again.txt"}, listedItem{Name: "new.txt"}), false
	accept()
	if err := d.pollReconnect(ws); err != nil || ws.reconnect != nil || ws.active.HostID != nextID {
		t.Fatalf("request %+v, Manager %s: %v", ws.reconnect, ws.active.HostID, err)
	}
}

// A person can put files back while the question is open, and others can be
// deleted in another folder. The total does not tell.
func TestAnswerCoversTheNamedFolders(t *testing.T) {
	d := testDesktop(t)
	self, managerID := testDeviceID("A"), testDeviceID("B")
	entry := joinedEntry(t, managerID)
	ws, _ := openMember(t, d, entry, self, managerID)
	request := &pendingReconnect{}
	request.approved = true // There is nothing to withdraw at the end.
	ws.reconnect = request
	for _, step := range []struct {
		what     string
		found    map[string]int
		answer   int
		answered bool
	}{
		{"an answer to another number", map[string]int{"docs": 10}, 9, false},
		{"the number that was shown", map[string]int{"docs": 10}, 10, true},
		{"fewer in the same folder", map[string]int{"docs": 6}, 0, true},
		{"fewer, but some in another folder", map[string]int{"docs": 4, "src": 4}, 0, false},
		{"an answer about both", map[string]int{"docs": 4, "src": 4}, 8, true},
		{"nothing any more", map[string]int{}, 0, true},
	} {
		request.deletions, request.deletedIn = 0, step.found
		for _, items := range step.found {
			request.deletions += items
		}
		if step.answer > 0 {
			d.ConfirmReconnect(entry.ID, step.answer)
		}
		if request.needsAnswer() == step.answered {
			t.Fatalf("%s: found %v, accepted %v", step.what, step.found, request.accepted)
		}
	}
}

// The engine only keeps an item for sure if it was created again with the
// knowledge of its deletion.
func TestItemFollowsItsDeletion(t *testing.T) {
	for _, test := range []struct {
		what              string
		version, deletion []string
		want              bool
	}{
		{"the item that was deleted", []string{"AAAAAAA:1700000004"}, []string{"AAAAAAA:1700000005"}, false},
		{"an item from another PC", []string{"BBBBBBB:3"}, []string{"AAAAAAA:5", "BBBBBBB:3"}, false},
		{"created again", []string{"AAAAAAA:1700000005", "CCCCCCC:1700000006"}, []string{"AAAAAAA:1700000005"}, true},
		{"created again by the same PC", []string{"AAAAAAA:6"}, []string{"AAAAAAA:5"}, true},
		{"changed meanwhile", []string{"BBBBBBB:4"}, []string{"AAAAAAA:5", "BBBBBBB:3"}, false},
		{"no version there", nil, []string{"AAAAAAA:5"}, false},
		{"no version here", []string{"AAAAAAA:5"}, nil, false},
		{"an unknown format there", []string{"AAAAAAA=6"}, []string{"AAAAAAA:5"}, false},
		{"an unknown format here", []string{"AAAAAAA:6"}, []string{"AAAAAAA=5"}, false},
		{"overflow there", []string{"AAAAAAA:18446744073709551616"}, []string{"AAAAAAA:5"}, false},
		{"unknown device with zero counter", []string{"BBBBBBB:1"}, []string{"AAAAAAA:0"}, false},
		{"missing device name", []string{":6"}, []string{":5"}, false},
	} {
		if got := includes(test.version, test.deletion); got != test.want {
			t.Errorf("%s: %t, want %t", test.what, got, test.want)
		}
	}
}

// Only a PC that the Manager approved learns which files the project has.
func TestApprovedPCListsFiles(t *testing.T) {
	d := testDesktop(t)
	guest, _, first := createCertificate()
	stranger, _, second := createCertificate()
	if err := errors.Join(first, second); err != nil {
		t.Fatal(err)
	}
	self, guestID := testDeviceID("A"), activityDeviceID(guest.Certificate[0])
	entry := joinedEntry(t, self)
	entry.ID, entry.Role, entry.HostID = entry.Project.ID, "host", ""
	notes, empty := entry.Project.Folders[0].ID, entry.Project.ID+"-02"
	want := make(map[string][]listedItem)
	// Additions on disconnected PCs can exceed the limit together.
	for i := 2; i <= projects.MaxFolders+1; i++ {
		id := fmt.Sprintf("%s-%02d", entry.Project.ID, i)
		entry.Project.Folders = append(entry.Project.Folders, projects.Folder{ID: id, Name: "Folder " + id, Path: t.TempDir()})
		want[id] = nil // The drive is unplugged.
	}
	want[notes] = []listedItem{{Name: "docs", Children: []listedItem{{Name: "old.txt"}}}, {Name: "a.txt"}}
	want[empty] = []listedItem{}
	ws, engine := openMember(t, d, entry, self)
	t.Cleanup(ws.invite.close)
	engine.files = map[string]string{
		notes: `[{"name":"docs","size":128,"type":"FILE_INFO_TYPE_DIRECTORY","children":[{"name":"old.txt","size":3}]},{"name":"a.txt"}]`, empty: "[]",
	}
	code := createTestCode(t, ws)
	list := func(identity tls.Certificate, want map[string][]listedItem) {
		t.Helper()
		if files, err := code.requestFiles(identity, nil); err != nil || !reflect.DeepEqual(files, want) {
			t.Fatalf("files %+v, %v; want %+v", files, err, want)
		}
	}
	list(guest, nil)
	if _, err := code.requestJoin(guestID, "Laptop", 22001); err != nil {
		t.Fatal(err)
	}
	list(guest, nil)
	if _, err := d.DecideGuest(entry.ID, guestID, true); err != nil {
		t.Fatal(err)
	}
	// The code and the ID of the approved device are not enough.
	list(stranger, nil)
	response, err := code.postAdmission("files", joinRequest{Token: code.Token, DeviceID: guestID})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatal("told a PC without a certificate:", response.Status)
	}
	// Earlier versions refuse a project with more folders than the limit.
	if project, err := code.requestJoin(guestID, "Laptop", 22001); err != nil || project == nil || len(project.Folders) != projects.MaxFolders {
		t.Fatalf("the approved PC got %+v, %v", project, err)
	}
	ws.invite.expireCode(code)
	list(guest, want)
	ws.invite.prune()
	ws.updateInvitation(ws.active.Project) // The project can change while a code is open.
	list(guest, want)                      // The PC asks again before it connects.

	engine.index = map[string]string{
		"docs/old & new.txt": `{"version":["AAAAAAA:2","BBBBBBB:1"]}`, "a.txt": `{"version":["AAAAAAA:3"]}`,
		"changed twice.txt": `{"version":["CCCCCCC:3"]}`, "ignored.txt": `{"deleted":true,"ignored":true,"invalid":true,"version":["CCCCCCC:3"]}`,
	}
	items := map[string][]string{notes: {"docs/old & new.txt", "changed twice.txt", "ignored.txt", "gone meanwhile.txt", "a.txt"}}
	if files, err := code.requestFiles(stranger, items); err != nil || files != nil {
		t.Fatalf("told an unknown PC %+v, %v", files, err)
	}
	// Those that a conflicting version replaces and those after an error still
	// count as deleted.
	known := []listedItem{{Name: "docs/old & new.txt", Version: []string{"AAAAAAA:2", "BBBBBBB:1"}}, {Name: "changed twice.txt"}, {Name: "ignored.txt"}}
	if files, err := code.requestFiles(guest, items); err != nil || !reflect.DeepEqual(files[notes], known) {
		t.Fatalf("versions %+v, %v; want %+v", files[notes], err, known)
	}
}

// Two Managers can each admit the PC. Older versions kept both registrations.
func TestProjectJoinedTwice(t *testing.T) {
	d := testDesktop(t)
	self, managerID, nextID, otherID := testDeviceID("A"), testDeviceID("B"), testDeviceID("C"), testDeviceID("D")
	entry := joinedEntry(t, managerID)
	second := entry
	second.LocalName, second.HostID = "Team (2)", nextID
	second.ID = guestEntryID(connectionCode{ProjectID: entry.Project.ID, DeviceID: nextID})
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	second.Project.Folders = []projects.Folder{entry.Project.Folders[0]}
	second.Project.Folders[0].Path = folder
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	ws, engine := openMember(t, d, second, self, nextID)
	engine.connect(nextID)
	manager := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(entry.Project.ForSharing())
	}))
	defer manager.Close()
	for inviter, want := range map[string]string{managerID: entry.ID, nextID: second.ID, otherID: second.ID} {
		code, err := parseCode(testInvitation(t, manager, entry.Project.ID, inviter))
		if err != nil {
			t.Fatal(err)
		}
		if found, err := d.joinedProject(code); err != nil || found.ID != want {
			t.Fatalf("invitation from %s is for %+v, want %s: %v", inviter, found, want, err)
		}
	}

	// The second Manager approves a request that was sent before the first one
	// admitted this PC.
	if err := d.registry().Remove(second.ID); err != nil {
		t.Fatal(err)
	}
	code, err := parseCode(testInvitation(t, manager, entry.Project.ID, nextID))
	if err != nil {
		t.Fatal(err)
	}
	ws.active, ws.waiting = nil, &pendingJoin{code: code, deviceID: self, name: "Test PC", spaceID: projects.DefaultSpaceID}
	d.refreshSession(second.ID, ws)
	if state, err := d.Status(second.ID); err != nil || state.Sync.Error != errProjectOnThisPC.Error() || state.WaitingID != "" {
		t.Fatalf("second admission: %+v, %v", state, err)
	}
	if entries, err := d.registry().Projects(); err != nil || len(entries) != 1 || entries[0].ID != entry.ID {
		t.Fatalf("registered the project twice: %+v, %v", entries, err)
	}
}

// A member that stopped the project or lost its connection can accept another
// invitation. It was approved before.
func TestInvitationAdmitsConnectedMember(t *testing.T) {
	d := testDesktop(t)
	self, memberID := testDeviceID("A"), testDeviceID("B")
	entry := joinedEntry(t, self)
	entry.ID, entry.Role, entry.HostID = entry.Project.ID, "host", ""
	ws, engine := openMember(t, d, entry, self, memberID)
	result, err := ws.CreateCode("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.invite.close()
	code, err := parseCode(result.Code)
	if err != nil {
		t.Fatal(err)
	}
	if state, err := d.Status(entry.ID); err != nil || state.Code == nil || *state.Code != result {
		t.Fatalf("open code %+v, %v; issued code %+v", state.Code, err, result)
	}
	request := func(wantAdmitted bool) {
		t.Helper()
		project, err := code.requestJoin(memberID, "Member PC", 22001)
		if err != nil || (project != nil) != wantAdmitted || (ws.invite.pending() == nil) != wantAdmitted {
			t.Fatalf("admitted %+v, pending %+v, %v; want %v", project, ws.invite.pending(), err, wantAdmitted)
		}
		if state, err := d.Status(entry.ID); err != nil || state.Code != nil {
			t.Fatalf("offers a code that a PC has used: %+v, %v", state.Code, err)
		}
	}
	request(false)
	engine.refuse(memberID)
	request(false)
	engine.connect(memberID)
	engine.address = "192.0.2.1:22001" // Another PC sent the request.
	request(false)
	engine.address = "127.0.0.1:22001"
	engine.stall("db/completion") // A busy engine cannot tell whether the PC still takes part.
	request(false)
	engine.stall("")
	request(true)
}

func TestReturningPCStartsCleanRegistration(t *testing.T) {
	d := testDesktop(t)
	self, managerID, formerID := testDeviceID("A"), testDeviceID("B"), testDeviceID("C")
	entry := joinedEntry(t, managerID)
	ws, engine := openMember(t, d, entry, self, formerID, managerID)
	projectID := entry.Project.ID
	leftover := func(role, id, folderProject string, created time.Time) string {
		t.Helper()
		profile := projectProfilePath(d.root, role, id)
		writer, err := manifest.WriterID(filepath.Join(profile, "manifest"))
		if err != nil {
			t.Fatal(err)
		}
		config := `<configuration><folder id="` + folderProject + `-manifest" path="manifest"></folder></configuration>`
		if err := os.WriteFile(filepath.Join(profile, "config.xml"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(profile, "task-writer.json"), created, created); err != nil {
			t.Fatal(err)
		}
		return writer
	}
	now := time.Now()
	leftover("guest", projectID+"-older", projectID, now.Add(-2*time.Hour))
	previous := leftover("host", projectID, projectID, now.Add(-time.Hour))
	other := strings.Repeat("f", 32)
	leftover("host", other, other, now)

	for range 2 {
		if err := ws.engine.beginRegistration(managerID); err != nil {
			t.Fatal(err)
		}
		if got := engine.devices(); !slices.Equal(got, []string{self, managerID}) {
			t.Fatalf("devices left from an earlier registration: %v", got)
		}
		writer, err := manifest.LocalWriterID(d.projectManifestDir(entry))
		if err != nil || writer != previous {
			t.Fatalf("task identity %q, want %q: %v", writer, previous, err)
		}
	}
}

// Three PCs share a project. Its Manager disconnects it, one guest takes over,
// the other guest continues with its own copy and the former Manager returns.
func TestProjectContinuesAfterManagerLeaves(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING")
	}
	former, manager, guest := testDesktop(t), testDesktop(t), testDesktop(t)
	wait := func(description string, check func() bool) {
		t.Helper()
		// The engine pauses for a minute after another program has held a file.
		for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(150 * time.Millisecond) {
			if check() {
				return
			}
		}
		t.Fatalf("timed out waiting for %s", description)
	}
	write := func(folder, name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(folder, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	contents := func(folder string) map[string]string {
		t.Helper()
		files := map[string]string{}
		paths, err := filepath.Glob(filepath.Join(folder, "*.txt"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			data, _ := atomicfile.ReadRegular(path, 1<<20) // It lets the engine replace the file meanwhile.
			files[filepath.Base(path)] = string(data)
		}
		return files
	}
	status := func(d *Desktop, id string) DesktopState {
		t.Helper()
		state, err := d.Status(id)
		if err != nil || state.Entry == nil {
			t.Fatalf("project status: %+v, %v", state, err)
		}
		return state
	}
	connected := func(d *Desktop, id string) int {
		return len(slices.DeleteFunc(status(d, id).Sync.Peers, func(peer Peer) bool { return !peer.Connected }))
	}
	invite := func(host *Desktop, id string) string {
		t.Helper()
		result, err := host.CreateCode(id, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		return result.Code
	}
	approve := func(host *Desktop, id string, member *Desktop, memberID string) {
		t.Helper()
		waiting, err := member.Status(memberID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := host.DecideGuest(id, waiting.WaitingID, true); err != nil {
			t.Fatal(err)
		}
	}
	admitted := func(member *Desktop, memberID string) DesktopState {
		t.Helper()
		state := status(member, memberID)
		if state.WaitingID != "" || state.JoinError != "" || state.Sync.Error != "" {
			t.Fatalf("admission did not finish: %+v", state)
		}
		return state
	}
	join := func(host *Desktop, id string, member *Desktop) (string, DesktopState) {
		t.Helper()
		memberID, err := member.JoinInSpace(projects.DefaultSpaceID, invite(host, id), binary)
		if err != nil {
			t.Fatal(err)
		}
		approve(host, id, member, memberID)
		member.refreshSession(memberID, member.lookup(memberID))
		awaitPorts(t, member)
		return memberID, admitted(member, memberID)
	}

	source := t.TempDir()
	for name, text := range map[string]string{"plan.txt": "first plan", "shared.txt": "draft", "old.txt": "old"} {
		write(source, name, text)
	}
	created, err := createTestProject(former, "Team", []string{source}, binary)
	if err != nil {
		t.Fatal(err)
	}
	projectID := created.Entry.Project.ID
	awaitPorts(t, former)
	writer, err := manifest.WriterID(former.projectManifestDir(*created.Entry))
	if err != nil {
		t.Fatal(err)
	}
	managerID, joined := join(former, projectID, manager)
	managerDevice, managerFolder := joined.Sync.DeviceID, joined.Entry.Project.Folders[0].Path
	guestID, joined := join(former, projectID, guest)
	guestDevice, guestFolder := joined.Sync.DeviceID, joined.Entry.Project.Folders[0].Path
	original := contents(source)
	wait("the first files", func() bool {
		return reflect.DeepEqual(contents(managerFolder), original) && reflect.DeepEqual(contents(guestFolder), original)
	})
	if _, err := manager.TakeOverProject(managerID); !errors.Is(err, errManagerConnected) {
		t.Fatalf("took over from a connected Manager: %v", err)
	}

	if err := former.RemoveProject(projectID); err != nil {
		t.Fatal(err)
	}
	wait("both guests to lose their Manager", func() bool { return connected(manager, managerID)+connected(guest, guestID) == 0 })
	write(managerFolder, "plan.txt", "second plan")
	write(managerFolder, "shared.txt", "edited by the next Manager")
	write(guestFolder, "shared.txt", "edited by the guest")
	write(guestFolder, "guest.txt", "added while apart")
	if err := os.Remove(filepath.Join(guestFolder, "old.txt")); err != nil {
		t.Fatal(err)
	}

	state, err := manager.TakeOverProject(managerID)
	if err != nil || state.Sync.DeviceID != managerDevice || state.Entry.Project.Folders[0].Path != managerFolder {
		t.Fatalf("takeover: %+v, %v", state, err)
	}
	code := invite(manager, managerID)
	if _, err := guest.JoinInSpace(projects.DefaultSpaceID, code, binary); !errors.Is(err, errProjectOnThisPC) {
		t.Fatalf("joined the project twice: %v", err)
	}
	if _, err := guest.ReconnectProject(code, binary); err != nil {
		t.Fatal(err)
	}
	approve(manager, managerID, guest, guestID)
	go guest.monitor()
	confirmDeletion := func(name string) {
		t.Helper()
		wait("a question about the deleted file", func() bool { return status(guest, guestID).JoinDeletions == 1 })
		if contents(managerFolder)[name] == "" {
			t.Fatalf("%s was deleted without asking", name)
		}
		guest.ConfirmReconnect(guestID, 1)
	}
	reconnected := func() {
		t.Helper()
		wait("the approval", func() bool { return status(guest, guestID).WaitingID == "" })
	}
	confirmDeletion("old.txt")
	reconnected()
	state = admitted(guest, guestID)
	if state.Sync.DeviceID != guestDevice || state.Entry.Project.Folders[0].Path != guestFolder || state.Entry.HostID != managerDevice ||
		len(state.Sync.Peers) != 1 || state.Sync.Peers[0].ID != managerDevice {
		t.Fatalf("the guest did not keep its copy: %+v", state)
	}
	merged := func(folder string) bool {
		files := contents(folder)
		var versions []string
		for name, text := range files {
			if strings.HasPrefix(name, "shared") {
				versions = append(versions, text)
			}
		}
		slices.Sort(versions)
		_, deleted := files["old.txt"]
		return files["plan.txt"] == "second plan" && files["guest.txt"] == "added while apart" && !deleted &&
			slices.Equal(versions, []string{"edited by the guest", "edited by the next Manager"})
	}
	wait("changes made while apart", func() bool { return merged(managerFolder) && merged(guestFolder) })

	formerID, state := join(manager, managerID, former)
	if state.Entry.Role != "guest" || state.Entry.Project.Folders[0].Path == source {
		t.Fatalf("the former Manager did not return with a new copy: %+v", state.Entry)
	}
	if returned, err := manifest.LocalWriterID(former.projectManifestDir(*state.Entry)); err != nil || returned != writer {
		t.Fatalf("the former Manager lost its task identity: %q, %v", returned, err)
	}
	formerFolder := state.Entry.Project.Folders[0].Path
	wait("the project on the former Manager", func() bool { return merged(formerFolder) })
	write(formerFolder, "returned.txt", "back")
	wait("an edit from the former Manager", func() bool { return contents(guestFolder)["returned.txt"] == "back" })
	if got := contents(source); !reflect.DeepEqual(got, original) {
		t.Fatalf("the former Manager's original folder changed: %v", got)
	}

	manager.StopProject(managerID)
	if _, err := manager.OpenProject(managerID, binary); err != nil {
		t.Fatal(err)
	}
	code = invite(manager, managerID)
	wait("both guests to find the new Manager again", func() bool { return connected(guest, guestID) == 1 && connected(former, formerID) == 1 })
	// A member does not need another approval.
	if _, err := guest.ReconnectProject(code, binary); err != nil {
		t.Fatal(err)
	}
	reconnected()

	// The Manager removes the guest and changes its mind.
	if _, err := manager.RevokeGuest(managerID, guestDevice); err != nil {
		t.Fatal(err)
	}
	wait("the guest to lose its Manager", func() bool { return connected(guest, guestID) == 0 })
	if err := os.Remove(filepath.Join(guestFolder, "guest.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := guest.ReconnectProject(invite(manager, managerID), binary); err != nil {
		t.Fatal(err)
	}
	wait("the request", func() bool { return status(manager, managerID).Pending != nil })
	approve(manager, managerID, guest, guestID)
	confirmDeletion("guest.txt")
	reconnected()
	wait("the confirmed deletion", func() bool { return contents(managerFolder)["guest.txt"] == "" })
}
