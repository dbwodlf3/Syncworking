package desktop

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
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
	history             *fileHistoryTarget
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
	if !validActivityDays(page.days) || page.offset < 0 || page.limit < 1 || page.limit > 500 {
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
	if history {
		query := r.URL.Query()
		page.history = &fileHistoryTarget{deviceID: query.Get("device_id"), folderID: query.Get("folder_id"), path: query.Get("path")}
		if !page.history.validFor(project) {
			writeAgentError(w, http.StatusBadRequest, "invalid_history_target")
			return
		}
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
	changes, total, err := idx.page(ctx, since, page)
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
