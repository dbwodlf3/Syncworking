package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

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
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	normalize := func(value string) string {
		return strings.TrimRight(strings.ReplaceAll(strings.TrimPrefix(value, "\uFEFF"), "\r\n", "\n"), "\n")
	}
	existing, baseline := normalize(string(data)), normalize(ignoreTemplate)
	if existing != baseline && !strings.HasPrefix(existing, baseline+"\n") {
		return errors.New("기존 .stignore 맨 앞에 stignore.template 내용을 추가하고 다시 시작하세요")
	}
	return nil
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

func (engine *syncEngine) configureLocked(session *syncSession, project projects.Project) error {
	if err := project.Validate(); err != nil {
		return err
	}
	if project.ID != session.projectID {
		return errors.New("실행 중인 프로젝트와 ID가 다릅니다")
	}
	paths, err := sharedFolderPaths(project.Folders, engine.root)
	if err != nil {
		return err
	}
	for i, path := range paths {
		project.Folders[i].Path = path
	}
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
		if folder.ID != control.ID {
			if err := prepareIgnores(folder.Path, engine.ignoreTemplate); err != nil {
				return fmt.Errorf("%s: %w", folder.Name, err)
			}
		}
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
