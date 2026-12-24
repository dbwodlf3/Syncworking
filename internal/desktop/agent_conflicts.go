package desktop

import (
	"path"
	"path/filepath"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/conflicts"
)

const conflictPairsPerPage = 20

type workspaceConflictScan struct {
	files       conflicts.List
	status      conflicts.ScanStatus
	directory   string // Registered spelling of the agent's working directory.
	scopePrefix string // Task scopes are relative to the registered folder root.
}

func (d *Desktop) conflictsForWorkspace(ws *taskWorkspace) workspaceConflictScan {
	registered, _ := ws.entry.Project.FolderByID(ws.folder.ID)
	snapshot, _ := d.conflictSnapshot(ws.entry.ID)
	files, status := snapshot.ForFolder(registered, ws.folder.Path)
	return workspaceConflictScan{
		files: files, status: status,
		directory: filepath.Join(registered.Path, ws.relative), scopePrefix: filepath.ToSlash(ws.relative),
	}
}

func (scan workspaceConflictScan) relativePath(absolute string) (string, bool) {
	relative, err := filepath.Rel(scan.directory, absolute)
	return filepath.ToSlash(relative), err == nil && filepath.IsLocal(relative)
}

func (scan workspaceConflictScan) inScope(planned []string, offset int) *agentapi.ScopeConflicts {
	result := &agentapi.ScopeConflicts{Status: scan.status, Pairs: []agentapi.ConflictPair{}}
	for _, file := range scan.files {
		original, ok := scan.relativePath(file.Original)
		if !ok {
			continue
		}
		matchesOriginal := matchesPlannedPath(planned, path.Join(scan.scopePrefix, original))
		for _, copyPath := range file.Copies {
			copyName, ok := scan.relativePath(copyPath)
			if !ok || (!matchesOriginal && !matchesPlannedPath(planned, path.Join(scan.scopePrefix, copyName))) {
				continue
			}
			if result.Total >= offset && len(result.Pairs) < conflictPairsPerPage {
				result.Pairs = append(result.Pairs, agentapi.ConflictPair{Original: original, Copy: copyName, OriginalMissing: file.Missing})
			}
			result.Total++
		}
	}
	if next := offset + len(result.Pairs); next < result.Total {
		result.NextOffset = next
	}
	return result
}

// Return the scanner's own paths, including their actual spelling on disk.
func (scan workspaceConflictScan) resolve(pair agentapi.ConflictPair) (agentapi.ConflictPair, bool) {
	for _, file := range scan.files {
		original, ok := scan.relativePath(file.Original)
		if !ok || pair.Original != original {
			continue
		}
		for _, copyPath := range file.Copies {
			if name, ok := scan.relativePath(copyPath); ok && pair.Copy == name {
				return agentapi.ConflictPair{Original: file.Original, Copy: copyPath}, true
			}
		}
	}
	return agentapi.ConflictPair{}, false
}
