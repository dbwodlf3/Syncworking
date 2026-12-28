package conflicts

import (
	"cmp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// ScanStats lives with the local conflict snapshot. Only the current walk
// retains directory names. Reading the snapshot never starts another walk.
type ScanStats struct {
	FullScans           int         `json:"full_scans"`
	Latest              ScanSample  `json:"latest"`
	Previous            *ScanSample `json:"previous,omitempty"`
	LargestTrees        []ScanTree  `json:"largest_trees,omitempty"`
	TargetedDirectories int         `json:"targeted_directories"`
	TargetedEntries     int         `json:"targeted_entries"`
}

type ScanSample struct {
	FinishedAt  time.Time  `json:"finished_at"`
	ElapsedMS   int64      `json:"elapsed_ms"`
	Status      ScanStatus `json:"status"`
	Rules       string     `json:"rules" jsonschema:"loaded, missing or unreadable .stignore on this PC."`
	Directories int        `json:"directories"`
	Entries     int        `json:"entries" jsonschema:"Names read, including skipped directory entries. No file contents or byte estimates."`
	Skipped     int        `json:"skipped_directories" jsonschema:"Excluded or private directory roots skipped without enumerating their children."`
	ByRule      int        `json:"skipped_by_rules" jsonschema:"Subset skipped by .stignore after built-in private directory checks."`
}

// ScanTree ranks by observed directory entries, not by transfer volume.
type ScanTree struct {
	Path           string `json:"path"`
	Entries        int    `json:"entries"`
	BusiestDir     string `json:"busiest_directory,omitempty"`
	BusiestEntries int    `json:"busiest_entries,omitempty"`
}

// StatsForFolder applies the same registration and physical-root checks as
// ForFolder. A retargeted root link gets no earlier history.
func (s Snapshot) StatsForFolder(folder projects.Folder, physical string) *ScanStats {
	scan, ok := s.byFolder[folder.ID]
	if !ok || scan.registered != folder.Path || scan.physical != physical || scan.stats.FullScans == 0 {
		return nil
	}
	stats := scan.stats
	stats.LargestTrees = slices.Clone(stats.LargestTrees)
	if stats.Previous != nil {
		previous := *stats.Previous
		stats.Previous = &previous
	}
	return &stats
}

func (stats *ScanStats) begin(previous folderScan, root, physical string) {
	stats.FullScans = 1
	if previous.registered == root && previous.physical == physical && previous.stats.FullScans > 0 {
		stats.FullScans += previous.stats.FullScans
		last := previous.stats.Latest
		stats.Previous = &last
		stats.TargetedDirectories = previous.stats.TargetedDirectories
		stats.TargetedEntries = previous.stats.TargetedEntries
	}
}

// A depth-first walk finishes a whole top-level directory before starting
// another one. Only the current tree and the five largest totals are needed.
func (stats *ScanStats) record(tree *ScanTree, dir string, entries int) {
	stats.Latest.Directories++
	stats.Latest.Entries += entries
	if dir == "." {
		return
	}
	top, _, _ := strings.Cut(dir, "/")
	if tree.Path != top {
		stats.keep(*tree)
		*tree = ScanTree{Path: top}
	}
	tree.Entries += entries
	if entries > tree.BusiestEntries && reportableDir(dir) {
		tree.BusiestDir, tree.BusiestEntries = dir, entries
	}
}

func reportableDir(dir string) bool {
	return len(dir) <= 256 && utf8.ValidString(dir) && strings.IndexFunc(dir, unicode.IsControl) < 0
}

func (stats *ScanStats) keep(tree ScanTree) {
	if tree.Entries == 0 || !reportableDir(tree.Path) {
		return
	}
	const limit = 5
	if len(stats.LargestTrees) == limit {
		last := stats.LargestTrees[limit-1]
		if tree.Entries < last.Entries || tree.Entries == last.Entries && tree.Path >= last.Path {
			return
		}
	}
	stats.LargestTrees = append(stats.LargestTrees, tree)
	slices.SortFunc(stats.LargestTrees, func(a, b ScanTree) int {
		return cmp.Or(cmp.Compare(b.Entries, a.Entries), strings.Compare(a.Path, b.Path))
	})
	if len(stats.LargestTrees) > limit {
		stats.LargestTrees = stats.LargestTrees[:limit]
	}
}
