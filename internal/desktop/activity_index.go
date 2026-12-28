package desktop

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Index files stay in the private profile. Each request spends this long on new
// batches, or indexes one if that takes longer. Concurrent readers of the same
// project cannot multiply ingestion or retain an unbounded queue.
var activityIndexTime = 150 * time.Millisecond

var errActivityBusy = errors.New("activity index busy")

type activityIndexes struct {
	mu     sync.Mutex
	open   map[string]*activityIndex
	closed bool
}

type activityIndex struct {
	unseen                     map[string]batchVersion
	db                         *sql.DB
	dir                        *os.File
	generation                 int64 // Of the enumeration in progress, or 0.
	listing                    directoryListing
	busy, hasSnapshot, rebuilt bool
	retire                     string // Disconnected directory to release after this read.
	lastUsed                   time.Time
	revision                   int64 // Rises when the events change.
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
	if pool.closed || idx.retire != "" {
		idx.close()
		if pool.open[idx.retire] == idx {
			delete(pool.open, idx.retire)
		}
	}
}

func (pool *activityIndexes) forget(directory string) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if idx := pool.open[directory]; idx != nil {
		if idx.busy {
			idx.retire = directory
		} else {
			delete(pool.open, directory)
			idx.close()
		}
	}
}

// use runs a task on the index of one directory, and again if that index was damaged.
func (pool *activityIndexes) use(directory string, task func(*activityIndex) error) error {
	idx, err := pool.acquire(directory)
	if err != nil {
		return err
	}
	defer pool.release(idx)
	err = task(idx)
	if idx.rebuild(directory, err) {
		err = task(idx)
	}
	return err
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
	idx.generation, idx.listing, idx.unseen = 0, directoryListing{}, nil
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
CREATE INDEX IF NOT EXISTS history ON events(device,folder,path,at DESC,batch DESC,seq DESC);
CREATE INDEX IF NOT EXISTS preferred ON events(device,folder,path,verified DESC,at DESC,batch DESC,seq DESC);
CREATE INDEX IF NOT EXISTS recent ON events(at DESC,device,folder,path,verified) WHERE latest=1;
CREATE UNIQUE INDEX IF NOT EXISTS latest_file ON events(device,folder,path,verified) WHERE latest=1;
CREATE TABLE IF NOT EXISTS dirty(device TEXT,folder TEXT,path TEXT,PRIMARY KEY(device,folder,path));`

// The name changes with the contents. Older caches include paths that are now
// reserved and keep a single preferred event across all time ranges.
func activityIndexPath(directory string) string {
	return filepath.Join(filepath.Dir(directory), "activity-index-v2.sqlite")
}

// rebuild discards a database that SQLite cannot read. Everything in it comes
// from the signed batches. Try once, in case the disk itself is failing.
func (idx *activityIndex) rebuild(directory string, cause error) bool {
	var failure *sqlite.Error
	if idx.rebuilt || !errors.As(cause, &failure) {
		return false
	}
	if code := failure.Code() & 0xff; code != sqlite3.SQLITE_CORRUPT && code != sqlite3.SQLITE_NOTADB {
		return false
	}
	log.Printf("rebuilding the activity index %s: %v", activityIndexPath(directory), cause)
	idx.close()
	idx.rebuilt, idx.hasSnapshot = true, false
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		if err := os.Remove(activityIndexPath(directory) + suffix); err != nil && !os.IsNotExist(err) {
			return false
		}
	}
	return true
}

func (idx *activityIndex) openDB(ctx context.Context, directory string) error {
	if idx.db != nil {
		return nil
	}
	name := filepath.ToSlash(activityIndexPath(directory))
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
	// Earlier indexes picked the first edit among identical timestamps.
	// Revisit only affected paths, once, without rereading their batches.
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		db.Close()
		return err
	}
	if version == 0 {
		if _, err := db.ExecContext(ctx, `
			INSERT OR IGNORE INTO dirty
			SELECT e.device,e.folder,e.path FROM events e WHERE e.latest=1 AND EXISTS (
				SELECT 1 FROM events n WHERE n.device=e.device AND n.folder=e.folder AND n.path=e.path
				AND n.verified=e.verified AND n.at=e.at AND (n.batch,n.seq)>(e.batch,e.seq));
			PRAGMA user_version=1;`); err != nil {
			db.Close()
			return err
		}
	}
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM completed)").Scan(&idx.hasSnapshot); err != nil {
		db.Close()
		return err
	}
	idx.db = db
	return nil
}

func activityTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }

// The history of a folder outlives its sharing on some PCs. Show only folders
// that still belong to the project. A negative limit returns every row.
func (idx *activityIndex) page(ctx context.Context, folders []string, page activityPage) ([]json.RawMessage, int, error) {
	var since time.Time
	if page.days != 0 {
		since = time.Now().AddDate(0, 0, -page.days)
	}
	shared, err := json.Marshal(folders)
	if err != nil {
		return nil, 0, err
	}
	// Compare at most two candidates per file. A verified edit outside the
	// requested period must not hide a newer legacy edit inside the period.
	where := `latest=1 AND at>=?1 AND (verified=1 OR NOT EXISTS (
		SELECT 1 FROM events v WHERE v.device=events.device AND v.folder=events.folder
			AND v.path=events.path AND v.latest=1 AND v.verified=1 AND v.at>=?1))`
	order := "at DESC,device,folder,path"
	args := []any{activityTime(since), string(shared)}
	if file := page.history; file != nil {
		where, order = "at>=?1 AND device=?3 AND folder=?4 AND path=?5", "at DESC,batch DESC,seq DESC"
		args = append(args, file.deviceID, file.folderID, file.path)
	}
	where += " AND path<>'' AND folder IN (SELECT value FROM json_each(?2))"
	var total int
	if !page.rowsOnly {
		if err := idx.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM events WHERE "+where, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
	}
	rows, err := idx.db.QueryContext(ctx, "SELECT body FROM events WHERE "+where+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, page.limit, page.offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	changes := []json.RawMessage{}
	for rows.Next() {
		var body []byte
		if err := rows.Scan(&body); err != nil {
			return nil, 0, err
		}
		changes = append(changes, body)
	}
	return changes, total, rows.Err()
}

// textsOf returns the texts that only these folders use.
func (idx *activityIndex) textsOf(ctx context.Context, folders []string) ([]string, error) {
	ids, err := json.Marshal(folders)
	if err != nil {
		return nil, err
	}
	return idx.names(ctx, `
		WITH versions AS (
			SELECT folder, json_extract(CAST(body AS TEXT),'$.before') AS hash FROM events
			UNION ALL SELECT folder, json_extract(CAST(body AS TEXT),'$.after') FROM events)
		SELECT hash FROM versions WHERE hash<>'' GROUP BY hash
		HAVING MIN(folder IN (SELECT value FROM json_each(?1)))=1`, string(ids))
}

// batchesOf returns the batches with entries of these folders that this device can
// clean up. Nobody else can sign the other entries of a batch, so its author has to
// rewrite it. The text of a recent batch may still be on its way, and only the batch
// tells about it.
func (idx *activityIndex) batchesOf(ctx context.Context, folders []string, deviceID string) ([]string, error) {
	ids, err := json.Marshal(folders)
	if err != nil {
		return nil, err
	}
	return idx.names(ctx, `
		SELECT batch FROM events GROUP BY batch
		HAVING MAX(folder IN (SELECT value FROM json_each(?1)))=1
			AND (device=?2 OR MIN(folder IN (SELECT value FROM json_each(?1)))=1) AND MAX(at)<?3`,
		string(ids), deviceID, activityTime(time.Now().Add(-activityCleanupPause)))
}

func (idx *activityIndex) names(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := idx.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func removeActivityBatch(ctx context.Context, tx *sql.Tx, name string) error {
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO dirty SELECT device,folder,path FROM events WHERE batch=?", name); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM events WHERE batch=?", name)
	return err
}

type batchVersion struct{ modified, size int64 }

// Compare a bounded set of file stamps during one directory pass instead of
// updating every unchanged row and its index. Large histories keep using the
// disk-backed generation counter so they can be processed in small steps.
func (idx *activityIndex) batchVersions(ctx context.Context) (map[string]batchVersion, error) {
	const maxBatches = 8192
	var count int
	if err := idx.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM batches").Scan(&count); err != nil || count > maxBatches {
		return nil, err
	}
	rows, err := idx.db.QueryContext(ctx, "SELECT name,modified,size FROM batches")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := make(map[string]batchVersion, count)
	for rows.Next() {
		var name string
		var version batchVersion
		if err := rows.Scan(&name, &version.modified, &version.size); err != nil {
			return nil, err
		}
		versions[name] = version
	}
	return versions, rows.Err()
}

func (idx *activityIndex) indexBatch(ctx context.Context, tx *sql.Tx, root *os.Root, project string, entry os.DirEntry) error {
	name := entry.Name()
	if !activityBatchName.MatchString(name) || !entry.Type().IsRegular() {
		return nil
	}
	info, err := entry.Info()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// Versions up to 1.0.14 store the size itself and leave out entries with a private
	// name. With its complement, a report of theirs is read once more, and the lists stay
	// visible meanwhile.
	size, modified := ^info.Size(), info.ModTime().UnixNano()
	if idx.unseen != nil {
		version, known := idx.unseen[name]
		delete(idx.unseen, name)
		if known && version == (batchVersion{modified, size}) {
			return nil
		}
	} else {
		res, err := tx.ExecContext(ctx, "UPDATE batches SET seen=? WHERE name=? AND modified=? AND size=?", idx.generation, name, modified, size)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); n != 0 || err != nil {
			return err
		}
	}
	batch, err := readActivityBatch(root, project, name)
	if err != nil {
		return err
	}
	if err := removeActivityBatch(ctx, tx, name); err != nil {
		return err
	}
	for seq, f := range batch.Files {
		row := agentDeviceChange{agentFileChange(f), batch.DeviceID, batch.Name}
		body, err := json.Marshal(row)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO events(batch,seq,device,folder,path,at,verified,body) VALUES(?,?,?,?,?,?,?,?)",
			name, seq, batch.DeviceID, f.FolderID, f.Path, activityTime(f.Time), f.AuthorVerified, body); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO dirty SELECT device,folder,path FROM events WHERE batch=?", name); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO batches(name,modified,size,seen) VALUES(?,?,?,?)", name, modified, size, idx.generation)
	return err
}

func (idx *activityIndex) pruneActivity(ctx context.Context, tx *sql.Tx) error {
	if idx.unseen != nil {
		if len(idx.unseen) == 0 {
			return nil
		}
		// A folder removal can invalidate many batches in the same pass.
		names, err := json.Marshal(slices.Collect(maps.Keys(idx.unseen)))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO dirty SELECT device,folder,path FROM events WHERE batch IN (SELECT value FROM json_each(?1));
			DELETE FROM events WHERE batch IN (SELECT value FROM json_each(?1));
			DELETE FROM batches WHERE name IN (SELECT value FROM json_each(?1));`, string(names))
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO dirty SELECT device,folder,path FROM events WHERE batch IN (SELECT name FROM batches WHERE seen<>?1);
		DELETE FROM events WHERE batch IN (SELECT name FROM batches WHERE seen<>?1);
		DELETE FROM batches WHERE seen<>?1;`, idx.generation)
	return err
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
		if idx.listing.current(info) {
			return true, nil
		}
		if idx.unseen, err = idx.batchVersions(ctx); err != nil {
			idx.resetScan()
			return false, err
		}
		idx.dir, err = os.Open(directory)
		if err != nil {
			idx.resetScan()
			return false, err
		}
		now := time.Now()
		idx.generation, idx.listing = now.UnixNano(), directoryListing{info.ModTime(), now}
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
	for until := time.Now().Add(activityIndexTime); !ready; {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		entries, err := idx.dir.ReadDir(1)
		if err == io.EOF {
			ready, err = true, idx.pruneActivity(ctx, tx)
		} else if err == nil {
			err = idx.indexBatch(ctx, tx, root, project, entries[0])
		}
		if err != nil {
			return false, err
		}
		if !time.Now().Before(until) {
			break
		}
	}
	var changed bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM dirty)").Scan(&changed); err != nil {
		return false, err
	}
	if changed {
		idx.revision++
		if _, err := tx.ExecContext(ctx, `
			UPDATE events SET latest=0 WHERE latest=1 AND (device,folder,path) IN (SELECT * FROM dirty);
			UPDATE events SET latest=1 WHERE rowid IN (
				SELECT (SELECT rowid FROM events e WHERE e.device=d.device AND e.folder=d.folder AND e.path=d.path
					AND e.verified=v.verified ORDER BY at DESC,batch DESC,seq DESC LIMIT 1)
				FROM dirty d CROSS JOIN (SELECT 0 AS verified UNION ALL SELECT 1) v);
			DELETE FROM dirty;`); err != nil {
			return false, err
		}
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
		listing := idx.listing
		idx.resetScan()
		idx.listing, idx.hasSnapshot = listing, true
	}
	return ready, nil
}

// activityResult holds no changes until the index has covered the whole history
// once. It is current when it includes every batch in the directory.
type activityResult struct {
	changes           []json.RawMessage
	total             int
	complete, current bool
}

func (d *Desktop) queryActivity(ctx context.Context, source activitySource, page activityPage) (result activityResult, err error) {
	err = d.activityIndexes.use(source.directory, func(idx *activityIndex) (err error) {
		result, err = idx.query(ctx, source, page)
		return err
	})
	if errors.Is(err, os.ErrNotExist) {
		return activityResult{changes: []json.RawMessage{}, complete: true, current: true}, nil // Never opened.
	}
	return result, err
}

func (idx *activityIndex) query(ctx context.Context, source activitySource, page activityPage) (activityResult, error) {
	ready, err := idx.advance(ctx, source.directory, source.projectID)
	if err != nil || !ready && !idx.hasSnapshot {
		return activityResult{}, err
	}
	changes, total, err := idx.page(ctx, source.folders, page)
	return activityResult{changes, total, true, ready}, err
}
