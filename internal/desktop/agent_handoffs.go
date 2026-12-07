package desktop

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func (d *Desktop) registerHandoffRoutes(mux *http.ServeMux) {
	const handoffs = "POST /api/v1/projects/{id}/folders/{folder}/handoffs/"
	mux.HandleFunc(handoffs+handoff.AdvertiseWorkerTool, handoffEndpoint(d, (*handoff.Session).Advertise))
	mux.HandleFunc(handoffs+handoff.ListWorkersTool, handoffEndpoint(d, (*handoff.Session).ListWorkers))
	mux.HandleFunc(handoffs+handoff.RequestHandoffTool, handoffEndpoint(d, (*handoff.Session).Request))
	mux.HandleFunc(handoffs+handoff.ListHandoffsTool, handoffEndpoint(d, (*handoff.Session).List))
	mux.HandleFunc(handoffs+handoff.GetHandoffTool, handoffEndpoint(d, (*handoff.Session).Lookup))
	mux.HandleFunc(handoffs+handoff.ReportHandoffTool, handoffEndpoint(d, (*handoff.Session).Report))
	mux.HandleFunc(handoffs+handoff.ReplyHandoffTool, handoffEndpoint(d, (*handoff.Session).Reply))
}

func (d *Desktop) handoffSession(ws *taskWorkspace) *handoff.Session {
	catalog := handoff.OpenCatalog(d.projectManifestDir(ws.entry), ws.folder.ID)
	return catalog.Bind(ws.folder.Path, ws.relative, &d.agentMu, d.activityDeviceName, func() bool {
		current, problem := d.resolveTaskWorkspace(ws.workingDir)
		return problem == nil && current.entry.ID == ws.entry.ID && current.folder.ID == ws.folder.ID &&
			current.folder.Path == ws.folder.Path && current.relative == ws.relative
	})
}

func handoffEndpoint[In, Out any](d *Desktop, handle func(*handoff.Session, context.Context, In) (Out, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ws, ok := d.taskWorkspace(w, r)
		if !ok {
			return
		}
		var input In
		if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &input) {
			writeAgentError(w, http.StatusBadRequest, "invalid_handoff_body")
			return
		}
		// Hashing large artifacts is cancellable and may outlast the metadata
		// API's ordinary response deadline.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		s := d.handoffSession(ws)
		result, err := handle(s, r.Context(), input)
		if err != nil {
			var problem *handoff.Rejection
			if errors.As(err, &problem) {
				writeAgentJSON(w, handoffStatus(problem.Kind), map[string]string{"error": "handoff_rejected", "message": problem.Message})
			} else {
				writeAgentError(w, http.StatusInternalServerError, "handoff_store_unavailable")
			}
			return
		}
		writeAgentJSON(w, http.StatusOK, result)
	}
}

func handoffStatus(kind handoff.RejectionKind) int {
	switch kind {
	case handoff.Invalid:
		return http.StatusBadRequest
	case handoff.Conflict:
		return http.StatusConflict
	case handoff.Missing:
		return http.StatusNotFound
	case handoff.FolderChanged:
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}

func (d *Desktop) agentProjectHandoffs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := d.agentProjectEntry(w, id); !ok {
		return
	}
	rows, err := d.ProjectHandoffs(id)
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "handoff_store_unavailable")
		return
	}
	writeAgentJSON(w, http.StatusOK, map[string]any{"project_id": id, "handoffs": rows})
}

// ProjectHandoffs supplies the selected desktop project's read-only task list.
// It reads synced metadata without opening or hashing any artifacts.
func (d *Desktop) ProjectHandoffs(id string) ([]handoff.Summary, error) {
	entry, err := d.registry().Read(id)
	if err != nil {
		return nil, err
	}
	result := []handoff.Summary{}
	directory := d.projectManifestDir(entry)
	for _, folder := range entry.Project.Folders {
		if !filepath.IsAbs(folder.Path) {
			continue
		}
		catalog := handoff.OpenCatalog(directory, folder.ID)
		list, err := catalog.List(context.Background(), handoff.Filter{})
		if err != nil {
			return nil, err
		}
		result = append(result, list.Handoffs...)
	}
	return result, nil
}
