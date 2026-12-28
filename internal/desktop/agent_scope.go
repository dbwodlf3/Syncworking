package desktop

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Compare complete path components using portable case folding. Both scopes
// have already been normalized relative to the same shared folder root.
func intersectPaths(planned, claimed []string) []string {
	var overlaps []string
	for _, claim := range claimed {
		if matchesPlannedPath(planned, claim) {
			overlaps = append(overlaps, claim)
		}
	}
	return overlaps
}

func matchesPlannedPath(planned []string, claim string) bool {
	b := strings.ToLower(claim)
	for _, path := range planned {
		a := strings.ToLower(path)
		if a == "." || b == "." || a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
			return true
		}
	}
	return false
}

func (d *Desktop) checkScope(ctx context.Context, ws *taskWorkspace, scope, exclude string, conflictOffset int) (agentapi.ScopeResult, error) {
	planned := strings.Split(scope, "\n")
	matches := []agentapi.ScopeMatch{}
	add := func(match agentapi.ScopeMatch, claimed []string) {
		if match.Paths = intersectPaths(planned, claimed); len(match.Paths) > 0 {
			matches = append(matches, match)
		}
	}
	work, err := d.listWork(ws.entry)
	if err != nil {
		return agentapi.ScopeResult{}, err
	}
	tasks, err := work.tasks("working", ws.folder.ID)
	if err != nil {
		return agentapi.ScopeResult{}, err
	}
	for _, t := range tasks {
		if t.ID != exclude && t.PrivateEdit {
			add(agentapi.ScopeMatch{ID: t.ID, Kind: "task", Title: t.Title, Device: t.Device, InUnsharedWorktree: t.InUnsharedWorktree}, t.claims())
		}
	}
	session := d.handoffSession(ws)
	session.Entries = work.files
	jobs, err := session.List(ctx, handoff.Filter{})
	if err != nil {
		return agentapi.ScopeResult{}, err
	}
	for _, j := range jobs.Handoffs {
		if j.Status == "requested" || j.Status == "working" || j.Status == "issue" {
			add(agentapi.ScopeMatch{ID: j.ID, Kind: "handoff", Title: j.Title, Device: j.WorkerDevice}, j.OutputPaths)
		}
	}
	known := d.conflictsForWorkspace(ws)
	return agentapi.ScopeResult{Overlaps: matches, FileConflicts: known.inScope(planned, conflictOffset)}, nil
}

func (d *Desktop) agentCheckScope(w http.ResponseWriter, r *http.Request) {
	ws, ok := d.taskWorkspace(w, r)
	if !ok {
		return
	}
	var in agentapi.CheckScope
	if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &in) || in.ConflictOffset < 0 || (in.TaskID != "" && !projects.ValidID(in.TaskID)) {
		writeAgentError(w, http.StatusBadRequest, "invalid_task_scope")
		return
	}
	scope, _, ok := ws.taskScope(in.Paths)
	if !ok {
		writeAgentError(w, http.StatusBadRequest, "invalid_workspace_paths")
		return
	}
	result, err := d.checkScope(r.Context(), ws, scope, in.TaskID, in.ConflictOffset)
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
		return
	}
	writeAgentJSON(w, http.StatusOK, result)
}

func (d *Desktop) writeTaskResult(w http.ResponseWriter, r *http.Request, status int, ws *taskWorkspace, t AgentTask) {
	result := t.report(time.Now())
	if ws != nil && r.Method == http.MethodPut && t.Status == "working" && !t.Provisional {
		settings, _ := d.readSessionSettings(ws.entry.ID, ws.folder.ID)
		result.Delegation = &agentapi.SessionPolicy{FolderID: ws.folder.ID, Auto: settings.Auto && !t.Solo && !t.InUnsharedWorktree && decisionOf(d.projectManifestDir(ws.entry), t) != "solo", Limit: settings.Limit, Helpers: settings.Helpers}
		scope, err := d.checkScope(r.Context(), ws, t.Scope, t.ID, 0)
		if err != nil {
			writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
			return
		}
		result.Overlaps, result.FileConflicts = scope.Overlaps, scope.FileConflicts
	}
	writeAgentJSON(w, status, result)
}

func normalizeCheckpoint(ws *taskWorkspace, c *agentapi.Checkpoint) bool {
	if c == nil {
		return true
	}
	if ws == nil || len(c.NextStep) > 1024 || len(c.ChangedPaths) > 32 {
		return false
	}
	if len(c.ChangedPaths) > 0 {
		paths, _, ok := ws.taskScope(c.ChangedPaths)
		if !ok {
			return false
		}
		c.ChangedPaths = strings.Split(paths, "\n")
	}
	return true
}

func sameCheckpoint(a, b *agentapi.Checkpoint) bool {
	return a == b || (a != nil && b != nil && a.NextStep == b.NextStep && slices.Equal(a.ChangedPaths, b.ChangedPaths))
}
