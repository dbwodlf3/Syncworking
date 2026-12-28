package desktop

import (
	"cmp"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// agentCheckSync lets an agent tell whether a change has reached the other PCs
// and who saved a file.
func (d *Desktop) agentCheckSync(w http.ResponseWriter, r *http.Request) {
	ws, ok := d.taskWorkspace(w, r)
	if !ok {
		return
	}
	var in agentapi.CheckSync
	ok = decodeAgentBody(w, r, manifest.MaxRecordBytes, &in) && len(in.Paths) <= 20
	var files []string
	for _, path := range in.Paths {
		file, valid := ws.localPath(path)
		ok = ok && valid
		files = append(files, file)
	}
	if !ok {
		writeAgentError(w, http.StatusBadRequest, "invalid_sync_paths")
		return
	}
	result, err := d.folderSync(ws, files)
	if err != nil {
		writeAgentError(w, http.StatusServiceUnavailable, "sync_state_unavailable")
		return
	}
	for i := range result.Files {
		result.Files[i].Path = filepath.ToSlash(in.Paths[i])
	}
	// A subdirectory client must not see a sibling's paths. Reuse the
	// published snapshot even if the project's sync engine is stopped.
	if len(files) == 0 && ws.relative == "." {
		registered, _ := ws.entry.Project.FolderByID(ws.folder.ID)
		snapshot, _ := d.conflictSnapshot(ws.entry.ID)
		result.ScanStats = snapshot.StatsForFolder(registered, ws.folder.Path)
	}
	writeAgentJSON(w, http.StatusOK, result)
}

func (d *Desktop) folderSync(ws *taskWorkspace, files []string) (agentapi.FolderSync, error) {
	result := agentapi.FolderSync{State: "stopped", OtherPCs: []agentapi.PeerSync{}}
	engine := d.projectEngine(ws.entry.ID)
	if engine == nil {
		return result, nil
	}
	engine.mu.Lock()
	session := engine.active
	if session == nil || session.projectID != ws.entry.Project.ID || session.exited() {
		engine.mu.Unlock()
		return result, nil
	}
	status, err := session.status()
	engine.mu.Unlock() // The window waits for it, and the files can take a while.
	if err != nil {
		return result, err
	}
	for _, folder := range status.Folders {
		if folder.ID == ws.folder.ID {
			result.State, result.Remaining = folder.State, folder.Remaining
			if problem := cmp.Or(folder.Error, folder.Warning); problem != "" {
				result.Problem = agentMessage(errors.New(problem))
			}
		}
	}
	names := map[string]string{shortDeviceID(status.DeviceID): d.activityDeviceName()}
	for _, peer := range status.Peers {
		name := cmp.Or(peer.DisplayName, peer.Name)
		names[shortDeviceID(peer.ID)] = name
		if peer.paused {
			continue
		}
		state := agentapi.PeerSync{Device: name, Connected: peer.Connected}
		var missing struct{ NeedItems, NeedDeletes int }
		query := url.Values{"folder": {ws.folder.ID}, "device": {peer.ID}}
		if err := session.api(http.MethodGet, "db/completion?"+query.Encode(), nil, &missing); err == nil {
			remaining := missing.NeedItems + missing.NeedDeletes
			state.Remaining = &remaining
		}
		result.OtherPCs = append(result.OtherPCs, state)
	}
	if len(files) == 0 {
		return result, nil
	}
	root, err := os.OpenRoot(ws.folder.Path)
	if err != nil {
		return result, err
	}
	defer root.Close()
	rules, _, err := atomicfile.ReadRegularAt(root, ".stignore", 4<<20)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return result, err
	}
	for _, file := range files {
		state, err := session.fileSync(ws.folder.ID, root, spelling(root, file), string(rules), names)
		if err != nil {
			return result, err
		}
		result.Files = append(result.Files, state)
	}
	return result, nil
}

// spelling returns the name of a file as it is on disk. The engine's index tells
// capital letters apart, while Windows and macOS usually do not.
func spelling(root *os.Root, file string) string {
	// The opened folder refuses a link that leaves it, perhaps to another server.
	if _, err := root.Stat(file); err != nil {
		return file
	}
	if physical, err := realpath.ResolveKeepingDrive(filepath.Join(root.Name(), file)); err == nil {
		if relative, err := filepath.Rel(root.Name(), physical); err == nil && filepath.IsLocal(relative) {
			return relative
		}
	}
	return file
}

// indexedVersion is a version of a file in the engine's index.
type indexedVersion struct {
	indexedLocalFile
	Version []string
}

// indexedVersions are the latest version of a file and the one of this PC.
type indexedVersions struct{ Global, Local indexedVersion }

// awaited tells whether this PC has yet to get the latest version. Nothing comes
// of one that the other PCs ignore. If a file was deleted that this PC never had,
// its own index does not say so.
func (index indexedVersions) awaited() bool {
	if index.Global.Invalid || index.Global.Deleted && index.Local.Name == "" {
		return false
	}
	return !slices.Equal(index.Local.Version, index.Global.Version)
}

func (session *syncSession) fileSync(folderID string, root *os.Root, file, rules string, names map[string]string) (agentapi.FileSync, error) {
	var state agentapi.FileSync
	info, err := root.Lstat(file)
	exists := err == nil
	name := filepath.ToSlash(file)
	rule := projects.ExcludingRule(rules, name)
	switch {
	case neverShared(file):
		parts := strings.Split(name, "/")
		state.State, state.Reason = "not_shared", "Syncworking never shares "+parts[slices.IndexFunc(parts, projects.IsPrivateName)]+"."
		return state, nil
	case rule != "":
		state.State, state.Reason = "not_shared", "The rule "+rule+" in .stignore keeps it on this PC."
		return state, nil
	case exists && info.IsDir():
		state.State = "directory"
		return state, nil
	}
	var index struct {
		indexedVersions
		Availability []struct {
			ID            string
			FromTemporary bool
		}
	}
	err = session.api(http.MethodGet, "db/file?"+url.Values{"folder": {folderID}, "file": {name}}.Encode(), nil, &index)
	var unanswered engineError
	switch {
	case errors.As(err, &unanswered):
		return state, err
	case err != nil && exists:
		state.State = "unread"
		return state, nil
	case err != nil || index.Local.Name == "" && index.Global.Invalid && !exists:
		state.State = "unknown"
		return state, nil
	case index.Local.Ignored:
		state.State, state.Reason = "not_shared", "A rule in .stignore keeps it on this PC."
		return state, nil
	case index.awaited():
		state.State = "arriving"
	case index.Global.Deleted && !exists:
		state.State = "deleted"
	case index.Global.Deleted || !exists || changedSince(root, file, info, index.Local):
		state.State = "unread" // What the index knows is about an earlier version.
		return state, nil
	default:
		state.State = "shared"
	}
	state.SavedBy, state.SavedAt, state.On = names[index.Global.ModifiedBy], index.Global.Modified.UTC(), []string{}
	if state.SavedBy == "" {
		state.SavedBy = deviceNameByShortID(session.manifestDir, index.Global.ModifiedBy)
	}
	for _, peer := range index.Availability {
		if !peer.FromTemporary {
			state.On = append(state.On, names[shortDeviceID(peer.ID)])
		}
	}
	return state, nil
}

// changedSince tells whether a file differs from the version in the index. File
// systems store times with different precision, so a close one needs a look at
// the content.
func changedSince(root *os.Root, file string, info fs.FileInfo, known indexedVersion) bool {
	apart := info.ModTime().Sub(known.Modified).Abs()
	if info.Size() != known.Size || apart >= 2*time.Second {
		return true
	}
	if apart == 0 {
		return false
	}
	data, err := activityBytes(root.Name(), file)
	return err == nil && !matchesActivityHash(data, hex.EncodeToString(known.BlocksHash))
}

// shortDeviceID returns the part of a device ID with which the engine marks the
// versions of a file.
func shortDeviceID(id string) string {
	short, _, _ := strings.Cut(id, "-")
	return short
}

// projectEngine returns nil while the project is not open.
func (d *Desktop) projectEngine(id string) *syncEngine {
	app := d.supervisedGuest
	if app == nil {
		app = d.lookup(id)
	}
	if app == nil {
		return nil
	}
	return app.engine
}
