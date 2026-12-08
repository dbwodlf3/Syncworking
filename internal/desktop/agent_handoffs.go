package desktop

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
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
	mux.HandleFunc(handoffs+handoff.OpenAppTool, handoffEndpoint(d, (*handoff.Session).OpenApp))
	mux.HandleFunc(handoffs+handoff.RunAppTool, handoffEndpoint(d, (*handoff.Session).RunApp))
	mux.HandleFunc(handoffs+handoff.GetAppTool, handoffEndpoint(d, (*handoff.Session).GetApp))
	mux.HandleFunc(handoffs+handoff.StopAppTool, handoffEndpoint(d, (*handoff.Session).StopApp))
}

func (d *Desktop) handoffSession(ws *taskWorkspace) *handoff.Session {
	manifestDir := d.projectManifestDir(ws.entry)
	catalog := handoff.OpenCatalog(manifestDir, ws.folder.ID)
	session := catalog.Bind(ws.folder.Path, ws.relative, &d.agentMu, d.activityDeviceName, func() bool {
		current, problem := d.resolveTaskWorkspace(ws.workingDir)
		return problem == nil && current.entry.ID == ws.entry.ID && current.folder.ID == ws.folder.ID &&
			current.folder.Path == ws.folder.Path && current.relative == ws.relative
	})
	session.SharedPaths = d.registeredProgramRoots
	workerEngine := func() *syncEngine {
		app := d.supervisedGuest
		if app == nil {
			app = d.lookup(ws.entry.ID)
		}
		if app == nil {
			return nil
		}
		return app.engine
	}
	session.LocalDeviceID = func() string {
		engine := workerEngine()
		if engine == nil {
			return ""
		}
		engine.mu.Lock()
		defer engine.mu.Unlock()
		if s := engine.active; s != nil && s.projectID == ws.entry.Project.ID && s.manifestDir == manifestDir {
			return s.deviceID
		}
		return ""
	}
	session.ConnectedDevices = func() (map[string]bool, error) {
		engine := workerEngine()
		if engine == nil {
			return nil, nil
		}
		return engine.connectedWorkerDevices(ws.entry.Project.ID, manifestDir)
	}
	session.Published = func(root, relative string) {
		// Sync hints are optional while the desktop is changing projects.
		app := d.supervisedGuest
		if app == nil {
			if !d.mu.TryLock() {
				return
			}
			app = d.sessions[ws.entry.ID]
			d.mu.Unlock()
		}
		if app == nil || app.engine == nil || !app.engine.mu.TryLock() {
			return
		}
		engine := app.engine.active
		app.engine.mu.Unlock()
		if engine == nil || engine.done == nil || engine.projectID != ws.entry.Project.ID || engine.manifestDir != manifestDir {
			return
		}
		folderID := ws.folder.ID
		if root == manifestDir {
			folderID = ws.entry.Project.ID + "-manifest"
		}
		engine.scanHandoff(folderID, relative)
	}
	return session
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
		for i := range list.Handoffs {
			row := &list.Handoffs[i]
			if strings.HasPrefix(row.Service, "app.") && !row.AppStopping && row.Status != "completed" && row.Status != "declined" && catalog.CanStopApp(row.ID) {
				row.StopFolder = folder.ID
			}
		}
		result = append(result, list.Handoffs...)
	}
	return result, nil
}

func (d *Desktop) StopProjectAppSession(projectID, folderID, sessionID string) error {
	entry, err := d.registry().Read(projectID)
	if err != nil {
		return err
	}
	folder, ok := entry.Project.FolderByID(folderID)
	if !ok {
		return errors.New("the shared folder is unavailable")
	}
	ws, problem := d.resolveTaskWorkspace(folder.Path)
	if problem != nil || ws.entry.ID != projectID || ws.folder.ID != folderID {
		return errors.New("the shared folder registration changed")
	}
	return d.handoffSession(ws).StopLocalApp(sessionID)
}
