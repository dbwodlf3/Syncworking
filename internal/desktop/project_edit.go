package desktop

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func (ws *App) updateProject(id, spaceID, name string) error {
	entry, err := ws.store.Read(id)
	if err != nil {
		return err
	}
	if spaceID == "" {
		spaceID = entry.SpaceID
	}
	if name == "" {
		name = entry.Label()
	}
	if entry.Label() == name && entry.SpaceID == spaceID {
		return ws.completeRename()
	}
	entry.SpaceID = spaceID
	if entry.Label() != name {
		entry.LocalName = ""
		if entry.Project.Label() != name {
			changeID, err := projects.NewChangeID()
			if err != nil {
				return err
			}
			entry.PendingRename = &projects.PendingRename{ID: changeID, Name: name}
			entry.Project.DisplayName = name
			if name == entry.Project.Name {
				entry.Project.DisplayName = ""
			}
		}
	}
	if err := ws.store.Save(entry); err != nil {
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
	if err := ws.store.Save(entry); err != nil {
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

func (ws *App) entryForFolderEdit(id string) (projects.Entry, error) {
	if ws.active == nil {
		return ws.store.Read(id)
	}
	if err := ws.refreshProject(); err != nil {
		return projects.Entry{}, err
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
	release, err := ws.store.LockFolderChanges()
	if err != nil {
		return DesktopState{}, err
	}
	defer release()
	changeID, err := projects.NewChangeID()
	if err != nil {
		return DesktopState{}, err
	}
	entry := previous
	entry.Project.Folders = slices.Clone(previous.Project.Folders)
	change, err := ws.prepareFolderEdit(&entry, edit, changeID)
	if err != nil {
		return DesktopState{}, err
	}
	if err := ws.store.CheckFolderOwnership(entry.ID, entry.Project.Folders); err != nil {
		return DesktopState{}, err
	}
	if ws.active == nil {
		return ws.savePendingFolderChange(entry, change, profileRoot)
	}
	if err := ws.engine.configure(entry.Project); err != nil {
		return DesktopState{}, errors.Join(err, ws.engine.configure(previous.Project))
	}
	if err := ws.store.Save(entry); err != nil {
		return DesktopState{}, errors.Join(err, ws.engine.configure(previous.Project))
	}
	if err := ws.engine.publishChange(changeID, change); err != nil {
		return DesktopState{}, errors.Join(err, ws.store.Save(previous), ws.engine.configure(previous.Project))
	}
	ws.active = &entry
	ws.updateInvitation(entry.Project)
	return ws.state()
}

func (ws *App) prepareFolderEdit(entry *projects.Entry, edit folderEdit, changeID string) (projectChange, error) {
	if edit.removeID != "" {
		index := slices.IndexFunc(entry.Project.Folders, func(folder projects.Folder) bool { return folder.ID == edit.removeID })
		if index < 0 {
			return projectChange{}, errors.New("제외할 폴더가 프로젝트에 없습니다")
		}
		entry.Project.Folders = slices.Delete(entry.Project.Folders, index, index+1)
		return projectChange{RemoveID: edit.removeID}, nil
	}
	if edit.name == "" && strings.TrimSpace(edit.path) == "" {
		return projectChange{}, errors.New("추가할 폴더를 선택하세요")
	}
	folder := projects.Folder{ID: entry.Project.ID + "-" + changeID, Name: edit.name, Path: edit.path}
	if folder.Name == "" {
		folder.Name = filepath.Base(edit.path)
	}
	entry.Project.Folders = append(entry.Project.Folders, folder)
	if err := entry.Project.Validate(); err != nil {
		return projectChange{}, err
	}
	local := &entry.Project.Folders[len(entry.Project.Folders)-1]
	if edit.name != "" {
		if err := ws.store.AssignFolderPath(entry, local, false); err != nil {
			return projectChange{}, err
		}
	}
	entry.LocalFolders = maps.Clone(entry.LocalFolders)
	if entry.LocalFolders == nil {
		entry.LocalFolders = make(map[string]string)
	}
	entry.LocalFolders[folder.ID] = local.Path
	return projectChange{Folder: &projects.Folder{ID: folder.ID, Name: folder.Name}}, nil
}

func (ws *App) savePendingFolderChange(entry projects.Entry, change projectChange, profileRoot string) (DesktopState, error) {
	if change.Folder != nil {
		if _, err := sharedFolderPaths(entry.Project.Folders, profileRoot); err != nil {
			return DesktopState{}, err
		}
		entry.PendingFolderAdds = append(entry.PendingFolderAdds, change.Folder.ID)
	} else {
		entry.PendingFolderAdds = slices.DeleteFunc(entry.PendingFolderAdds, func(id string) bool { return id == change.RemoveID })
		delete(entry.LocalFolders, change.RemoveID)
	}
	if err := ws.store.Save(entry); err != nil {
		return DesktopState{}, err
	}
	return DesktopState{Entry: &entry}, nil
}

func (ws *App) completeFolderAdds() error {
	entry := *ws.active
	if len(entry.PendingFolderAdds) == 0 {
		return nil
	}
	folders := make(map[string]projects.Folder, len(entry.Project.Folders))
	for _, folder := range entry.Project.ForSharing().Folders {
		folders[folder.ID] = folder
	}
	for _, folderID := range entry.PendingFolderAdds {
		folder, exists := folders[folderID]
		id, matches := strings.CutPrefix(folderID, entry.Project.ID+"-")
		if !exists || !matches || !projects.ValidChangeID(id) {
			return errors.New("저장된 폴더 추가 정보를 읽을 수 없습니다")
		}
		if err := ws.engine.publishChange(id, projectChange{Folder: &folder}); err != nil {
			return err
		}
	}
	entry.PendingFolderAdds = nil
	if err := ws.store.Save(entry); err != nil {
		return err
	}
	ws.active = &entry
	return nil
}
