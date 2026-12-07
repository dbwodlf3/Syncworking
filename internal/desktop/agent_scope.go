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
		b := strings.ToLower(claim)
		for _, path := range planned {
			a := strings.ToLower(path)
			if a == "." || b == "." || a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
				overlaps = append(overlaps, claim)
				break
			}
		}
	}
	return overlaps
}

func (d *Desktop) scopeMatches(ctx context.Context, ws *taskWorkspace, scope, exclude string) ([]agentapi.ScopeMatch, error) {
	planned := strings.Split(scope, "\n")
	matches := []agentapi.ScopeMatch{}
	add := func(id, kind, title, device string, claimed []string) {
		if paths := intersectPaths(planned, claimed); len(paths) > 0 {
			matches = append(matches, agentapi.ScopeMatch{ID: id, Kind: kind, Title: title, Device: device, Paths: paths})
		}
	}
	tasks, err := d.readProjectTasks(ws.entry, "working", ws.folder.ID)
	if err != nil {
		return nil, err
	}
	for _, t := range tasks {
		if t.ID != exclude && t.PrivateEdit && !t.Provisional {
			add(t.ID, "task", t.Title, t.Device, strings.Split(t.Scope, "\n"))
		}
	}
	jobs, err := d.handoffSession(ws).List(ctx, handoff.Filter{})
	if err != nil {
		return nil, err
	}
	for _, j := range jobs.Handoffs {
		if j.Status == "requested" || j.Status == "working" || j.Status == "issue" {
			add(j.ID, "handoff", j.Title, j.WorkerDevice, j.OutputPaths)
		}
	}
	return matches, nil
}

func (d *Desktop) agentCheckScope(w http.ResponseWriter, r *http.Request) {
	ws, ok := d.taskWorkspace(w, r)
	if !ok {
		return
	}
	var in agentapi.CheckScope
	if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &in) || (in.TaskID != "" && !projects.ValidID(in.TaskID)) {
		writeAgentError(w, http.StatusBadRequest, "invalid_task_scope")
		return
	}
	scope, ok := ws.taskScope(in.Paths)
	if !ok {
		writeAgentError(w, http.StatusBadRequest, "invalid_task_scope")
		return
	}
	overlaps, err := d.scopeMatches(r.Context(), ws, scope, in.TaskID)
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
		return
	}
	writeAgentJSON(w, http.StatusOK, agentapi.ScopeResult{Overlaps: overlaps})
}

func (d *Desktop) writeTaskResult(w http.ResponseWriter, r *http.Request, status int, ws *taskWorkspace, t AgentTask) {
	result := t.report(time.Now())
	if ws != nil && r.Method == http.MethodPut && t.Status == "working" && !t.Provisional {
		matches, err := d.scopeMatches(r.Context(), ws, t.Scope, t.ID)
		if err != nil {
			writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
			return
		}
		result.Overlaps = matches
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
		paths, ok := ws.taskScope(c.ChangedPaths)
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
