package desktop

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const agentAPIPort = "22255"

type agentProject struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	SpaceID string `json:"space_id"`
}

type agentProjectSpace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type agentConflict struct {
	Original string   `json:"original"`
	Copies   []string `json:"copies"`
}

type agentDiffLine struct {
	OriginalLine int    `json:"original_line"`
	CopyLine     int    `json:"copy_line"`
	Kind         string `json:"kind"`
	Text         string `json:"text"`
}

func startAgentAPI(d *Desktop, configDir, port string) (*http.Server, error) {
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return nil, err
	}
	token, err := agentAPIToken(configDir)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	server := &http.Server{
		Addr: listener.Addr().String(), Handler: d.agentHandler(token),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("agent API: %v", err)
		}
	}()
	return server, nil
}

func agentAPIToken(configDir string) (string, error) {
	path := filepath.Join(configDir, "agent-api-token")
	existing, err := os.ReadFile(path)
	if err == nil {
		token := strings.TrimSpace(string(existing))
		decoded, err := hex.DecodeString(token)
		if err != nil || len(decoded) != 32 {
			return "", errors.New("invalid agent API token")
		}
		return token, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	token := hex.EncodeToString(key)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, writeErr := file.WriteString(token + "\n")
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return token, nil
}

func (d *Desktop) agentHandler(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/projects", d.agentProjects)
	mux.HandleFunc("GET /api/v1/projects/{id}/conflicts", d.agentConflicts)
	mux.HandleFunc("POST /api/v1/projects/{id}/conflicts/compare", d.agentCompare)
	authorization := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), authorization) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="SyncWorking"`)
			writeAgentError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (d *Desktop) agentProjects(w http.ResponseWriter, r *http.Request) {
	spaces, entries, err := d.registry().Catalog()
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "project_library_unavailable")
		return
	}
	projects := make([]agentProject, 0, len(entries))
	for _, entry := range entries {
		projects = append(projects, agentProject{ID: entry.ID, Name: entry.Label(), SpaceID: entry.SpaceID})
	}
	projectSpaces := make([]agentProjectSpace, 0, len(spaces))
	for _, space := range spaces {
		projectSpaces = append(projectSpaces, agentProjectSpace(space))
	}
	writeAgentJSON(w, http.StatusOK, map[string]any{"projects": projects, "project_spaces": projectSpaces})
}

func (d *Desktop) agentProjectExists(w http.ResponseWriter, id string) bool {
	if !projects.ValidEntryID(id) {
		writeAgentError(w, http.StatusNotFound, "project_not_found")
		return false
	}
	_, err := d.registry().Read(id)
	if errors.Is(err, os.ErrNotExist) {
		writeAgentError(w, http.StatusNotFound, "project_not_found")
		return false
	}
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "project_library_unavailable")
		return false
	}
	return true
}

func (d *Desktop) agentConflicts(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !d.agentProjectExists(w, id) {
		return
	}
	d.mu.Lock()
	conflicts, ready := d.fileConflicts[id], d.fileConflicts != nil
	d.mu.Unlock()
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
	id := r.PathValue("id")
	if !d.agentProjectExists(w, id) {
		return
	}
	d.mu.Lock()
	ready := d.fileConflicts != nil
	d.mu.Unlock()
	if !ready {
		writeAgentError(w, http.StatusServiceUnavailable, "conflicts_not_ready")
		return
	}
	var pair struct {
		Original string `json:"original"`
		Copy     string `json:"copy"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&pair); err != nil || pair.Original == "" || pair.Copy == "" ||
		decoder.Decode(new(json.RawMessage)) != io.EOF {
		writeAgentError(w, http.StatusBadRequest, "invalid_conflict_pair")
		return
	}
	result, err := d.CompareConflictFiles(id, pair.Original, pair.Copy)
	if errors.Is(err, errConflictFileUnavailable) {
		writeAgentError(w, http.StatusNotFound, "conflict_pair_unavailable")
		return
	}
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "comparison_failed")
		return
	}
	hunks := make([][]agentDiffLine, 0, len(result.Hunks))
	for _, hunk := range result.Hunks {
		lines := make([]agentDiffLine, 0, len(hunk))
		for _, line := range hunk {
			lines = append(lines, agentDiffLine(line))
		}
		hunks = append(hunks, lines)
	}
	writeAgentJSON(w, http.StatusOK, map[string]any{"mode": result.Mode, "hunks": hunks})
}

func writeAgentError(w http.ResponseWriter, status int, code string) {
	writeAgentJSON(w, status, map[string]string{"error": code})
}

func writeAgentJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
