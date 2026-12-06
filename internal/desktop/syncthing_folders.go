package desktop

import (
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

func isInside(parent, child string) bool {
	relative, err := filepath.Rel(parent, child)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func prepareIgnores(folder, ignoreTemplate string) error {
	file := filepath.Join(folder, ".stignore")
	target, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		_, writeErr := target.WriteString(ignoreTemplate)
		return errors.Join(writeErr, target.Close())
	}
	if !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat(file)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New(".stignore 파일은 공유 폴더 안의 일반 파일이어야 합니다")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	original := string(data)
	existing := strings.ReplaceAll(strings.TrimPrefix(original, "\uFEFF"), "\r\n", "\n")
	baseline := strings.TrimRight(strings.ReplaceAll(ignoreTemplate, "\r\n", "\n"), "\n")
	startsWithRules := func(rules string) bool {
		return existing == rules || strings.HasPrefix(existing, rules+"\n")
	}
	if startsWithRules(baseline) {
		return nil
	}

	// Older defaults started at this header. Keep the old file, including
	// its private exclusions and any user rules, after the new leading rules.
	const previousHeader = "// Git, local tools, caches, and generated output.\n"
	prefix, previous, found := strings.Cut(baseline, previousHeader)
	if !found || prefix == "" || !startsWithRules(previousHeader+previous) {
		return errors.New("기존 .stignore 맨 앞에 stignore.template 내용을 추가하고 다시 시작하세요")
	}
	if strings.Contains(original, "\r\n") {
		prefix = strings.ReplaceAll(prefix, "\n", "\r\n")
	}
	if body, bom := strings.CutPrefix(original, "\uFEFF"); bom {
		original = "\uFEFF" + prefix + body
	} else {
		original = prefix + original
	}
	return atomicfile.Replace(file, folder, []byte(original))
}

func (engine *syncEngine) configure(project projects.Project) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return errors.New("프로젝트를 먼저 여세요")
	}
	return engine.configureLocked(engine.active, project)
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
			isInside(workspace, filepath.Dir(profileRoot)) || isInside(filepath.Dir(profileRoot), workspace) {
			return nil, fmt.Errorf("이 경로는 공유할 수 없습니다: %s", folder.Path)
		}
		for _, existing := range paths {
			if isInside(workspace, existing) || isInside(existing, workspace) {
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

// Syncthing restores its own config before its API becomes available. Pause a
// stale profile until configuration removes or replaces every unowned folder.
func staleSyncFolders(profile, projectID string, allowed []projects.Folder) (bool, error) {
	file, err := os.Open(filepath.Join(profile, "config.xml"))
	if err != nil {
		return false, err
	}
	defer file.Close()
	var config struct {
		Folders []struct {
			ID   string `xml:"id,attr"`
			Path string `xml:"path,attr"`
		} `xml:"folder"`
	}
	if err := xml.NewDecoder(file).Decode(&config); err != nil {
		return false, err
	}
	paths := make(map[string]string, len(allowed)+1)
	if allowed != nil {
		paths[projectID+"-manifest"] = filepath.Join(profile, "manifest")
	}
	for _, folder := range allowed {
		paths[folder.ID] = folder.Path
	}
	for _, folder := range config.Folders {
		want, ok := paths[folder.ID]
		if !ok || !filepath.IsAbs(folder.Path) || filepath.Clean(folder.Path) != filepath.Clean(want) {
			return true, nil
		}
	}
	return false, nil
}

func (engine *syncEngine) configureLocked(session *syncSession, project projects.Project) error {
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
	wanted := make(map[string]bool, len(project.Folders)+1)
	updates := make([]map[string]json.RawMessage, 0, len(project.Folders)+1)
	for _, folder := range append(append([]projects.Folder(nil), project.Folders...), control) {
		wanted[folder.ID] = true
		record := folders[folder.ID]
		if record == nil {
			record = make(map[string]json.RawMessage, len(defaults))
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
	for id := range folders {
		if !wanted[id] {
			if err := session.api(http.MethodDelete, "config/folders/"+id, nil, nil); err != nil {
				return err
			}
		}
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

func (session *syncSession) readFolders() (map[string]map[string]json.RawMessage, error) {
	var records []map[string]json.RawMessage
	if err := session.api(http.MethodGet, "config/folders", nil, &records); err != nil {
		return nil, err
	}
	folders := make(map[string]map[string]json.RawMessage, len(records))
	for _, record := range records {
		var id string
		if err := json.Unmarshal(record["id"], &id); err != nil {
			return nil, err
		}
		folders[id] = record
	}
	return folders, nil
}
