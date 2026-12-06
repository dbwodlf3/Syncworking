package desktop

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type agentFileChange struct {
	FolderID       string    `json:"folder_id"`
	Folder         string    `json:"folder"`
	Path           string    `json:"path"`
	Time           time.Time `json:"time"`
	Comparison     string    `json:"comparison,omitempty"`
	Before         string    `json:"before,omitempty"`
	After          string    `json:"after,omitempty"`
	AuthorVerified bool      `json:"author_verified"`
}

type agentDeviceChange struct {
	agentFileChange
	DeviceID string `json:"device_id"`
	Device   string `json:"device"`
}

type activityPage struct {
	days, offset, limit int
}

func readActivityPage(w http.ResponseWriter, r *http.Request) (activityPage, bool) {
	page := activityPage{days: 7, limit: 100}
	query := r.URL.Query()
	for name, field := range map[string]*int{"days": &page.days, "offset": &page.offset, "limit": &page.limit} {
		if query.Has(name) {
			number, err := strconv.Atoi(query.Get(name))
			if err != nil {
				writeAgentError(w, http.StatusBadRequest, "invalid_activity_range")
				return activityPage{}, false
			}
			*field = number
		}
	}
	if (page.days != 0 && page.days != 7 && page.days != 30) || page.offset < 0 || page.limit < 1 || page.limit > 500 {
		writeAgentError(w, http.StatusBadRequest, "invalid_activity_range")
		return activityPage{}, false
	}
	return page, true
}

func (d *Desktop) agentActivity(w http.ResponseWriter, r *http.Request) {
	d.serveActivityPage(w, r, false)
}

func (d *Desktop) agentFileHistory(w http.ResponseWriter, r *http.Request) {
	d.serveActivityPage(w, r, true)
}

func (d *Desktop) serveActivityPage(w http.ResponseWriter, r *http.Request, history bool) {
	id := r.PathValue("id")
	if _, ok := d.agentProjectEntry(w, id); !ok {
		return
	}
	page, ok := readActivityPage(w, r)
	if !ok {
		return
	}
	directory, project, since, err := d.activityQuery(id, page.days)
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "activity_unavailable")
		return
	}
	where, order := "latest=1 AND at>=?", "at DESC,device,folder,path"
	args := []any{activityTime(since)}
	if history {
		query := r.URL.Query()
		device, folder, path := query.Get("device_id"), query.Get("folder_id"), query.Get("path")
		if !deviceIDPattern.MatchString(device) || !projects.ValidFolderID(project, folder) || !fs.ValidPath(path) {
			writeAgentError(w, http.StatusBadRequest, "invalid_history_target")
			return
		}
		where, order = "device=? AND folder=? AND path=? AND at>=?", "at DESC,batch,seq"
		args = []any{device, folder, path, activityTime(since)}
	}
	idx, err := d.activityIndexes.acquire(directory)
	if err != nil {
		w.Header().Set("Retry-After", "1")
		writeAgentError(w, http.StatusTooManyRequests, "activity_busy")
		return
	}
	defer d.activityIndexes.release(idx)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ready, err := idx.advance(ctx, directory, project)
	if errors.Is(err, os.ErrNotExist) {
		writeAgentJSON(w, http.StatusOK, map[string]any{"changes": []any{}, "offset": 0, "total": 0})
		return
	}
	if err != nil {
		writeActivityQueryError(w, ctx)
		return
	}
	if !ready && !idx.hasSnapshot {
		writeAgentJSON(w, http.StatusAccepted, map[string]any{"status": "indexing", "retry_after_ms": 250})
		return
	}
	changes, total, err := idx.page(ctx, where, order, args, page)
	if err != nil {
		writeActivityQueryError(w, ctx)
		return
	}
	writeAgentJSON(w, http.StatusOK, map[string]any{"changes": changes, "offset": min(page.offset, total), "total": total, "refreshing": !ready})
}

func writeActivityQueryError(w http.ResponseWriter, ctx context.Context) {
	if ctx.Err() != nil {
		writeAgentError(w, http.StatusServiceUnavailable, "activity_query_interrupted")
		return
	}
	writeAgentError(w, http.StatusInternalServerError, "activity_unavailable")
}

func validVersionHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

func (d *Desktop) agentActivityVersion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := d.agentProjectEntry(w, id); !ok {
		return
	}
	hash := r.URL.Query().Get("hash")
	if !validVersionHash(hash) {
		writeAgentError(w, http.StatusBadRequest, "invalid_version_hash")
		return
	}
	version, err := d.ActivityVersionPreview(id, hash)
	if err != nil {
		writeAgentError(w, http.StatusConflict, "activity_version_unavailable")
		return
	}
	writeAgentJSON(w, http.StatusOK, map[string]string{"mode": version.Mode, "text": version.Text})
}

func (d *Desktop) agentActivityDiff(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := d.agentProjectEntry(w, id); !ok {
		return
	}
	var pair agentapi.Versions
	if !decodeAgentBody(w, r, 4096, &pair) || !validVersionHash(pair.Before) || !validVersionHash(pair.After) {
		writeAgentError(w, http.StatusBadRequest, "invalid_version_hash")
		return
	}
	result, err := d.CompareActivityVersions(id, pair.Before, pair.After)
	if err != nil {
		writeAgentError(w, http.StatusConflict, "activity_version_unavailable")
		return
	}
	writeAgentDiff(w, result)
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
