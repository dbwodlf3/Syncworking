package desktop

import (
	"cmp"
	"errors"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const healthInterval = 10 * time.Second

// checkHealth handles what the engine cannot settle by itself: folders that
// disappear or return, and paired PCs that move to another address. Reading
// folder states is costly for the engine, so this runs less often than refresh.
func (ws *App) checkHealth() error {
	if time.Since(ws.healthChecked) < healthInterval {
		return nil
	}
	defer func() { ws.healthChecked = time.Now() }()
	err := ws.followFolders()
	state, stateErr := ws.state()
	if stateErr = errors.Join(stateErr, state.exited()); stateErr != nil {
		return errors.Join(err, stateErr)
	}
	if ws.folderLook == nil { // Otherwise a drive does not answer, and this would wait for it.
		err = errors.Join(err, ws.engine.checkFolders(state.Sync.Folders))
	}
	return errors.Join(err, ws.engine.followPeers(state.Sync.Peers))
}

// followFolders pauses a folder whose directory disappeared or was replaced, and
// resumes it once the directory can be used again.
func (ws *App) followFolders() error {
	if ws.active == nil || !ws.foldersChanged() {
		return nil
	}
	release, err := ws.store.LockFolderChanges()
	if err != nil {
		return err
	}
	defer release()
	// The path can lead to another project's folder now. Each would get the files
	// of the other one, so such a project does not open either. Without the
	// identities, no folder is familiar.
	identities, _ := readFolderIdentities(projectProfilePath(ws.engine.root, ws.active.Role, ws.active.ID))
	folders, places := reachable(ws.active.Project.Folders)
	if identities.familiar(folders) {
		folders = ws.engine.returned(folders) // Another project can have got their directories.
	}
	if len(folders) > 0 {
		if err := ws.store.CheckFolderOwnership(ws.active.ID, folders); err != nil {
			ws.stopLocked()
			return err
		}
	}
	return ws.engine.configureFolders(ws.active.Project, places, false)
}

// returned keeps the folders that the engine still has paused, for example
// because their directories were away.
func (engine *syncEngine) returned(folders []projects.Folder) []projects.Folder {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return slices.DeleteFunc(folders, func(folder projects.Folder) bool {
		return engine.active == nil || engine.active.unavailable[folder.ID] == ""
	})
}

// folderLook compares the directories of a session's folders with what the
// engine was told about them.
type folderLook struct {
	session *syncSession
	done    chan struct{}
	changed bool // Valid once done is closed.
}

// A look at local directories takes a few milliseconds.
var folderLookWait = 500 * time.Millisecond

// Windows can wait many seconds for a drive that is away. Such a look goes on
// without the locks of the session, and its result counts at the next check.
func (ws *App) foldersChanged() bool {
	if ws.folderLook == nil || !ws.engine.runs(ws.folderLook.session) {
		ws.folderLook = ws.engine.lookAtFolders(ws.active.Project)
	}
	if ws.folderLook == nil {
		return false
	}
	select {
	case <-ws.folderLook.done:
		changed := ws.folderLook.changed
		ws.folderLook = nil
		return changed
	case <-time.After(folderLookWait):
		return false
	}
}

func (engine *syncEngine) runs(session *syncSession) bool {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return engine.active == session
}

func (engine *syncEngine) lookAtFolders(registered projects.Project) *folderLook {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil {
		return nil
	}
	look := &folderLook{session: session, done: make(chan struct{})}
	folders, unavailable := slices.Clone(session.project.Folders), maps.Clone(session.unavailable)
	registered.Folders = slices.Clone(registered.Folders)
	root, profile := engine.root, filepath.Dir(session.manifestDir)
	go func() {
		defer close(look.done)
		identities, err := readFolderIdentities(profile)
		if err != nil {
			log.Printf("reading the identities of project folders: %v", err)
			return
		}
		look.changed = slices.ContainsFunc(folders, func(folder projects.Folder) bool {
			// The engine remembers the resolved directory. The registered
			// link can move while that directory remains accessible.
			chosen, ok := registered.FolderByID(folder.ID)
			if !ok {
				return true
			}
			reason := unavailable[folder.ID]
			path, _, err := identities.locate(chosen, root, nil)
			if err != nil {
				return reason != err.Error()
			}
			if reason != "" {
				// This background look has no folder ownership lock. Only
				// configureFolders may write rules after checking the owner.
				_, err := atomicfile.ReadRegular(filepath.Join(path, ".stignore"), 4<<20)
				return err == nil || errors.Is(err, os.ErrNotExist)
			}
			return path != folder.Path // It was moved, and a link in its place leads there.
		})
	}()
	return look
}

// checkFolders has the engine look again at a folder that failed. Its own next
// scan can be an hour away.
func (engine *syncEngine) checkFolders(folders []FolderStatus) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil {
		return nil
	}
	for _, status := range folders {
		folder, shared := session.project.FolderByID(status.ID)
		if !status.stopped() || !shared || session.unavailable[folder.ID] != "" || session.replaced(folder) {
			continue
		}
		if err := session.request(pollLimit, http.MethodPost, "db/scan?"+url.Values{"folder": {folder.ID}}.Encode(), nil, nil); err != nil {
			log.Printf("checking folder %s again: %v", folder.ID, err)
		}
	}
	return nil
}

// followPeers updates the address of a paired PC that moved on the LAN. Its
// signed announcement names the new address, and the engine still verifies the
// device's certificate on every connection.
func (engine *syncEngine) followPeers(peers []Peer) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil || session.nearby == nil {
		return nil
	}
	for _, peer := range peers {
		if peer.Connected || peer.NearbyID == "" {
			continue
		}
		current := session.nearby.address(peer.NearbyID, time.Now())
		host, port, err := net.SplitHostPort(strings.TrimPrefix(peer.Address, "tcp://"))
		if err != nil || current == "" || current == host {
			continue
		}
		address := map[string][]string{"addresses": {"tcp://" + net.JoinHostPort(current, port)}}
		if err := session.api(http.MethodPatch, "config/devices/"+peer.ID, address, nil); err != nil {
			return err
		}
	}
	return nil
}

// sessionSummary is what the project list shows of a session.
type sessionSummary struct {
	state    string
	reason   string
	halted   string // See DesktopState.halted.
	running  bool
	devices  DeviceCount
	requests []Request
	waiting  bool
	joining  Join
}

// summary never waits for a session that is starting or stopping, which can
// take many seconds. It then returns what the session last published.
func (ws *App) summary() sessionSummary {
	if ws.mu.TryLock() {
		defer ws.mu.Unlock()
		ws.publish()
	}
	if last := ws.published.Load(); last != nil {
		return *last
	}
	return sessionSummary{}
}

// publish is called with the session locked.
func (ws *App) publish() {
	var current sessionSummary
	if ws.active != nil {
		current = ws.summarized
		current.state = cmp.Or(current.state, stateStarting) // Until somebody reads the state.
		current.running = true
		current.requests = ws.requests()
	}
	if ws.active == nil && ws.waiting != nil {
		current.state, current.waiting, current.joining = stateWaiting, true, ws.joining
	}
	ws.published.Store(&current)
}

// markStarting lets the page show a start while the session itself is locked.
func (d *Desktop) markStarting(id string) (done func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.starting == nil {
		d.starting = make(map[string]int)
	}
	d.starting[id]++
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.starting[id]--; d.starting[id] == 0 {
			delete(d.starting, id)
		}
	}
}

func (d *Desktop) isStarting(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.starting[id] > 0
}
