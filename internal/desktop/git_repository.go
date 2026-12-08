package desktop

import (
	"errors"
	"maps"

	"github.com/dbwodlf3/Syncworking/internal/gitrepo"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func (d *Desktop) gitClient() (gitrepo.Client, error) {
	roots, err := d.registeredProgramRoots()
	if err != nil {
		return gitrepo.Client{}, err
	}
	return gitrepo.Find(roots)
}

func (d *Desktop) InspectGitCheckout(path string) (gitrepo.Checkout, error) {
	client, err := d.gitClient()
	if err != nil {
		return gitrepo.Checkout{}, err
	}
	return client.Inspect(path)
}

func (d *Desktop) SaveGitFolder(id, folderID, path, remote, branch string) error {
	client, err := d.gitClient()
	if err != nil {
		return err
	}
	binding, err := client.NewBinding(path, remote, branch)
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
	if _, exists := entry.Project.FolderByID(folderID); !exists {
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
	binding, bound := entry.GitFolders[folderID]
	if _, exists := entry.Project.FolderByID(folderID); !exists || !bound {
		return "", errors.New("이 폴더에 Git 공동 저장소를 먼저 연결하세요")
	}
	if err := d.registry().CheckFolderOwnership(id, []projects.Folder{{Path: binding.Path}}); err != nil {
		return "", err
	}
	client, err := d.gitClient()
	if err != nil {
		return "", err
	}
	return d.gitOperations.Transfer(client, binding, push)
}
