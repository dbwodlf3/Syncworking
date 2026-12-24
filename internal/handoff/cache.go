package handoff

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// folderCache keeps what this process read from one folder's records. Finished
// requests stay in the folder. Reading all of them on every pass would take
// longer with every job.
type folderCache struct {
	mu       sync.Mutex
	listed   bool
	offers   map[string]sighting
	finished map[string]finishedJob
	// The latest comparison for each handoff, by its ID.
	compared map[string]comparison
}

type fileVersion struct{ size, modified int64 }

// A comparison tells whether this PC's own files are the ones a handoff names.
type comparison struct {
	expected []File
	versions []fileVersion
	same     bool
}

// The request, report and delivery files of one handoff.
type jobFiles [3]fileVersion

type finishedJob struct {
	files jobFiles
	row   *Summary // Nil for a damaged or incompatible record.
}

// A sighting tells when this PC saw an offer change. An old offer can also
// arrive late through another peer. The second change shows that the offering
// PC is renewing it.
type sighting struct {
	file    fileVersion
	at      time.Time
	renewed bool
}

var folderCaches sync.Map

func (s Catalog) cache() *folderCache {
	c, _ := folderCaches.LoadOrStore(s.path("", ""), &folderCache{offers: map[string]sighting{}, finished: map[string]finishedJob{}, compared: map[string]comparison{}})
	return c.(*folderCache)
}

func versionOf(info fs.FileInfo) fileVersion {
	return fileVersion{info.Size(), info.ModTime().UnixNano()}
}

// jobs lists the folder's requests and the versions of their files. It also
// notices the offers that changed since the previous listing.
func (s Catalog) jobs() ([]string, map[string]jobFiles, error) {
	entries := s.Entries
	if entries == nil {
		var err error
		if entries, err = os.ReadDir(s.directory); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, err
		}
	}
	c, now := s.cache(), time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	var ids []string
	files := map[string]jobFiles{}
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".json")
		kind, id, scoped := strings.Cut(name, s.prefix(""))
		if !ok || !scoped || !projects.ValidID(id) || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		part := -1
		switch kind {
		case "worker":
			c.sight(id, versionOf(info), now)
		case "request":
			part = 0
			ids = append(ids, id)
		case "report":
			part = 1
		case "delivery":
			part = 2
		}
		if part >= 0 {
			versions := files[id]
			versions[part] = versionOf(info)
			files[id] = versions
		}
	}
	c.listed = true
	maps.DeleteFunc(c.finished, func(id string, _ finishedJob) bool { return files[id] == jobFiles{} })
	maps.DeleteFunc(c.compared, func(id string, _ comparison) bool { return files[id] == jobFiles{} })
	return ids, files, nil
}

func (c *folderCache) sight(id string, file fileVersion, now time.Time) {
	seen, known := c.offers[id]
	if known && seen.file == file {
		return
	}
	if known || c.listed {
		seen.renewed = !seen.at.IsZero()
		seen.at = now
	}
	seen.file = file
	c.offers[id] = seen
}

func (c *folderCache) finishedRow(id string, files jobFiles) (*Summary, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	job, ok := c.finished[id]
	return job.row, ok && job.files == files
}

func (c *folderCache) rememberRow(id string, files jobFiles, row *Summary) {
	if settled(files[:]) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.finished[id] = finishedJob{files, row}
	}
}

func (c *folderCache) knownComparison(id string, expected []File, versions []fileVersion) (same, known bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	last := c.compared[id]
	return last.same, len(versions) != 0 && slices.Equal(last.versions, versions) && slices.Equal(last.expected, expected)
}

func (c *folderCache) rememberComparison(id string, found comparison) {
	if settled(found.versions) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.compared[id] = found
	}
}

// A file replaced within the resolution of its timestamp looks unchanged, so
// the content of a file that was just written is not remembered. A stamp far
// ahead comes from another PC's clock and is as good as an old one.
func settled(files []fileVersion) bool {
	now := time.Now()
	return !slices.ContainsFunc(files, func(f fileVersion) bool {
		return now.Sub(time.Unix(0, f.modified)).Abs() < 2*time.Second
	})
}

// fresh tells whether the offering PC renewed its offer recently. Seeing the
// record change here is better evidence than comparing the clocks of two PCs.
// The caller has just listed the jobs, which looks at the offers too.
func (s Catalog) fresh(w Worker, now time.Time) bool {
	c := s.cache()
	c.mu.Lock()
	seen := c.offers[w.ID]
	c.mu.Unlock()
	if seen.renewed {
		return now.Sub(seen.at) <= offerLifetime
	}
	return !w.UpdatedAt.Before(now.Add(-offerLifetime)) && !w.UpdatedAt.After(now.Add(offerLifetime))
}
