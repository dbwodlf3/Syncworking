package desktop

import (
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

//go:embed legacy_stignore.txt
var legacyIgnoreTemplate string

const (
	credentialRulesMarker = "// Package credentials, container profiles and local overrides."
	anyCaseRulesMarker    = "// The same rules for names in any case."
	projectRulesMarker    = "// Add project rules here, before the optional defaults below."
)

// ignoreTemplateFor makes the protected rules match names in any case. Syncthing
// already ignores case where the system does, on Windows and macOS. The plain
// rules stay in front, because releases up to 1.0.13 refuse a folder without them.
func ignoreTemplateFor(system, template string) string {
	if system == "windows" || system == "darwin" {
		return template
	}
	protected, rest, _ := strings.Cut(strings.ReplaceAll(template, "\r\n", "\n"), projectRulesMarker)
	protected = strings.TrimRight(protected, "\n") + "\n\n"
	anyCase := anyCaseRulesMarker + "\n"
	for line := range strings.Lines(protected) {
		if line != "\n" && !strings.HasPrefix(line, "//") {
			anyCase += "(?i)" + line
		}
	}
	return protected + anyCase + "\n" + projectRulesMarker + rest
}

func prepareIgnores(folder, ignoreTemplate string) error {
	file := filepath.Join(folder, ".stignore")
	data, err := atomicfile.ReadRegular(file, 4<<20)
	if os.IsNotExist(err) {
		if err := atomicfile.Create(file, []byte(ignoreTemplate)); !os.IsExist(err) {
			return err
		}
		data, err = atomicfile.ReadRegular(file, 4<<20)
	}
	if err != nil {
		return fmt.Errorf(".stignore: %w", err)
	}
	existing, bom := strings.CutPrefix(string(data), "\uFEFF")
	template := strings.ReplaceAll(ignoreTemplate, "\r\n", "\n")
	required, optional, marked := strings.Cut(template, projectRulesMarker+"\n")
	newline := "\n"
	if first, _, _ := strings.Cut(existing, "\n"); strings.HasSuffix(first, "\r") {
		newline = "\r\n"
	}
	if own, ok := cutIgnoreRules(existing, required); ok {
		changed := addOutputDefaults(own, optional, newline)
		if changed == own {
			return nil
		}
		return atomicfile.Exchange(file, folder, data, []byte(strings.TrimSuffix(string(data), own)+changed))
	}
	if !marked {
		return errors.New("the ignore template has no place for project rules")
	}
	write := func(managed, own string) error {
		if bom {
			managed = "\uFEFF" + managed
		}
		return atomicfile.Exchange(file, folder, data, []byte(strings.ReplaceAll(managed, "\n", newline)+own))
	}
	// Releases up to 1.0.14 had no rule for .mcp.json, up to 1.0.13 they wrote only
	// the plain rules, and first without the credential block. Everything after
	// their last rule belongs to the user, including any edited defaults.
	released := strings.NewReplacer("\n.mcp.json{,~*}\n", "\n", "\n(?i).mcp.json{,~*}\n", "\n").Replace(required)
	plain, _, _ := strings.Cut(required, "\n"+anyCaseRulesMarker+"\n")
	releasedPlain, _, _ := strings.Cut(released, "\n"+anyCaseRulesMarker+"\n")
	first, _, _ := strings.Cut(plain, "\n"+credentialRulesMarker+"\n")
	for _, earlier := range []string{released, plain, releasedPlain, first} {
		own, matched := cutIgnoreRules(existing, earlier)
		if !matched || strings.HasPrefix(strings.TrimLeft(own, "\r\n"), credentialRulesMarker) {
			continue
		}
		managed := strings.TrimRight(required, "\n")
		if strings.HasSuffix(strings.TrimSuffix(existing, own), "\n") {
			managed += "\n"
		}
		return write(managed, addOutputDefaults(own, optional, newline))
	}
	custom, legacy := legacyProjectRules(existing)
	if !legacy {
		// The first match wins, so the folder's own rules can follow the
		// protected block unchanged. They replace the optional defaults.
		custom, optional = existing, ""
	}
	if legacy && custom != "" && !strings.HasSuffix(custom, "\n") {
		custom += newline
	}
	return write(required+projectRulesMarker+"\n", custom+strings.ReplaceAll(optional, "\n", newline))
}

// Insert only the output rules in either unedited set of shipped defaults.
// Project exceptions precede the defaults and retain first-match priority.
func addOutputDefaults(own, defaults, newline string) string {
	if !strings.HasPrefix(strings.TrimLeft(own, "\r\n"), projectRulesMarker+newline) {
		return own
	}
	const anchor = "/worklogs\n"
	before, rest, ok := strings.Cut(defaults, anchor)
	block, after, found := strings.Cut(rest, "\nlogs\n")
	if !ok || !found || block == "" {
		return own
	}
	previous := before + anchor + "logs\n" + after
	// The earlier template predates .vs, office locks and the Unity examples.
	head, _, _ := strings.Cut(previous, "~$*\n")
	_, tail, _ := strings.Cut(previous, "// Share the contents")
	earlier := strings.Replace(head, "\n.vs\n", "\n", 1) + "\n// Share the contents" + tail
	for _, stock := range []string{previous, earlier} {
		suffix := strings.ReplaceAll(stock, "\n", newline)
		if prefix, matches := strings.CutSuffix(own, suffix); matches {
			updated := strings.Replace(stock, anchor, anchor+block+"\n", 1)
			return prefix + strings.ReplaceAll(updated, "\n", newline)
		}
	}
	return own
}

// Match complete managed lines, leaving the original bytes of the user's rules.
func cutIgnoreRules(body, rules string) (string, bool) {
	for line := range strings.SplitSeq(strings.TrimRight(rules, "\n"), "\n") {
		first, rest, _ := strings.Cut(body, "\n")
		if strings.TrimSuffix(first, "\r") != line {
			return "", false
		}
		body = rest
	}
	return body, true
}

func legacyProjectRules(body string) (string, bool) {
	// All three supported legacy layouts share a trailing block of defaults.
	legacy := strings.ReplaceAll(legacyIgnoreTemplate, "\r\n", "\n")
	for _, header := range []string{"// Per-installation agent state.", "// Local authentication files.", "// Git, local tools, caches, and generated output."} {
		if _, rules, ok := strings.Cut(legacy, header); ok && strings.HasPrefix(body, header) {
			return cutIgnoreRules(body, header+rules)
		}
	}
	return "", false
}

func (engine *syncEngine) configure(project projects.Project) error {
	return engine.configureFolders(project, nil, false)
}

var (
	errFolderMissing  = errors.New("폴더를 찾을 수 없습니다. 드라이브 연결과 경로를 확인하세요")
	errFolderReplaced = errors.New("이 경로에 다른 폴더가 있어 동기화를 멈췄습니다. 원래 폴더를 되돌려 놓거나, 이 폴더를 쓰려면 ‘폴더 위치 지정’에서 선택하세요")
)

// resolveSharedFolder returns the directory to share. Its physical path must
// stay apart from the profiles and from the project's other folders.
func resolveSharedFolder(path, profileRoot string, others []string) (engine, physical string, err error) {
	if physical, err = realpath.Resolve(path); err != nil {
		return "", "", errFolderMissing
	}
	if engine, err = realpath.ResolveKeepingDrive(path); err != nil {
		return "", "", errFolderMissing
	}
	if info, err := os.Stat(engine); err != nil || !info.IsDir() {
		return "", "", errFolderMissing
	}
	profiles, err := projects.ResolveFolderPath(filepath.Dir(profileRoot))
	if err != nil {
		return "", "", err
	}
	if filepath.Dir(engine) == engine || filepath.Dir(physical) == physical || projects.FoldersOverlap(physical, profiles) {
		return "", "", fmt.Errorf("이 경로는 공유할 수 없습니다: %s", path)
	}
	for _, other := range others {
		if projects.FoldersOverlap(physical, other) {
			return "", "", fmt.Errorf("서로 겹치는 폴더는 한 프로젝트에 넣을 수 없습니다: %s", path)
		}
	}
	return engine, physical, nil
}

// checkSharedFolders validates the folders of a new project.
func checkSharedFolders(folders []projects.Folder, profileRoot string) error {
	var paths []string
	for _, folder := range folders {
		_, physical, err := resolveSharedFolder(folder.Path, profileRoot, paths)
		if err != nil {
			return err
		}
		paths = append(paths, physical)
	}
	return nil
}

// checkChosenFolder validates one folder of a registered project. The others
// need not exist now, for example while their drive is disconnected.
func checkChosenFolder(folders []projects.Folder, id, profileRoot string) error {
	var chosen string
	var others []string
	for _, folder := range folders {
		if folder.ID == id {
			chosen = folder.Path
		} else if path, err := projects.ResolveFolderPath(folder.Path); err == nil {
			others = append(others, path)
		}
	}
	_, _, err := resolveSharedFolder(chosen, profileRoot, others)
	return err
}

// sharedFolders separates the folders that can sync from those that cannot.
// An unavailable folder stays paused with its index. An unplugged drive then
// neither stops the project nor reaches other PCs as a mass deletion.
type sharedFolders struct {
	folders     []projects.Folder // In registered order. Available folders have the engine's paths.
	unavailable map[string]string // Folder ID to the reason.
	outdated    map[string]bool   // See folderIdentities.
}

// locate finds the directory of a folder. Another one can be in its place.
func (ids folderIdentities) locate(folder projects.Folder, profileRoot string, others []string) (engine, physical string, err error) {
	engine, physical, err = resolveSharedFolder(folder.Path, profileRoot, others)
	if err == nil && ids.replaced(folder.ID, engine) {
		err = errFolderReplaced
	}
	return engine, physical, err
}

// prepareSharedFolders finds out which folders the engine can share. The others
// wait, and followFolders resumes them. Folders count as missing if they are not
// at one of the places, unless that is nil.
func (engine *syncEngine) prepareSharedFolders(folders []projects.Folder, identities folderIdentities, places []string) sharedFolders {
	shared := sharedFolders{folders: slices.Clone(folders), unavailable: make(map[string]string), outdated: make(map[string]bool)}
	var paths []string
	for i := range shared.folders {
		folder := &shared.folders[i]
		path, physical, err := identities.locate(*folder, engine.root, paths)
		if physical != "" && places != nil && !slices.Contains(places, physical) {
			err = errFolderMissing // Whatever is there now, perhaps created by the engine.
		}
		if err != nil {
			shared.unavailable[folder.ID] = err.Error()
			continue
		}
		if err := prepareIgnores(path, engine.ignoreTemplate); err != nil {
			// Without these rules the engine could send local credentials.
			shared.unavailable[folder.ID] = fmt.Sprintf("공유 제외 규칙을 준비하지 못했습니다: %v", err)
			continue
		}
		folder.Path = path
		shared.outdated[folder.ID] = identities.outdated(folder.ID)
		paths = append(paths, physical)
	}
	return shared
}

type profileFolder struct {
	ID     string `xml:"id,attr"`
	Path   string `xml:"path,attr"`
	Paused bool   `xml:"paused"`
}

// Use the same ID and resolved path checks on startup, repair and admission.
type syncFolderPaths map[string]string

func (shared sharedFolders) paths(projectID, manifestDir string) syncFolderPaths {
	paths := syncFolderPaths{projectID + "-manifest": manifestDir}
	for _, folder := range shared.folders {
		switch {
		case shared.unavailable[folder.ID] != "":
		case shared.outdated[folder.ID]:
			paths[folder.ID] = "" // The index is right for no path.
		default:
			paths[folder.ID] = folder.Path
		}
	}
	return paths
}

// The engine can know the same directory by an earlier name, such as a link.
// Its index still describes that directory.
func (paths syncFolderPaths) matches(id, path string) bool {
	want, ok := paths[id]
	return ok && samePlace(path, want)
}

func samePlace(path, other string) bool {
	return filepath.IsAbs(path) && (filepath.Clean(path) == filepath.Clean(other) || realpath.Same(path, other))
}

// profileConfig is what a stopped engine will start with.
type profileConfig struct {
	Folders []profileFolder `xml:"folder"`
	Devices []struct {
		ID     string `xml:"id,attr"`
		Paused bool   `xml:"paused"`
	} `xml:"device"`
}

func readProfileConfig(profile string) (profileConfig, error) {
	var config profileConfig
	file, err := os.Open(filepath.Join(profile, "config.xml"))
	if err != nil {
		return config, err
	}
	defer file.Close()
	err = xml.NewDecoder(file).Decode(&config)
	return config, err
}

// absent lists the directories that the engine creates when it starts, because it
// does so for every paused folder. Each one comes before the one that holds it.
// The app creates the one of the manifest itself.
func (config profileConfig) absent(projectID string) []string {
	missing := func(path string) bool {
		_, err := os.Lstat(path)
		return errors.Is(err, fs.ErrNotExist)
	}
	var directories []string
	for _, folder := range config.Folders {
		// On a drive that is away, the engine creates nothing, and each look can take
		// seconds.
		drive := filepath.VolumeName(folder.Path) + string(filepath.Separator)
		if folder.ID == projectID+"-manifest" || !missing(folder.Path) || missing(drive) {
			continue
		}
		for path := folder.Path; filepath.Dir(path) != path && missing(path); path = filepath.Dir(path) {
			directories = append(directories, path)
		}
	}
	return directories
}

// heldDevices lists the devices that wait for an invitation; see holdInviter. A
// guarded start pauses every device and the control folder, which it can also
// replace. It leaves a note, because it can end before it resumes the others.
func (config profileConfig) heldDevices(projectID, profile string, guarded bool) (map[string]bool, error) {
	note := filepath.Join(profile, "held-devices.json")
	held := make(map[string]bool)
	if slices.ContainsFunc(config.Folders, func(f profileFolder) bool { return f.ID == projectID+"-manifest" && !f.Paused }) {
		for _, device := range config.Devices {
			if device.Paused {
				held[device.ID] = true
			}
		}
	} else {
		noted, _, err := manifest.ReadIntact[map[string]bool](note)
		if err != nil {
			return nil, err
		}
		held = noted
	}
	if !guarded {
		return held, nil
	}
	return held, manifest.Write(note, held)
}

// engineFolders lists every folder that the engine shares for a project,
// including its manifest.
func (d *Desktop) engineFolders(entry projects.Entry) ([]string, error) {
	config, err := readProfileConfig(projectProfilePath(d.root, entry.Role, entry.ID))
	if err != nil {
		return nil, err
	}
	paths := make([]string, len(config.Folders))
	for i, folder := range config.Folders {
		paths[i] = folder.Path
	}
	return paths, nil
}

// Syncthing restores its own config before its API becomes available. Pause a
// stale profile until configuration removes or replaces every unowned folder.
func (config profileConfig) stale(projectID, manifestDir string, shared *sharedFolders) bool {
	if shared == nil {
		// A guest awaiting approval cannot reuse even its old manifest.
		return len(config.Folders) != 0
	}
	paths := shared.paths(projectID, manifestDir)
	return slices.ContainsFunc(config.Folders, func(folder profileFolder) bool {
		if _, checked := paths[folder.ID]; !checked {
			return !folder.Paused // It is missing, or not in the project any more.
		}
		return !paths.matches(folder.ID, folder.Path)
	})
}

func (record syncConfigRecord) paused() bool {
	var paused bool
	_ = json.Unmarshal(record["paused"], &paused)
	return paused
}

func (record syncConfigRecord) path() (path string, err error) {
	err = json.Unmarshal(record["path"], &path)
	return path, err
}

func (session *syncSession) removeObsoleteFolders(folders map[string]syncConfigRecord, wanted syncFolderPaths, identities folderIdentities, newRegistration bool) error {
	var resetDir string
	for id, record := range folders {
		_, keep := wanted[id]
		if keep {
			path, err := record.path()
			if err != nil {
				return err
			}
			// Another directory must not inherit the old index, which would turn
			// its missing files into deletions on every PC. After a fresh
			// registration, even a reused path needs a new index.
			same := wanted.matches(id, path) || identities.moved(id, path, wanted[id])
			if same && (!newRegistration || id == session.projectID+"-manifest") {
				continue
			}
		}
		if err := identities.forget(id); err != nil {
			return err
		}
		endpoint := "config/folders/" + id
		if keep || session.pausedStartup || record.paused() {
			// Syncthing removes the folder marker when it drops an index. An
			// interrupted edit or a rejoin can leave a path now owned elsewhere.
			// Redirect the record to an empty private directory first.
			if resetDir == "" {
				var err error
				resetDir, err = os.MkdirTemp(filepath.Dir(session.manifestDir), "reset-folders-")
				if err != nil {
					return err
				}
				defer os.Remove(resetDir)
			}
			settings := map[string]any{"paused": true, "path": resetDir, "markerName": ".stfolder"}
			if err := session.api(http.MethodPatch, endpoint, settings, nil); err != nil {
				return err
			}
		}
		if err := session.api(http.MethodDelete, endpoint, nil, nil); err != nil {
			return err
		}
		session.forgetFolder(id)
		record["paused"] = json.RawMessage("true") // The engine does not read it now.
	}
	return nil
}

// With one more conflict copy of a file, Syncthing deletes the oldest one, on
// every PC. By default it does so after ten. A limit has to remain, because two
// programs that both keep rewriting a file would fill the disks.
const maxConflictCopies = 100

// configureFolders has the engine share the folders of a project. The caller has
// checked that no other project has them. A folder can come back or lead
// elsewhere after that, so the caller can name the places that it has checked.
// followFolders then checks the others at its next look.
func (engine *syncEngine) configureFolders(project projects.Project, places []string, newRegistration bool) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil {
		return errors.New("프로젝트를 먼저 여세요")
	}
	if err := project.Validate(); err != nil {
		return err
	}
	if project.ID != session.projectID {
		return errors.New("실행 중인 프로젝트와 ID가 다릅니다")
	}
	identities, err := readFolderIdentities(filepath.Dir(session.manifestDir))
	if err != nil {
		return err
	}
	if newRegistration {
		clear(identities.known) // Every folder starts over below, wherever it is.
	}
	shared := engine.prepareSharedFolders(project.Folders, identities, places)
	project.Folders = shared.folders
	folders, err := session.readFolders()
	if err != nil {
		return err
	}
	var defaults map[string]json.RawMessage
	if err := session.load("config/defaults/folder", &defaults); err != nil {
		return err
	}
	var devices []struct {
		DeviceID string
		Paused   bool
	}
	if err := session.load("config/devices", &devices); err != nil {
		return err
	}
	// Peers exchange project settings here without sharing their local paths.
	control := projects.Folder{ID: project.ID + "-manifest", Name: "Syncworking manifest", Path: session.manifestDir}
	if err := os.MkdirAll(control.Path, 0700); err != nil {
		return err
	}
	// A guarded start pauses every device and folder, and saves that. The pause
	// of the control folder is lifted last, so it tells whether an earlier
	// session ended before that. The folder is missing if that session was
	// replacing it. A device that is paused on its own waits for an invitation
	// (holdInviter).
	resume := session.pausedStartup || folders[control.ID] == nil || folders[control.ID].paused()
	wanted := shared.paths(project.ID, control.Path)
	for id := range shared.unavailable {
		if record := folders[id]; record != nil {
			if wanted[id], err = record.path(); err != nil {
				return err
			}
		}
	}
	if err := session.removeObsoleteFolders(folders, wanted, identities, newRegistration); err != nil {
		return err
	}
	updates := make([]syncConfigRecord, 0, len(wanted))
	for _, folder := range append(slices.Clone(project.Folders), control) {
		record := folders[folder.ID]
		unread := record == nil || record.paused()
		if shared.unavailable[folder.ID] != "" {
			// Syncthing would create the directory of a folder that it does not know.
			if record != nil {
				record["paused"] = json.RawMessage("true")
				updates = append(updates, record)
			}
			continue
		}
		if record == nil {
			record = make(syncConfigRecord, len(defaults))
			for key, value := range defaults {
				record[key] = value
			}
			members := make([]map[string]string, 0, len(devices))
			for _, device := range devices {
				members = append(members, map[string]string{"deviceID": device.DeviceID, "encryptionPassword": ""})
			}
			record["devices"], _ = json.Marshal(members)
		}
		settings := map[string]any{
			"id": folder.ID, "label": folder.Name, "path": folder.Path,
			"type": "sendreceive", "fsWatcherEnabled": true, "fsWatcherDelayS": 3, "paused": false,
			// Agents and most editors replace a file when they save it. Syncthing
			// would hold such a change back for up to six times the delay.
			"fsWatcherTimeoutS": 3,
		}
		if folder.ID != control.ID {
			settings["maxConflicts"] = maxConflictCopies
		}
		for key, value := range settings {
			record[key], _ = json.Marshal(value)
		}
		// Syncthing waits a second for more changes before it fetches the first
		// one. That is most of the time that a command on another PC waits for
		// the files that it needs.
		if _, ok := record["pullerDelayS"]; ok {
			record["pullerDelayS"] = json.RawMessage("0.2")
		}
		session.noteFolder(folder, unread) // Before the engine reads it.
		updates = append(updates, record)
	}
	if resume {
		// Nothing syncs yet, because every folder is still paused.
		for _, device := range devices {
			if !device.Paused || session.held[device.DeviceID] {
				continue
			}
			if err := session.api(http.MethodPost, "system/resume?device="+device.DeviceID, nil, nil); err != nil {
				return err
			}
		}
	}
	if err := session.api(http.MethodPut, "config/folders", updates, nil); err != nil {
		return err
	}
	identities.remember(shared)
	if session.role == "host" {
		if err := session.writeProjectManifest(project); err != nil {
			return err
		}
	}
	session.pausedStartup = false
	session.project, session.unavailable = project, shared.unavailable
	return nil
}

func (engine *syncEngine) renameProject(project projects.Project) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if session := engine.active; session != nil {
		if session.role == "host" {
			if err := session.writeProjectManifest(project); err != nil {
				return err
			}
		}
		session.project.DisplayName = project.DisplayName
	}
	return nil
}

func (session *syncSession) readFolders() (map[string]syncConfigRecord, error) {
	var records []syncConfigRecord
	if err := session.load("config/folders", &records); err != nil {
		return nil, err
	}
	folders := make(map[string]syncConfigRecord, len(records))
	for _, record := range records {
		var id string
		if err := json.Unmarshal(record["id"], &id); err != nil {
			return nil, err
		}
		folders[id] = record
	}
	return folders, nil
}
