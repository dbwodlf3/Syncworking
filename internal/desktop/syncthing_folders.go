package desktop

import (
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

//go:embed legacy_stignore.txt
var legacyIgnoreTemplate string

const (
	credentialRulesMarker = "// Package credentials, container profiles and local overrides."
	projectRulesMarker    = "// Add project rules here, before the optional defaults below."
)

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
	if _, ok := cutIgnoreRules(existing, required); ok {
		return nil
	}
	newline := "\n"
	if first, _, _ := strings.Cut(existing, "\n"); strings.HasSuffix(first, "\r") {
		newline = "\r\n"
	}
	// The previous managed prefix ended before the credential block. Everything
	// after its last rule belongs to the user, including any edited defaults.
	if previous, _, ok := strings.Cut(required, "\n"+credentialRulesMarker+"\n"); marked && ok {
		tail, matched := cutIgnoreRules(existing, previous)
		if matched && !strings.HasPrefix(strings.TrimLeft(tail, "\r\n"), credentialRulesMarker) {
			prefix := string(data[:len(data)-len(tail)])
			added := strings.TrimRight(strings.TrimPrefix(required, previous), "\n")
			if strings.HasSuffix(prefix, "\n") {
				added += "\n"
			} else {
				added = "\n" + added
			}
			return atomicfile.Replace(file, folder, []byte(prefix+strings.ReplaceAll(added, "\n", newline)+tail))
		}
	}
	custom, recognized := legacyProjectRules(existing)
	if !marked || !recognized {
		return errors.New("stignore.template을 기준으로 .stignore를 구성하고 표시된 위치에 프로젝트 규칙을 넣은 뒤 다시 시작하세요")
	}
	leading := strings.ReplaceAll(required+projectRulesMarker+"\n", "\n", newline)
	if bom {
		leading = "\uFEFF" + leading
	}
	if custom != "" && !strings.HasSuffix(custom, "\n") {
		custom += newline
	}
	return atomicfile.Replace(file, folder, []byte(leading+custom+strings.ReplaceAll(optional, "\n", newline)))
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
	return engine.configureFolders(project, false)
}

func sharedFolderPaths(folders []projects.Folder, profileRoot string) ([]string, error) {
	paths := make([]string, 0, len(folders))
	for _, folder := range folders {
		workspace, err := filepath.EvalSymlinks(folder.Path)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(workspace)
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(workspace) || !info.IsDir() || filepath.Dir(workspace) == workspace ||
			projects.FoldersOverlap(workspace, filepath.Dir(profileRoot)) {
			return nil, fmt.Errorf("이 경로는 공유할 수 없습니다: %s", folder.Path)
		}
		for _, existing := range paths {
			if projects.FoldersOverlap(workspace, existing) {
				return nil, fmt.Errorf("서로 겹치는 폴더는 한 프로젝트에 넣을 수 없습니다: %s", folder.Path)
			}
		}
		paths = append(paths, workspace)
	}
	return paths, nil
}

func (engine *syncEngine) prepareSharedFolders(folders []projects.Folder) ([]projects.Folder, error) {
	paths, err := sharedFolderPaths(folders, engine.root)
	if err != nil {
		return nil, err
	}
	local := slices.Clone(folders)
	for i, path := range paths {
		if err := prepareIgnores(path, engine.ignoreTemplate); err != nil {
			return nil, fmt.Errorf("%s: %w", local[i].Name, err)
		}
		local[i].Path = path
	}
	return local, nil
}

type profileFolder struct {
	ID   string `xml:"id,attr"`
	Path string `xml:"path,attr"`
}

// Use the same ID and resolved path checks on startup, repair and admission.
type syncFolderPaths map[string]string

func expectedSyncFolders(projectID, manifestDir string, folders []projects.Folder) syncFolderPaths {
	paths := syncFolderPaths{projectID + "-manifest": manifestDir}
	for _, folder := range folders {
		paths[folder.ID] = folder.Path
	}
	return paths
}

func (paths syncFolderPaths) matches(id, path string) bool {
	want, ok := paths[id]
	return ok && filepath.IsAbs(path) && filepath.Clean(path) == filepath.Clean(want)
}

func readProfileFolders(profile string) ([]profileFolder, error) {
	file, err := os.Open(filepath.Join(profile, "config.xml"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var config struct {
		Folders []profileFolder `xml:"folder"`
	}
	if err := xml.NewDecoder(file).Decode(&config); err != nil {
		return nil, err
	}
	return config.Folders, nil
}

// Syncthing restores its own config before its API becomes available. Pause a
// stale profile until configuration removes or replaces every unowned folder.
func staleSyncFolders(profile, projectID string, allowed []projects.Folder) (bool, error) {
	folders, err := readProfileFolders(profile)
	if err != nil {
		return false, err
	}
	if allowed == nil {
		// A guest awaiting approval cannot reuse even its old manifest.
		return len(folders) != 0, nil
	}
	paths := expectedSyncFolders(projectID, filepath.Join(profile, "manifest"), allowed)
	for _, folder := range folders {
		if !paths.matches(folder.ID, folder.Path) {
			return true, nil
		}
	}
	return false, nil
}

func (session *syncSession) removeObsoleteFolders(folders map[string]syncConfigRecord, wanted syncFolderPaths, newRegistration bool) error {
	var resetDir string
	for id, record := range folders {
		if _, keep := wanted[id]; keep {
			if !session.pausedStartup {
				continue
			}
			var path string
			if err := json.Unmarshal(record["path"], &path); err != nil {
				return err
			}
			// After a fresh registration, even a reused path needs a new index.
			if wanted.matches(id, path) && (!newRegistration || id == session.projectID+"-manifest") {
				continue
			}
		}
		endpoint := "config/folders/" + id
		if session.pausedStartup {
			// Syncthing removes the folder marker when it drops an index. An
			// interrupted edit or a rejoin can leave a path now owned elsewhere.
			// Redirect the paused record to an empty private directory first.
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
	}
	return nil
}

func (engine *syncEngine) configureFolders(project projects.Project, newRegistration bool) error {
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
	prepared, err := engine.prepareSharedFolders(project.Folders)
	if err != nil {
		return err
	}
	project.Folders = prepared
	folders, err := session.readFolders()
	if err != nil {
		return err
	}
	var defaults map[string]json.RawMessage
	if err := session.api(http.MethodGet, "config/defaults/folder", nil, &defaults); err != nil {
		return err
	}
	var devices []struct{ DeviceID string }
	if err := session.api(http.MethodGet, "config/devices", nil, &devices); err != nil {
		return err
	}

	// Peers exchange project settings here without sharing their local paths.
	control := projects.Folder{ID: project.ID + "-manifest", Name: "Syncworking manifest", Path: session.manifestDir}
	if err := os.MkdirAll(control.Path, 0700); err != nil {
		return err
	}
	wanted := expectedSyncFolders(project.ID, control.Path, project.Folders)
	if err := session.removeObsoleteFolders(folders, wanted, newRegistration); err != nil {
		return err
	}
	updates := make([]syncConfigRecord, 0, len(wanted))
	for _, folder := range append(append([]projects.Folder(nil), project.Folders...), control) {
		record := folders[folder.ID]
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
		for key, value := range map[string]any{
			"id": folder.ID, "label": folder.Name, "path": folder.Path,
			"type": "sendreceive", "fsWatcherEnabled": true, "fsWatcherDelayS": 3,
		} {
			record[key], _ = json.Marshal(value)
		}
		if session.pausedStartup {
			record["paused"] = json.RawMessage("false")
		}
		updates = append(updates, record)
	}
	if err := session.api(http.MethodPut, "config/folders", updates, nil); err != nil {
		return err
	}
	if session.role == "host" {
		if err := session.writeProjectManifest(project); err != nil {
			return err
		}
	}
	if session.pausedStartup {
		if err := session.api(http.MethodPost, "system/resume", nil, nil); err != nil {
			return err
		}
		session.pausedStartup = false
	}
	session.project = project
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
	if err := session.api(http.MethodGet, "config/folders", nil, &records); err != nil {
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
