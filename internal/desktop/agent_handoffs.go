package desktop

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func (d *Desktop) registerHandoffRoutes(mux *http.ServeMux) {
	const handoffs = "POST /api/v1/projects/{id}/folders/{folder}/handoffs/"
	mux.HandleFunc(handoffs+handoff.AdvertiseWorkerTool, handoffEndpoint(d, (*handoff.Session).Advertise))
	mux.HandleFunc(handoffs+handoff.ListWorkersTool, handoffEndpoint(d, (*handoff.Session).ListWorkers))
	mux.HandleFunc(handoffs+handoff.RequestHandoffTool, handoffEndpoint(d, (*handoff.Session).Request))
	mux.HandleFunc(handoffs+handoff.ListHandoffsTool, handoffEndpoint(d, listFolderHandoffs))
	mux.HandleFunc(handoffs+handoff.GetHandoffTool, handoffEndpoint(d, (*handoff.Session).Lookup))
	mux.HandleFunc(handoffs+handoff.ReportHandoffTool, handoffEndpoint(d, (*handoff.Session).Report))
	mux.HandleFunc(handoffs+handoff.ReplyHandoffTool, handoffEndpoint(d, (*handoff.Session).Reply))
	mux.HandleFunc(handoffs+handoff.CancelHandoffTool, handoffEndpoint(d, (*handoff.Session).Cancel))
	mux.HandleFunc(handoffs+handoff.OpenAppTool, handoffEndpoint(d, (*handoff.Session).OpenApp))
	mux.HandleFunc(handoffs+handoff.RunAppTool, handoffEndpoint(d, (*handoff.Session).RunApp))
	mux.HandleFunc(handoffs+handoff.GetAppTool, handoffEndpoint(d, (*handoff.Session).GetApp))
	mux.HandleFunc(handoffs+handoff.StopAppTool, handoffEndpoint(d, (*handoff.Session).StopApp))
}

// listFolderHandoffs shows open requests first, like the other lists for agents.
func listFolderHandoffs(s *handoff.Session, ctx context.Context, in agentapi.HandoffFilter) (agentapi.HandoffList, error) {
	var page agentapi.HandoffList
	list, err := s.List(ctx, in.Filter)
	if err != nil {
		return page, err
	}
	slices.SortStableFunc(list.Handoffs, func(a, b handoff.Summary) int { return openFirst(finishedHandoff(a), finishedHandoff(b)) })
	var ok bool
	if page.Handoffs, page.ListRange, ok = agentapi.Page(list.Handoffs, in.ListPage); !ok {
		return page, &handoff.Rejection{Kind: handoff.Invalid, Message: errListRange.Error()}
	}
	return page, nil
}

func (d *Desktop) handoffSession(ws *taskWorkspace) *handoff.Session {
	manifestDir := d.projectManifestDir(ws.entry)
	catalog := handoff.OpenCatalog(manifestDir, ws.folder.ID)
	session := catalog.Bind(ws.folder.Path, ws.relative, &d.agentMu, d.activityDeviceName, func() error { return d.stillShared(ws) })
	session.SharedPaths = d.registeredProgramRoots
	session.State = d.stateDir
	session.LocalDeviceID = func() string {
		engine := d.projectEngine(ws.entry.ID)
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
		engine := d.projectEngine(ws.entry.ID)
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
		} else if engine.replaced(ws.folder) {
			return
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
				writeAgentRefusal(w, handoffStatus(problem.Kind), "handoff_rejected", problem.Message)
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
	entry, ok := d.agentProjectEntry(w, r.PathValue("id"))
	if !ok {
		return
	}
	rows, err := d.projectHandoffs(entry)
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "handoff_store_unavailable")
		return
	}
	writeListPage(w, r, entry.ID, "handoffs", rows)
}

// CancelAgentHandoff ends a request, for the PC that sent it or the one that
// runs it. A running program or app session ends with its helpers.
func (d *Desktop) CancelAgentHandoff(projectID, folderID, requestID string) error {
	entry, err := d.registry().Read(projectID)
	if err != nil {
		return err
	}
	folder, ok := entry.Project.FolderByID(folderID)
	if !ok {
		return errors.New("현재 프로젝트의 공유 폴더를 선택하세요")
	}
	ws, problem := d.resolveTaskWorkspace(folder.Path)
	if problem != nil || ws.entry.ID != projectID || ws.folder.ID != folderID {
		return errors.New("폴더를 찾을 수 없습니다. 드라이브 연결과 경로를 확인하세요")
	}
	err = d.handoffSession(ws).CancelLocal(requestID)
	var rejection *handoff.Rejection
	if !errors.As(err, &rejection) {
		return err
	}
	if rejection.Kind == handoff.Missing {
		return errors.New("요청을 찾을 수 없습니다. 목록을 새로 고치세요")
	}
	return errors.New("이 PC에서는 이 요청을 취소할 수 없습니다. 요청한 PC나 실행 중인 PC에서 취소하세요")
}

// StopProjectAppSession is the older name for ending an app session.
func (d *Desktop) StopProjectAppSession(projectID, folderID, sessionID string) error {
	return d.CancelAgentHandoff(projectID, folderID, sessionID)
}
