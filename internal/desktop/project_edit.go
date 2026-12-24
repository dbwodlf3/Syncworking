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
			entry.Project.SetDisplayName(name)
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
	moveID   string // A shared folder whose directory on this PC is now path.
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

// changeFolder saves an edit together with a note for the other devices, and
// publishes it once the engine follows. An interruption then only delays them.
func (ws *App) changeFolder(id string, edit folderEdit, profileRoot string) (DesktopState, error) {
	previous, err := ws.entryForFolderEdit(id)
	if err != nil {
		return DesktopState{}, err
	}
	release, err := ws.store.LockFolderChanges()
	if err != nil {
		return DesktopState{}, err
	}
	defer release()
	entry := previous
	entry.Project.Folders = slices.Clone(previous.Project.Folders)
	chosen, err := ws.prepareFolderEdit(&entry, edit)
	if err != nil {
		return DesktopState{}, err
	}
	failed := func(err error) (DesktopState, error) {
		if edit.name != "" {
			ws.store.DiscardFolders(entry, entry.Project.Folders[len(previous.Project.Folders):])
		}
		return DesktopState{}, err
	}
	if err := ws.store.CheckFolderOwnership(entry.ID, entry.Project.Folders); err != nil {
		return failed(err)
	}
	if chosen != "" {
		if err := checkChosenFolder(entry.Project.Folders, chosen, profileRoot); err != nil {
			return failed(err)
		}
	}
	if edit.moveID != "" {
		if err := chooseDirectory(projectProfilePath(profileRoot, entry.Role, entry.ID), edit.moveID, edit.path); err != nil {
			return failed(err)
		}
	}
	if err := ws.store.Save(entry); err != nil {
		return failed(err)
	}
	if ws.active == nil {
		return DesktopState{Entry: &entry}, nil
	}
	if err := ws.engine.configure(entry.Project); err != nil {
		if restoreErr := ws.store.Save(previous); restoreErr != nil {
			ws.stopLocked()
			return DesktopState{}, errors.Join(err, restoreErr)
		}
		return failed(ws.rollbackFolders(err, previous.Project))
	}
	ws.active = &entry
	ws.updateInvitation(entry.Project)
	_ = ws.completeFolderChanges() // The next refresh tries again and reports the failure.
	return ws.knownState()
}

// Called while holding the folder ownership lock. A failed configuration
// can have reached Syncthing even when its response never reached us.
// Do not release that lock with unregistered folders still syncing.
func (ws *App) rollbackFolders(cause error, previous projects.Project) error {
	if err := ws.engine.configure(previous); err != nil {
		ws.stopLocked()
		return errors.Join(cause, err)
	}
	return cause
}

// The previous entry stays live until the edit succeeds. Clone only the
// collections affected by a confirmed removal.
func dropFolderBindings(entry *projects.Entry, removed map[string]bool) bool {
	if len(removed) == 0 {
		return false
	}
	var local, git bool
	entry.LocalFolders, local = withoutRemovedFolders(entry.LocalFolders, removed)
	entry.GitFolders, git = withoutRemovedFolders(entry.GitFolders, removed)
	isRemoved := func(id string) bool { return removed[id] }
	if slices.ContainsFunc(entry.PendingFolderAdds, isRemoved) {
		entry.PendingFolderAdds = slices.DeleteFunc(slices.Clone(entry.PendingFolderAdds), isRemoved)
		return true
	}
	return local || git
}

func withoutRemovedFolders[T any](bindings map[string]T, removed map[string]bool) (map[string]T, bool) {
	changed := false
	for id := range bindings {
		if removed[id] {
			if !changed {
				bindings = maps.Clone(bindings)
				changed = true
			}
			delete(bindings, id)
		}
	}
	return bindings, changed
}

// prepareFolderEdit returns the ID of a folder whose directory was chosen now.
func (ws *App) prepareFolderEdit(entry *projects.Entry, edit folderEdit) (chosen string, err error) {
	if edit.removeID != "" {
		index := slices.IndexFunc(entry.Project.Folders, func(folder projects.Folder) bool { return folder.ID == edit.removeID })
		if index < 0 {
			return "", errors.New("제외할 폴더가 프로젝트에 없습니다")
		}
		entry.Project.Folders = slices.Delete(entry.Project.Folders, index, index+1)
		dropFolderBindings(entry, map[string]bool{edit.removeID: true})
		entry.PendingFolderRemoves = append(slices.Clip(entry.PendingFolderRemoves), edit.removeID)
		return "", nil
	}
	if edit.name == "" && strings.TrimSpace(edit.path) == "" {
		return "", errors.New("추가할 폴더를 선택하세요")
	}
	if edit.moveID != "" {
		index := slices.IndexFunc(entry.Project.Folders, func(folder projects.Folder) bool { return folder.ID == edit.moveID })
		if index < 0 {
			return "", errors.New("위치를 바꿀 폴더가 프로젝트에 없습니다")
		}
		// Paths stay on this PC, so the other devices have nothing to learn.
		entry.Project.Folders[index].Path = edit.path
		if entry.LocalFolders[edit.moveID] != "" {
			entry.LocalFolders = maps.Clone(entry.LocalFolders)
			entry.LocalFolders[edit.moveID] = edit.path
		}
		return edit.moveID, nil
	}
	if len(entry.Project.Folders) >= projects.MaxFolders {
		return "", projects.ErrTooManyFolders
	}
	changeID, err := projects.NewChangeID()
	if err != nil {
		return "", err
	}
	folder := projects.Folder{ID: entry.Project.ID + "-" + changeID, Name: edit.name, Path: edit.path}
	if folder.Name == "" {
		folder.Name = filepath.Base(edit.path)
	}
	entry.Project.Folders = append(entry.Project.Folders, folder)
	if err := entry.Project.Validate(); err != nil {
		return "", err
	}
	local := &entry.Project.Folders[len(entry.Project.Folders)-1]
	if edit.name != "" {
		if err := ws.store.AssignFolderPath(entry, local); err != nil {
			return "", err
		}
	}
	entry.LocalFolders = maps.Clone(entry.LocalFolders)
	if entry.LocalFolders == nil {
		entry.LocalFolders = make(map[string]string)
	}
	entry.LocalFolders[folder.ID] = local.Path
	entry.PendingFolderAdds = append(slices.Clip(entry.PendingFolderAdds), folder.ID)
	return folder.ID, nil
}

// completeFolderChanges tells the other devices about saved folder edits.
func (ws *App) completeFolderChanges() error {
	entry := *ws.active
	if len(entry.PendingFolderAdds)+len(entry.PendingFolderRemoves) == 0 {
		return nil
	}
	shared := entry.Project.ForSharing()
	for _, folderID := range entry.PendingFolderAdds {
		if folder, exists := shared.FolderByID(folderID); exists {
			id := strings.TrimPrefix(folderID, entry.Project.ID+"-")
			if err := ws.engine.publishChange(id, projectChange{Folder: &folder}); err != nil {
				return err
			}
		}
	}
	for _, folderID := range entry.PendingFolderRemoves {
		if err := ws.engine.publishChange(removalID(folderID), projectChange{RemoveID: folderID}); err != nil {
			return err
		}
	}
	entry.PendingFolderAdds, entry.PendingFolderRemoves = nil, nil
	if err := ws.store.Save(entry); err != nil {
		return err
	}
	ws.active = &entry
	return nil
}
