package desktop

import (
	"errors"
	"maps"
	"slices"

	"github.com/dbwodlf3/Syncworking/internal/gitrepo"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func (d *Desktop) InspectGitCheckout(path string) (gitrepo.Checkout, error) {
	return gitrepo.Inspect(path)
}

func (d *Desktop) SaveGitFolder(id, folderID, path, remote, branch string) error {
	binding, err := gitrepo.NewBinding(path, remote, branch)
	if err != nil {
		return err
	}
	return d.saveGitFolder(id, folderID, &binding)
}

func (d *Desktop) RemoveGitFolder(id, folderID string) error {
	return d.saveGitFolder(id, folderID, nil)
}

func (d *Desktop) saveGitFolder(id, folderID string, binding *gitrepo.Binding) error {
	ws, unlock := d.lockProject(id)
	defer unlock()
	return ws.saveGitFolder(id, folderID, binding)
}

func (ws *App) saveGitFolder(id, folderID string, binding *gitrepo.Binding) error {
	release, err := ws.store.LockFolderChanges()
	if err != nil {
		return err
	}
	defer release()
	entry, err := ws.store.Read(id)
	if err != nil {
		return err
	}
	if !hasProjectFolder(entry, folderID) {
		return errors.New("프로젝트 폴더를 찾을 수 없습니다")
	}
	if entry.GitFolders == nil {
		entry.GitFolders = make(map[string]gitrepo.Binding)
	}
	if binding == nil {
		delete(entry.GitFolders, folderID)
	} else {
		entry.GitFolders[folderID] = *binding
	}
	if err := ws.store.Save(entry); err != nil {
		return err
	}
	if ws.active != nil {
		ws.active.GitFolders = maps.Clone(entry.GitFolders)
	}
	return nil
}

func hasProjectFolder(entry projects.Entry, folderID string) bool {
	return slices.ContainsFunc(entry.Project.Folders, func(folder projects.Folder) bool { return folder.ID == folderID })
}

func (d *Desktop) PullGitFolder(id, folderID string) (string, error) {
	return d.runGitFolder(id, folderID, false)
}

func (d *Desktop) PushGitFolder(id, folderID string) (string, error) {
	return d.runGitFolder(id, folderID, true)
}

func (d *Desktop) runGitFolder(id, folderID string, push bool) (string, error) {
	entry, err := d.registry().Read(id)
	if err != nil {
		return "", err
	}
	binding, ok := entry.GitFolders[folderID]
	if !ok || !hasProjectFolder(entry, folderID) {
		return "", errors.New("이 폴더에 Git 공동 저장소를 먼저 연결하세요")
	}
	if err := d.registry().CheckFolderOwnership(id, []projects.Folder{{Path: binding.Path}}); err != nil {
		return "", err
	}
	return d.gitOperations.Transfer(binding, push)
}
