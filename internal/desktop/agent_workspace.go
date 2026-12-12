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

	"github.com/dbwodlf3/Syncworking/internal/projects"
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

// Legacy catalogs may contain overlapping entries. Bind a client only when
// its folder belongs to one project.
func (d *Desktop) resolveTaskWorkspace(path string) (*taskWorkspace, *workspaceError) {
	if !filepath.IsAbs(path) {
		return nil, &workspaceError{http.StatusBadRequest, "absolute_workspace_required"}
	}
	entries, err := d.registry().Projects()
	if err != nil {
		return nil, &workspaceError{http.StatusInternalServerError, "project_library_unavailable"}
	}
	// Resolve only registered paths. A client may use the registered spelling
	// of a linked root or its physical name. Translate the longest matching
	// registered prefix before checking for overlapping shares.
	workdir := filepath.Clean(path)
	var roots []taskWorkspace
	var prefixLength int
	for _, entry := range entries {
		for _, folder := range entry.Project.Folders {
			if !filepath.IsAbs(folder.Path) {
				continue
			}
			registered := filepath.Clean(folder.Path)
			root, err := filepath.EvalSymlinks(registered)
			if err != nil {
				continue
			}
			if relative, err := filepath.Rel(registered, path); err == nil && filepath.IsLocal(relative) && len(registered) > prefixLength {
				workdir = filepath.Join(root, relative)
				prefixLength = len(registered)
			}
			folder.Path = root
			roots = append(roots, taskWorkspace{entry: entry, folder: folder, workingDir: path})
		}
	}
	var match *taskWorkspace
	for i := range roots {
		ws := &roots[i]
		relative, err := filepath.Rel(ws.folder.Path, workdir)
		if err != nil || !filepath.IsLocal(relative) || !isWorkspaceDirectory(ws.folder.Path, relative) {
			continue
		}
		if match != nil {
			return nil, &workspaceError{http.StatusConflict, "ambiguous_workspace"}
		}
		ws.relative = relative
		match = ws
	}
	if match == nil {
		return nil, &workspaceError{http.StatusForbidden, "workspace_not_shared"}
	}
	if err := d.registry().FolderOwnership(entries, match.entry); err != nil {
		if errors.Is(err, projects.ErrFolderOwned) {
			return nil, &workspaceError{http.StatusConflict, "ambiguous_workspace"}
		}
		return nil, &workspaceError{http.StatusInternalServerError, "project_library_unavailable"}
	}
	return match, nil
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
			"folder_peer_secret": d.supportsPeerSecrets(),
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

func (ws *taskWorkspace) taskScope(paths []string) (string, bool) {
	if len(paths) == 0 {
		return "", false
	}
	root, err := os.OpenRoot(ws.folder.Path)
	if err != nil {
		return "", false
	}
	defer root.Close()
	var relative []string
	for _, path := range paths {
		if !fs.ValidPath(path) || strings.ContainsAny(path, `\:`) || strings.IndexFunc(path, unicode.IsControl) >= 0 {
			return "", false
		}
		local, err := filepath.Localize(path)
		if err != nil {
			return "", false
		}
		local = filepath.Join(ws.relative, local)
		if !projects.ValidPlannedPath(root, local) {
			return "", false
		}
		relative = append(relative, filepath.ToSlash(local))
	}
	slices.Sort(relative)
	scope := strings.Join(slices.Compact(relative), "\n")
	return scope, len(scope) <= 1024
}
