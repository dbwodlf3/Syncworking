package main

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

func (ws *App) prepareHostProject(spaceID, name string, paths, names []string) (ProjectEntry, error) {
	project, err := newProject(name, paths)
	if err != nil {
		return ProjectEntry{}, err
	}
	entry := ProjectEntry{ID: project.ID, SpaceID: spaceID, Role: "host", Project: project}
	if err := ws.checkNewEntry(entry); err != nil {
		return ProjectEntry{}, err
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		entry.Project.Folders = append(entry.Project.Folders, ProjectFolder{
			ID: fmt.Sprintf("%s-%02d", project.ID, len(entry.Project.Folders)+1), Name: name,
		})
	}
	if err := entry.Project.validate(); err != nil {
		return ProjectEntry{}, err
	}
	for i := len(paths); i < len(entry.Project.Folders); i++ {
		if err := ws.setManagedFolderPath(&entry, &entry.Project.Folders[i], false); err != nil {
			return ProjectEntry{}, err
		}
	}
	return entry, nil
}

func (ws *App) updateProject(id, spaceID, name string) error {
	entry, err := ws.readEntry(id)
	if err != nil {
		return err
	}
	if spaceID == "" {
		spaceID = entry.SpaceID
	}
	if entry.displayName() == name && entry.SpaceID == spaceID {
		return ws.completeRename()
	}
	entry.SpaceID = spaceID
	if entry.displayName() != name {
		entry.LocalName = ""
		if entry.Project.displayName() != name {
			changeID, err := newChangeID()
			if err != nil {
				return err
			}
			entry.PendingRename = &pendingRename{ID: changeID, Name: name}
			entry.Project.DisplayName = name
			if name == entry.Project.Name {
				entry.Project.DisplayName = ""
			}
		}
	}
	if err := ws.saveEntry(entry); err != nil {
		return err
	}
	if ws.active != nil {
		ws.active = &entry
	}
	return ws.completeRename()
}

func (ws *App) completeRename() error {
	if ws.active == nil || ws.active.PendingRename == nil {
		return nil
	}
	entry := *ws.active
	if err := ws.engine.publishRename(entry); err != nil {
		return err
	}
	if err := ws.engine.renameProject(entry.Project); err != nil {
		return err
	}
	entry.PendingRename = nil
	if err := ws.saveEntry(entry); err != nil {
		return err
	}
	ws.active = &entry
	ws.updateInvitation(entry.Project)
	return nil
}

type folderEdit struct {
	path     string // An existing directory to link.
	name     string // A new directory to create under project storage.
	removeID string
}

func (ws *App) entryForFolderEdit(id string) (ProjectEntry, error) {
	if ws.active == nil {
		return ws.readEntry(id)
	}
	if err := ws.refreshProject(); err != nil {
		return ProjectEntry{}, err
	}
	return *ws.active, nil
}

func (ws *App) changeFolder(id string, edit folderEdit, profileRoot string) (DesktopState, error) {
	previous, err := ws.entryForFolderEdit(id)
	if err != nil {
		return DesktopState{}, err
	}
	if ws.active == nil && edit.removeID != "" && !slices.Contains(previous.PendingFolderAdds, edit.removeID) {
		return DesktopState{}, errors.New("먼저 프로젝트를 여세요")
	}
	changeID, err := newChangeID()
	if err != nil {
		return DesktopState{}, err
	}
	entry := previous
	entry.Project.Folders = slices.Clone(previous.Project.Folders)
	change, err := ws.prepareFolderEdit(&entry, edit, changeID)
	if err != nil {
		return DesktopState{}, err
	}
	if ws.active == nil {
		return ws.savePendingFolderChange(entry, change, profileRoot)
	}
	if err := ws.engine.configure(entry.Project); err != nil {
		return DesktopState{}, errors.Join(err, ws.engine.configure(previous.Project))
	}
	if err := ws.saveEntry(entry); err != nil {
		return DesktopState{}, errors.Join(err, ws.engine.configure(previous.Project))
	}
	if err := ws.engine.publishChange(changeID, change); err != nil {
		return DesktopState{}, errors.Join(err, ws.saveEntry(previous), ws.engine.configure(previous.Project))
	}
	ws.active = &entry
	ws.updateInvitation(entry.Project)
	return ws.state()
}

func (ws *App) prepareFolderEdit(entry *ProjectEntry, edit folderEdit, changeID string) (projectChange, error) {
	if edit.removeID != "" {
		index := slices.IndexFunc(entry.Project.Folders, func(folder ProjectFolder) bool { return folder.ID == edit.removeID })
		if index < 0 {
			return projectChange{}, errors.New("제외할 폴더가 프로젝트에 없습니다")
		}
		entry.Project.Folders = slices.Delete(entry.Project.Folders, index, index+1)
		return projectChange{RemoveID: edit.removeID}, nil
	}
	if edit.name == "" && strings.TrimSpace(edit.path) == "" {
		return projectChange{}, errors.New("추가할 폴더를 선택하세요")
	}
	folder := ProjectFolder{ID: entry.Project.ID + "-" + changeID, Name: edit.name, Path: edit.path}
	if folder.Name == "" {
		folder.Name = filepath.Base(edit.path)
	}
	entry.Project.Folders = append(entry.Project.Folders, folder)
	if err := entry.Project.validate(); err != nil {
		return projectChange{}, err
	}
	local := &entry.Project.Folders[len(entry.Project.Folders)-1]
	if edit.name != "" {
		if err := ws.setManagedFolderPath(entry, local, false); err != nil {
			return projectChange{}, err
		}
	}
	entry.LocalFolders = maps.Clone(entry.LocalFolders)
	if entry.LocalFolders == nil {
		entry.LocalFolders = make(map[string]string)
	}
	entry.LocalFolders[folder.ID] = local.Path
	return projectChange{Folder: &ProjectFolder{ID: folder.ID, Name: folder.Name}}, nil
}

func (ws *App) savePendingFolderChange(entry ProjectEntry, change projectChange, profileRoot string) (DesktopState, error) {
	if change.Folder != nil {
		if _, err := sharedFolderPaths(entry.Project.Folders, profileRoot); err != nil {
			return DesktopState{}, err
		}
		entry.PendingFolderAdds = append(entry.PendingFolderAdds, change.Folder.ID)
	} else {
		entry.PendingFolderAdds = slices.DeleteFunc(entry.PendingFolderAdds, func(id string) bool { return id == change.RemoveID })
		delete(entry.LocalFolders, change.RemoveID)
	}
	if err := ws.saveEntry(entry); err != nil {
		return DesktopState{}, err
	}
	return DesktopState{Entry: &entry}, nil
}

func (ws *App) completeFolderAdds() error {
	entry := *ws.active
	if len(entry.PendingFolderAdds) == 0 {
		return nil
	}
	folders := make(map[string]ProjectFolder, len(entry.Project.Folders))
	for _, folder := range entry.Project.public().Folders {
		folders[folder.ID] = folder
	}
	for _, folderID := range entry.PendingFolderAdds {
		folder, exists := folders[folderID]
		id, matches := strings.CutPrefix(folderID, entry.Project.ID+"-")
		if !exists || !matches || !changeIDPattern.MatchString(id) {
			return errors.New("저장된 폴더 추가 정보를 읽을 수 없습니다")
		}
		if err := ws.engine.publishChange(id, projectChange{Folder: &folder}); err != nil {
			return err
		}
	}
	entry.PendingFolderAdds = nil
	if err := ws.saveEntry(entry); err != nil {
		return err
	}
	ws.active = &entry
	return nil
}
