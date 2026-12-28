package desktop

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/conflicts"
	"github.com/dbwodlf3/Syncworking/internal/diff"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const agentAPIPort = "22255"

type agentProject struct {
	ID      string        `json:"id"`
	Name    string        `json:"name"`
	SpaceID string        `json:"space_id"`
	Folders []agentFolder `json:"folders"`
}

type agentFolder struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

type agentProjectSpace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type agentConflict struct {
	Original string   `json:"original"`
	Copies   []string `json:"copies"`
	Missing  bool     `json:"original_missing,omitempty"`
}

func startAgentAPI(d *Desktop, configDir, port string) (*http.Server, error) {
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return nil, err
	}
	config, err := agentapi.ServerTLS(configDir)
	if err != nil {
		listener.Close()
		return nil, err
	}
	token, err := agentapi.LoadOrCreateToken(configDir, agentapi.TaskTokenFile)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	managementToken, err := agentapi.LoadOrCreateToken(configDir, agentapi.ManagementTokenFile)
	if err == nil && token == managementToken {
		err = errors.New("agent API reporting and management tokens must be different")
	}
	if err != nil {
		listener.Close()
		return nil, err
	}
	if err := agentapi.SavePort(configDir, listener.Addr().(*net.TCPAddr).Port); err != nil {
		listener.Close()
		return nil, err
	}
	server := &http.Server{
		Addr: listener.Addr().String(), Handler: d.agentHandler(token, managementToken), TLSConfig: config,
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	go func() {
		if err := server.ServeTLS(listener, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("agent API: %v", err)
		}
	}()
	return server, nil
}

type managementAccess struct{}

func (d *Desktop) agentHandler(token, managementToken string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/projects", d.agentProjects)
	mux.HandleFunc("GET /api/v1/workspace", d.agentResolveWorkspace)
	mux.HandleFunc("GET /api/v1/projects/{id}/folders/{folder}/inbox", d.agentInbox)
	mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/cluster/get_cluster", d.agentCluster)
	mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/cluster/orchestrate_work", sessionCommand(d, (*Desktop).orchestrate))
	mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/cluster/manage_sessions", sessionCommand(d, (*Desktop).controlSessions))
	mux.HandleFunc("GET /api/v1/projects/{id}/folders/{folder}/tasks", d.agentTasks)
	mux.HandleFunc("GET /api/v1/projects/{id}/folders/{folder}/tasks/{task}", d.agentFolderTask)
	mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/tasks/check_work_scope", d.agentCheckScope)
	mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/conflicts/compare_workspace_conflict", d.agentCompare)
	mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/sync/check_sync", d.agentCheckSync)
	mux.HandleFunc("PUT /api/v1/projects/{id}/folders/{folder}/tasks", d.agentWriteTask)
	mux.HandleFunc("PATCH /api/v1/projects/{id}/folders/{folder}/tasks", d.agentWriteTask)
	mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/tasks/turn-ended", d.agentWriteTask)
	const questions = "POST /api/v1/projects/{id}/folders/{folder}/task-questions/"
	mux.HandleFunc(questions+"ask_task", questionEndpoint(d, d.askTask))
	mux.HandleFunc(questions+"list_task_questions", questionEndpoint(d, d.pageTaskQuestions))
	mux.HandleFunc(questions+"answer_task_question", d.agentAnswerTaskQuestion)
	d.registerHandoffRoutes(mux)
	mux.HandleFunc("GET /api/v1/projects/{id}/tasks", d.agentTasks)
	mux.HandleFunc("PUT /api/v1/projects/{id}/tasks/{task}", d.agentWriteTask)
	mux.HandleFunc("PATCH /api/v1/projects/{id}/tasks/{task}", d.agentWriteTask)
	mux.HandleFunc("GET /api/v1/projects/{id}/conflicts", d.agentConflicts)
	mux.HandleFunc("POST /api/v1/projects/{id}/conflicts/compare", d.agentCompare)
	projectRoutes := http.NewServeMux()
	d.registerProjectAPI(projectRoutes)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := projectRoutes.Handler(r); pattern == "" {
			writeAgentError(w, http.StatusNotFound, "unknown_route")
			return
		}
		if r.Context().Value(managementAccess{}) != true {
			writeAgentError(w, http.StatusForbidden, "management_token_required")
			return
		}
		projectRoutes.ServeHTTP(w, r)
	})
	authorization := []byte("Bearer " + token)
	management := []byte("Bearer " + managementToken)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		header := []byte(r.Header.Get("Authorization"))
		if subtle.ConstantTimeCompare(header, management) == 1 && managementToken != "" {
			r = r.WithContext(context.WithValue(r.Context(), managementAccess{}, true))
		} else if subtle.ConstantTimeCompare(header, authorization) != 1 || token == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="SyncWorking"`)
			writeAgentError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (d *Desktop) agentProjects(w http.ResponseWriter, r *http.Request) {
	catalog, err := d.registry().Catalog()
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "project_library_unavailable")
		return
	}
	projects := make([]agentProject, 0, len(catalog.Projects))
	for _, entry := range catalog.Projects {
		projects = append(projects, describeAgentProject(entry))
	}
	projectSpaces := make([]agentProjectSpace, 0, len(catalog.Spaces))
	for _, space := range catalog.Spaces {
		projectSpaces = append(projectSpaces, agentProjectSpace(space))
	}
	manage := d.supervisedGuest == nil && r.Context().Value(managementAccess{}) == true
	writeAgentJSON(w, http.StatusOK, map[string]any{"projects": projects, "project_spaces": projectSpaces, "can_manage_projects": manage, "can_open_peer_desktop": manage && d.peerViewer != nil, "can_pair_peer_ssh": manage && d.supportsPeerSSH(),
		"can_send_peer_secret": manage && d.supportsPeerSecrets()})
}

func describeAgentProject(entry projects.Entry) agentProject {
	folders := make([]agentFolder, 0, len(entry.Project.Folders))
	for _, folder := range entry.Project.Folders {
		folders = append(folders, agentFolder(folder))
	}
	return agentProject{ID: entry.ID, Name: entry.Label(), SpaceID: entry.SpaceID, Folders: folders}
}

func (d *Desktop) agentProjectEntry(w http.ResponseWriter, id string) (projects.Entry, bool) {
	if !projects.ValidEntryID(id) {
		writeAgentError(w, http.StatusNotFound, "project_not_found")
		return projects.Entry{}, false
	}
	entry, err := d.registry().Read(id)
	if errors.Is(err, os.ErrNotExist) {
		writeAgentError(w, http.StatusNotFound, "project_not_found")
		return projects.Entry{}, false
	}
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "project_library_unavailable")
		return projects.Entry{}, false
	}
	return entry, true
}

func (d *Desktop) agentConflicts(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := d.agentProjectEntry(w, id); !ok {
		return
	}
	conflicts, ready := d.projectConflicts(id)
	if !ready {
		writeAgentError(w, http.StatusServiceUnavailable, "conflicts_not_ready")
		return
	}
	items := make([]agentConflict, 0, len(conflicts))
	for _, conflict := range conflicts {
		items = append(items, agentConflict(conflict))
	}
	writeAgentJSON(w, http.StatusOK, map[string]any{"project_id": id, "conflicts": items})
}

func (d *Desktop) agentCompare(w http.ResponseWriter, r *http.Request) {
	entry, workspace, ok := d.taskRequestTarget(w, r)
	if !ok {
		return
	}
	known, ready := d.projectConflicts(entry.ID)
	if !ready {
		writeAgentError(w, http.StatusServiceUnavailable, "conflicts_not_ready")
		return
	}
	var pair agentapi.ConflictPair
	if !decodeAgentBody(w, r, 128<<10, &pair) || pair.Original == "" || pair.Copy == "" {
		writeAgentError(w, http.StatusBadRequest, "invalid_conflict_pair")
		return
	}
	var expectedRoot string
	if workspace != nil {
		scan := d.conflictsForWorkspace(workspace)
		if scan.status == conflicts.Pending {
			writeAgentError(w, http.StatusServiceUnavailable, "conflicts_not_ready")
			return
		}
		if pair, ok = scan.resolve(pair); !ok {
			writeAgentError(w, http.StatusNotFound, "conflict_pair_unavailable")
			return
		}
		expectedRoot = workspace.folder.Path
	}
	if known.ContainsPair(pair.Original, pair.Copy) && known.OriginalMissing(pair.Original) {
		writeAgentError(w, http.StatusNotFound, "conflict_original_missing")
		return
	}
	left, right, err := d.readConflict(entry.ID, pair.Original, pair.Copy, expectedRoot)
	if errors.Is(err, errConflictFileUnavailable) {
		writeAgentError(w, http.StatusNotFound, "conflict_pair_unavailable")
		return
	}
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "comparison_failed")
		return
	}
	result := agentComparison(diff.Compare(left.content, right.content))
	result.OriginalSavedAt, result.CopySavedAt = left.saved.Modified.UTC(), right.saved.Modified.UTC()
	result.ReplacedBy = deviceNameByShortID(d.projectManifestDir(entry), conflicts.ReplacedBy(filepath.Base(pair.Copy)))
	writeAgentJSON(w, http.StatusOK, result)
}

func agentComparison(result diff.Comparison) agentapi.FileComparison {
	hunks := make([][]agentapi.DiffLine, 0, len(result.Hunks))
	for _, hunk := range result.Hunks {
		lines := make([]agentapi.DiffLine, 0, len(hunk))
		for _, line := range hunk {
			lines = append(lines, agentapi.DiffLine(line))
		}
		hunks = append(hunks, lines)
	}
	return agentapi.FileComparison{Mode: result.Mode, Hunks: hunks}
}

func decodeAgentBody(w http.ResponseWriter, r *http.Request, limit int64, body any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	return decoder.Decode(body) == nil && decoder.Decode(new(json.RawMessage)) == io.EOF
}

func writeAgentJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
