package manifest

import (
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"sync"
	"time"
)

// Cache keeps the decoded records of one kind. Several readers poll the same
// directory every few seconds, while nearly all of its files stay the same.
type Cache[T any] struct {
	mu   sync.Mutex
	kept map[string]map[string]cachedRecord[T]
}

type cachedRecord[T any] struct {
	size    int64
	modTime time.Time
	settled bool // A later write certainly has another time stamp.
	valid   bool
	value   T
}

// Forget drops decoded records for a disconnected project, including any
// notes and checkpoints retained by the cache. Nothing on disk is changed.
func (c *Cache[T]) Forget(dir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.DeleteFunc(c.kept, func(key string, _ map[string]cachedRecord[T]) bool { return filepath.Dir(key) == dir })
}

// Records returns the records in the order of their IDs and reads only new or
// changed files. It leaves out those that read reports as missing. An error
// fails the list. Callers share the values and must not change what they point to.
func (c *Cache[T]) Records(dir, prefix string, read func(id string) (T, bool, error)) ([]T, error) {
	list, err := ReadListing(dir)
	if err != nil {
		return nil, err
	}
	return c.From(list, prefix, read)
}

// From reuses the directory enumeration of the current request.
func (c *Cache[T]) From(list *Listing, prefix string, read func(id string) (T, bool, error)) ([]T, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entries := list.Records(prefix)
	key := filepath.Join(list.dir, prefix)
	if len(entries) == 0 {
		delete(c.kept, key)
		return nil, nil
	}
	kept := c.kept[key]
	if kept == nil {
		kept = make(map[string]cachedRecord[T])
		if c.kept == nil {
			c.kept = make(map[string]map[string]cachedRecord[T])
		}
		c.kept[key] = kept
	}
	present := make(map[string]bool, len(entries))
	records := make([]T, 0, len(entries))
	for _, entry := range entries {
		id := entry.ID
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		present[id] = true
		record, ok := kept[id]
		if !ok || !record.settled || record.size != info.Size() || !record.modTime.Equal(info.ModTime()) {
			// Two writes within one tick of the clock look the same.
			record = cachedRecord[T]{size: info.Size(), modTime: info.ModTime(), settled: time.Since(info.ModTime()) > 2*time.Second}
			var err error
			if record.value, record.valid, err = read(id); err != nil {
				return nil, err
			}
			kept[id] = record
		}
		if record.valid {
			records = append(records, record.value)
		}
	}
	maps.DeleteFunc(kept, func(id string, _ cachedRecord[T]) bool { return !present[id] })
	return records, nil
}
