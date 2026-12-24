package desktop

import (
	"hash/maphash"
	"path/filepath"
	"time"
)

// folderEntry is a file or directory in a shared folder on this PC. NTFS shows
// neither the time nor the size of new data while a program still has the file
// open.
type folderEntry struct {
	directory        bool
	size             int64
	written          time.Time
	created, changed int64 // Not for a comparison with a clock. A copy can have the times of its original.
	entries          map[string]*folderEntry
}

type folderListing struct {
	root  *folderEntry
	count int
}

var digestSeed = maphash.MakeSeed()

// digest tells an entry with everything in it from others. A missing one has a
// digest as well.
func (e *folderEntry) digest() uint64 {
	switch {
	case e == nil:
		return 1
	case !e.directory:
		return maphash.Comparable(digestSeed, [4]int64{e.size, e.written.UnixNano(), e.created, e.changed})
	}
	// NTFS shows the times of a directory late. Its content tells enough.
	sum := uint64(2)
	for name, inner := range e.entries {
		sum += maphash.Comparable(digestSeed, struct {
			name   string
			digest uint64
		}{name, inner.digest()})
	}
	return sum
}

// indexEntry is a file or directory in the engine's index. This is the latest
// version, which this PC may not have yet.
type indexEntry struct {
	Name, Type string
	ModTime    time.Time
	Size       int64
	Children   []indexEntry
}

// sameTime allows for systems that keep more digits of a time than Windows.
func sameTime(here, index time.Time) bool {
	return here.Equal(index.Truncate(100 * time.Nanosecond))
}

// folderComparison finds what differs between a folder and the engine's index.
type folderComparison struct {
	needed map[string]neededFile                         // What the engine still has to fetch or delete.
	known  func(relative string, here *folderEntry) bool // Whether the engine has the file in its index for this PC.
	skip   func(relative string) bool                    // What this PC does not share.
	found  map[string]difference
}

type difference struct {
	digest uint64 // Of what is here.
	edit   bool   // The engine has another version of the same file.
}

func (c *folderComparison) compare(directory string, here *folderEntry, index []indexEntry) {
	indexed := make(map[string]bool, len(index))
	for _, latest := range index {
		indexed[latest.Name] = true
		relative, now := filepath.Join(directory, latest.Name), here.entries[latest.Name]
		_, coming := c.needed[relative]
		switch {
		case now == nil:
			if !coming && !c.skip(relative) {
				c.found[relative] = difference{digest: now.digest()}
			}
		case now.directory && latest.Type == "FILE_INFO_TYPE_DIRECTORY":
			c.compare(relative, now, latest.Children)
		case now.directory || latest.Type != "FILE_INFO_TYPE_FILE":
			c.found[relative] = difference{digest: now.digest()}
		case now.size != latest.Size || !sameTime(now.written, latest.ModTime):
			if !coming || !c.known(relative, now) {
				c.found[relative] = difference{now.digest(), true}
			}
		}
	}
	for name, now := range here.entries {
		if indexed[name] {
			continue
		}
		relative := filepath.Join(directory, name)
		switch _, leaving := c.needed[relative]; {
		case leaving && now.directory:
			c.compare(relative, now, nil)
		case !leaving || !c.known(relative, now):
			c.found[relative] = difference{digest: now.digest()}
		}
	}
}
