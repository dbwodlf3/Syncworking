package desktop

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

type taskWorkspace struct {
	entry      projects.Entry
	folder     projects.Folder
	workingDir string
	relative   string
}

type workspaceError struct {
	status int
	code   string
}

// workspaceView is one reading of the project catalog and of the physical
// location of each registered folder.
type workspaceView struct {
	registry projects.Store
	catalog  projects.Catalog
	roots    []workspaceRoot
}

type workspaceRoot struct {
	registered string
	entry      projects.Entry
	folder     projects.Folder // With its physical path.
}

func (d *Desktop) workspaces() (*workspaceView, error) {
	view := &workspaceView{registry: d.registry().ResolvingOnce()}
	var err error
	if view.catalog, err = view.registry.Catalog(); err != nil {
		return nil, err
	}
	for _, entry := range view.catalog.Projects {
		for _, folder := range entry.Project.Folders {
			if !filepath.IsAbs(folder.Path) {
				continue
			}
			registered := filepath.Clean(folder.Path)
			if folder.Path, err = realpath.ResolveKeepingDrive(registered); err == nil {
				view.roots = append(view.roots, workspaceRoot{registered, entry, folder})
			}
		}
	}
	return view, nil
}

func (d *Desktop) resolveTaskWorkspace(path string) (*taskWorkspace, *workspaceError) {
	view, err := d.workspaces()
	if err != nil {
		return nil, &workspaceError{http.StatusInternalServerError, "project_library_unavailable"}
	}
	return view.resolve(path)
}

// Legacy catalogs may contain overlapping entries. Bind a client only when
// its folder belongs to one project.
func (v *workspaceView) resolve(path string) (*taskWorkspace, *workspaceError) {
	if !filepath.IsAbs(path) {
		return nil, &workspaceError{http.StatusBadRequest, "absolute_workspace_required"}
	}
	// Resolve only registered paths. A client may use the registered spelling
	// of a linked root or its physical name. Translate the longest matching
	// registered prefix before checking for overlapping shares.
	workdir := filepath.Clean(path)
	var prefixLength int
	for _, root := range v.roots {
		if relative, err := filepath.Rel(root.registered, path); err == nil && filepath.IsLocal(relative) && len(root.registered) > prefixLength {
			workdir = filepath.Join(root.folder.Path, relative)
			prefixLength = len(root.registered)
		}
	}
	var match *taskWorkspace
	for _, root := range v.roots {
		relative, err := filepath.Rel(root.folder.Path, workdir)
		if err != nil || !filepath.IsLocal(relative) || !isWorkspaceDirectory(root.folder.Path, relative) {
			continue
		}
		if match != nil {
			return nil, &workspaceError{http.StatusConflict, "ambiguous_workspace"}
		}
		match = &taskWorkspace{entry: root.entry, folder: root.folder, workingDir: path, relative: relative}
	}
	if match == nil {
		if len(v.catalog.Unreadable) != 0 {
			// The directory can belong to a project whose file is damaged.
			return nil, &workspaceError{http.StatusInternalServerError, "project_library_unavailable"}
		}
		return nil, &workspaceError{http.StatusForbidden, "workspace_not_shared"}
	}
	if err := v.registry.FolderOwnership(v.catalog, match.entry); err != nil {
		if errors.Is(err, projects.ErrFolderOwned) {
			return nil, &workspaceError{http.StatusConflict, "ambiguous_workspace"}
		}
		return nil, &workspaceError{http.StatusInternalServerError, "project_library_unavailable"}
	}
	return match, nil
}

// stillShared returns handoff.ErrUnbound once the folder of ws is not registered
// at its place any more, and any other error if this cannot be told right now.
func (d *Desktop) stillShared(ws *taskWorkspace) error {
	view, err := d.workspaces()
	if err != nil {
		return err
	}
	current, problem := view.resolve(ws.workingDir)
	switch {
	case problem == nil && current.entry.ID == ws.entry.ID && current.folder.ID == ws.folder.ID &&
		current.folder.Path == ws.folder.Path && current.relative == ws.relative:
		return nil
	case problem == nil, problem.status == http.StatusConflict:
		return handoff.ErrUnbound
	case view.registered(ws):
		return nil
	case slices.ContainsFunc(view.catalog.Unreadable, func(p projects.UnreadableProject) bool { return p.ID == ws.entry.ID }):
		return errors.New("the project's file cannot be read right now")
	}
	return handoff.ErrUnbound
}

// registered finds the folder of ws at its place. While its drive is away, the
// path leads nowhere, and the folder is still the same.
func (v *workspaceView) registered(ws *taskWorkspace) bool {
	before, _ := ws.entry.Project.FolderByID(ws.folder.ID)
	for _, entry := range v.catalog.Projects {
		if folder, ok := entry.Project.FolderByID(ws.folder.ID); ok && entry.ID == ws.entry.ID && folder.Path == before.Path {
			physical, err := realpath.ResolveKeepingDrive(folder.Path)
			return err != nil || physical == ws.folder.Path
		}
	}
	return false
}

// File operations on the supplied directory name stay inside the registered
// root. Physical directory components give tasks and artifacts a stable scope.
func isWorkspaceDirectory(folder, relative string) bool {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return false
	}
	defer root.Close()
	for part := relative; ; part = filepath.Dir(part) {
		info, err := root.Lstat(part)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		if part == "." {
			return true
		}
	}
}

func (d *Desktop) taskWorkspace(w http.ResponseWriter, r *http.Request) (*taskWorkspace, bool) {
	match, problem := d.resolveTaskWorkspace(r.URL.Query().Get("workspace"))
	if problem != nil {
		writeAgentError(w, problem.status, problem.code)
		return nil, false
	}
	if r.PathValue("folder") != "" && (match.entry.ID != r.PathValue("id") || match.folder.ID != r.PathValue("folder")) {
		writeAgentError(w, http.StatusForbidden, "workspace_not_shared")
		return nil, false
	}
	return match, true
}

func (d *Desktop) agentResolveWorkspace(w http.ResponseWriter, r *http.Request) {
	if workspace, ok := d.taskWorkspace(w, r); ok {
		if id := r.Header.Get("X-Syncworking-Folder"); id == "" || id == workspace.folder.ID {
			d.recordAgentContact(workspace, r.Header.Get("X-Syncworking-Client"), r.Header.Get("X-Syncworking-Contact"))
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{"project_id": workspace.entry.ID, "folder_id": workspace.folder.ID,
			"folder_peer_secret": d.supportsPeerSecrets(), "folder_peer_run": d.supportsPeerRuns(),
			"folder_inbox": true, "folder_conflicts": true, "folder_peer_desktop": d.peerViewer != nil && d.supervisedGuest == nil, "folder_peer_ssh": d.supportsPeerSSH()})
	}
}

func (d *Desktop) taskRequestTarget(w http.ResponseWriter, r *http.Request) (projects.Entry, *taskWorkspace, bool) {
	if r.PathValue("folder") == "" {
		entry, ok := d.agentProjectEntry(w, r.PathValue("id"))
		return entry, nil, ok
	}
	target, ok := d.taskWorkspace(w, r)
	if !ok {
		return projects.Entry{}, nil, false
	}
	return target.entry, target, true
}

// localPath turns a path relative to the agent's working directory into one that
// is relative to the shared folder.
func (ws *taskWorkspace) localPath(path string) (string, bool) {
	path = filepath.ToSlash(path)
	if !fs.ValidPath(path) || strings.ContainsAny(path, `\:`) || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return "", false
	}
	local, err := filepath.Localize(path)
	return filepath.Join(ws.relative, local), err == nil
}

// taskScope returns the paths below the shared folder that an agent has named
// relative to its working directory. It also tells whether the agent works on
// them in a Git worktree that is not shared.
func (ws *taskWorkspace) taskScope(paths []string) (scope string, worktree, ok bool) {
	if len(paths) == 0 {
		return "", false, false
	}
	root, err := os.OpenRoot(ws.folder.Path)
	if err != nil {
		return "", false, false
	}
	defer root.Close()
	var relative []string
	for _, path := range paths {
		local, ok := ws.localPath(path)
		if !ok {
			return "", false, false
		}
		local, moved := inMainCheckout(root, local)
		if !projects.ValidPlannedPath(root, local) {
			return "", false, false
		}
		worktree = worktree || moved
		relative = append(relative, filepath.ToSlash(local))
	}
	slices.Sort(relative)
	scope = strings.Join(slices.Compact(relative), "\n")
	return scope, worktree, len(scope) <= 1024
}
