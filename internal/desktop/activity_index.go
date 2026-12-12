package desktop

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Index files stay in the private profile. Each request advances at most four
// changed batches (256 events) and 128 directory entries. Concurrent readers
// of the same project cannot multiply ingestion or retain an unbounded queue.
const indexBatchBudget = 4

var errActivityBusy = errors.New("activity index busy")

type activityIndexes struct {
	mu     sync.Mutex
	open   map[string]*activityIndex
	closed bool
}

type activityIndex struct {
	db                                 *sql.DB
	dir                                *os.File
	generation                         int64
	atEnd, busy, hasSnapshot           bool
	checkedAt, directoryTime, lastUsed time.Time
}

func (pool *activityIndexes) acquire(directory string) (*activityIndex, error) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if pool.closed {
		return nil, errActivityBusy
	}
	if pool.open == nil {
		pool.open = make(map[string]*activityIndex)
	}
	idx := pool.open[directory]
	if idx == nil && len(pool.open) >= 4 {
		var oldest *activityIndex
		var key string
		for path, item := range pool.open {
			if !item.busy && (item.generation == 0 || time.Since(item.lastUsed) > time.Minute) && (oldest == nil || item.lastUsed.Before(oldest.lastUsed)) {
				oldest, key = item, path
			}
		}
		if oldest == nil {
			return nil, errActivityBusy
		}
		oldest.close()
		delete(pool.open, key)
	}
	if idx == nil {
		idx = &activityIndex{}
		pool.open[directory] = idx
	}
	if idx.busy {
		return nil, errActivityBusy
	}
	idx.busy = true
	return idx, nil
}

func (pool *activityIndexes) release(idx *activityIndex) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	idx.busy, idx.lastUsed = false, time.Now()
	if pool.closed {
		idx.close()
	}
}

func (pool *activityIndexes) close() {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	pool.closed = true
	for _, idx := range pool.open {
		if !idx.busy {
			idx.close()
		}
	}
}

func (idx *activityIndex) resetScan() {
	if idx.dir != nil {
		idx.dir.Close()
		idx.dir = nil
	}
	idx.generation, idx.atEnd = 0, false
}

func (idx *activityIndex) close() {
	idx.resetScan()
	if idx.db != nil {
		idx.db.Close()
		idx.db = nil
	}
}

const activitySchema = `
CREATE TABLE IF NOT EXISTS batches(name TEXT PRIMARY KEY, modified INTEGER, size INTEGER, seen INTEGER);
CREATE TABLE IF NOT EXISTS completed(singleton INTEGER PRIMARY KEY);
CREATE INDEX IF NOT EXISTS batches_seen ON batches(seen);
CREATE TABLE IF NOT EXISTS events(
	batch TEXT, seq INTEGER, device TEXT, folder TEXT, path TEXT, at TEXT,
	verified INTEGER, latest INTEGER DEFAULT 0, body BLOB, PRIMARY KEY(batch,seq));
CREATE INDEX IF NOT EXISTS history ON events(device,folder,path,at DESC,batch,seq);
CREATE INDEX IF NOT EXISTS preferred ON events(device,folder,path,verified DESC,at DESC,batch,seq);
CREATE INDEX IF NOT EXISTS recent ON events(at DESC,device,folder,path,verified) WHERE latest=1;
CREATE UNIQUE INDEX IF NOT EXISTS latest_file ON events(device,folder,path,verified) WHERE latest=1;
CREATE TABLE IF NOT EXISTS dirty(device TEXT,folder TEXT,path TEXT,PRIMARY KEY(device,folder,path));`

func (idx *activityIndex) openDB(ctx context.Context, directory string) error {
	if idx.db != nil {
		return nil
	}
	// Rebuild from the signed batches. Older caches include paths that are
	// now reserved and keep a single preferred event across all time ranges.
	name := filepath.ToSlash(filepath.Join(filepath.Dir(directory), "activity-index-v2.sqlite"))
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	dsn := (&url.URL{Scheme: "file", Path: name}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, activitySchema); err != nil {
		db.Close()
		return err
	}
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM completed)").Scan(&idx.hasSnapshot); err != nil {
		db.Close()
		return err
	}
	idx.db = db
	return nil
}

func activityTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }

func (idx *activityIndex) page(ctx context.Context, since time.Time, page activityPage) ([]json.RawMessage, int, error) {
	from := activityTime(since)
	// Compare at most two candidates per file. A verified edit outside the
	// requested period must not hide a newer legacy edit inside the period.
	where := `latest=1 AND at>=?1 AND (verified=1 OR NOT EXISTS (
		SELECT 1 FROM events v WHERE v.device=events.device AND v.folder=events.folder
			AND v.path=events.path AND v.latest=1 AND v.verified=1 AND v.at>=?1))`
	order := "at DESC,device,folder,path"
	args := []any{from}
	if file := page.history; file != nil {
		where, order = "device=? AND folder=? AND path=? AND at>=?", "at DESC,batch,seq"
		args = []any{file.deviceID, file.folderID, file.path, from}
	}
	var total int
	if err := idx.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM events WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := idx.db.QueryContext(ctx, "SELECT body FROM events WHERE "+where+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, page.limit, page.offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	changes := make([]json.RawMessage, 0, page.limit)
	for rows.Next() {
		var body []byte
		if err := rows.Scan(&body); err != nil {
			return nil, 0, err
		}
		changes = append(changes, body)
	}
	return changes, total, rows.Err()
}

func removeActivityBatch(ctx context.Context, tx *sql.Tx, name string) error {
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO dirty SELECT device,folder,path FROM events WHERE batch=?", name); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM events WHERE batch=?", name)
	return err
}

func indexBatch(ctx context.Context, tx *sql.Tx, root *os.Root, project string, entry os.DirEntry, generation int64) (bool, error) {
	name := entry.Name()
	match := activityBatchName.FindStringSubmatch(name)
	if match == nil || !entry.Type().IsRegular() {
		return false, nil
	}
	info, err := entry.Info()
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	size, modified := info.Size(), info.ModTime().UnixNano()
	res, err := tx.ExecContext(ctx, "UPDATE batches SET seen=? WHERE name=? AND modified=? AND size=?", generation, name, modified, size)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); n != 0 || err != nil {
		return false, err
	}
	batch, err := readActivityBatch(root, project, name, match[1])
	if err != nil {
		return false, err
	}
	if err := removeActivityBatch(ctx, tx, name); err != nil {
		return false, err
	}
	for seq, f := range batch.Files {
		row := agentDeviceChange{agentFileChange(f), batch.DeviceID, batch.Name}
		body, err := json.Marshal(row)
		if err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO events(batch,seq,device,folder,path,at,verified,body) VALUES(?,?,?,?,?,?,?,?)",
			name, seq, batch.DeviceID, f.FolderID, f.Path, activityTime(f.Time), f.AuthorVerified, body); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO dirty SELECT device,folder,path FROM events WHERE batch=?", name); err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO batches(name,modified,size,seen) VALUES(?,?,?,?)", name, modified, size, generation)
	return true, err
}

func pruneActivity(ctx context.Context, tx *sql.Tx, generation int64) (bool, error) {
	rows, err := tx.QueryContext(ctx, "SELECT name FROM batches WHERE seen<? OR seen>? LIMIT ?", generation, generation, indexBatchBudget)
	if err != nil {
		return false, err
	}
	var stale []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return false, err
		}
		stale = append(stale, name)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false, err
	}
	for _, name := range stale {
		if err := removeActivityBatch(ctx, tx, name); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM batches WHERE name=?", name); err != nil {
			return false, err
		}
	}
	return len(stale) < indexBatchBudget, nil
}

// Directory iteration resumes at the next unread entry. A failed transaction
// restarts enumeration so cancellation cannot silently skip a batch.
func (idx *activityIndex) advance(ctx context.Context, directory, project string) (ready bool, err error) {
	info, err := os.Stat(directory)
	if err != nil {
		idx.resetScan()
		return false, err
	}
	if err := idx.openDB(ctx, directory); err != nil {
		return false, err
	}
	if idx.generation == 0 {
		if info.ModTime().Equal(idx.directoryTime) && time.Since(idx.checkedAt) < 30*time.Second {
			return true, nil
		}
		idx.dir, err = os.Open(directory)
		if err != nil {
			return false, err
		}
		idx.generation, idx.directoryTime = time.Now().UnixNano(), info.ModTime()
		idx.checkedAt = time.Time{}
	}
	defer func() {
		if err != nil {
			idx.resetScan()
		}
	}()
	root, err := os.OpenRoot(directory)
	if err != nil {
		return false, err
	}
	defer root.Close()
	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	for scanned, changed := 0, 0; !idx.atEnd && scanned < 128 && changed < indexBatchBudget; scanned++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		entries, err := idx.dir.ReadDir(1)
		if err == io.EOF {
			idx.atEnd = true
			break
		}
		if err != nil {
			return false, err
		}
		loaded, err := indexBatch(ctx, tx, root, project, entries[0], idx.generation)
		if err != nil {
			return false, err
		}
		if loaded {
			changed++
		}
	}
	if idx.atEnd {
		ready, err = pruneActivity(ctx, tx, idx.generation)
		if err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE events SET latest=0 WHERE latest=1 AND (device,folder,path) IN (SELECT * FROM dirty);
		UPDATE events SET latest=1 WHERE rowid IN (
			SELECT (SELECT rowid FROM events e WHERE e.device=d.device AND e.folder=d.folder AND e.path=d.path
				AND e.verified=v.verified ORDER BY at DESC,batch,seq LIMIT 1)
			FROM dirty d CROSS JOIN (SELECT 0 AS verified UNION ALL SELECT 1) v);
		DELETE FROM dirty;`); err != nil {
		return false, err
	}
	if ready && !idx.hasSnapshot {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO completed VALUES(1)"); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if ready {
		idx.resetScan()
		idx.checkedAt = time.Now()
		idx.hasSnapshot = true
	}
	return ready, nil
}
