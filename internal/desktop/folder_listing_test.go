package desktop

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCompareFolder(t *testing.T) {
	written := time.Date(2026, 5, 6, 12, 0, 0, 1234500, time.UTC)
	type entries = map[string]*folderEntry
	file := func(size int64) *folderEntry { return &folderEntry{size: size, written: written} }
	directory := func(content entries) *folderEntry { return &folderEntry{directory: true, entries: content} }
	// Other systems keep more digits of a time than Windows.
	indexed := func(name string, size int64) indexEntry {
		return indexEntry{Name: name, Type: "FILE_INFO_TYPE_FILE", ModTime: written.Add(99), Size: size}
	}
	indexedDirectory := func(name string, children ...indexEntry) indexEntry {
		return indexEntry{Name: name, Type: "FILE_INFO_TYPE_DIRECTORY", Children: children}
	}
	for _, tc := range []struct {
		name   string
		here   entries // The engine knows the files with one byte as this PC's.
		index  []indexEntry
		needed string
		want   []string
	}{
		{"nothing", entries{"a": file(1), "b": directory(entries{"c": file(2)})}, []indexEntry{indexed("a", 1), indexedDirectory("b", indexed("c", 2))}, "", nil},
		{"edits", entries{"a": {size: 1, written: written.Add(100)}, "b": directory(entries{"c": file(3)})}, []indexEntry{indexed("a", 1), indexedDirectory("b", indexed("c", 2))}, "", []string{"a (edit)", "b/c (edit)"}},
		{"new files", entries{"a": file(1), "b": directory(entries{"c": file(1)}), "d": directory(entries{"e": file(1)})}, []indexEntry{indexedDirectory("b")}, "", []string{"a", "b/c", "d"}},
		{"deleted files", entries{"b": directory(nil)}, []indexEntry{indexed("a", 1), indexedDirectory("b", indexed("c", 2)), indexedDirectory("d", indexed("e", 1))}, "", []string{"a", "b/c", "d"}},
		{"a directory in place of a file", entries{"a": directory(entries{"b": file(1)})}, []indexEntry{indexed("a", 1)}, "", []string{"a"}},
		{"a file in place of a directory", entries{"a": file(1)}, []indexEntry{indexedDirectory("a", indexed("b", 1))}, "", []string{"a"}},
		{"what this PC does not share", nil, []indexEntry{indexed("skipped", 1)}, "", nil},
		{"a new file on its way", nil, []indexEntry{indexed("a", 2)}, "a", nil},
		{"a new version on its way", entries{"a": file(1)}, []indexEntry{indexed("a", 2)}, "a", nil},
		{"an edit of a file on its way", entries{"a": file(3)}, []indexEntry{indexed("a", 2)}, "a", []string{"a (edit)"}},
		{"a file to be deleted", entries{"a": file(1)}, nil, "a", nil},
		{"an edit of a file to be deleted", entries{"a": file(3)}, nil, "a", []string{"a"}},
		{"a new file in a directory to be deleted", entries{"b": directory(entries{"c": file(1), "new": file(1)})}, nil, "b b/c", []string{"b/new"}},
	} {
		c := folderComparison{
			needed: make(map[string]neededFile), found: make(map[string]difference),
			known: func(_ string, here *folderEntry) bool { return !here.directory && here.size == 1 },
			skip:  func(name string) bool { return name == "skipped" },
		}
		for _, name := range strings.Fields(tc.needed) {
			c.needed[filepath.FromSlash(name)] = neededFile{}
		}
		c.compare(".", directory(tc.here), tc.index)
		var got []string
		for _, path := range slices.Sorted(maps.Keys(c.found)) {
			name := filepath.ToSlash(path)
			if c.found[path].edit {
				name += " (edit)"
			}
			got = append(got, name)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestFolderDigest(t *testing.T) {
	folder := func(change func(inner *folderEntry)) uint64 {
		inner := &folderEntry{size: 1, written: time.Unix(1, 0), created: 1, changed: 1}
		if change != nil {
			change(inner)
		}
		return (&folderEntry{directory: true, entries: map[string]*folderEntry{
			"a": {size: 1}, "b": {size: 2}, "c": {directory: true, entries: map[string]*folderEntry{"d": inner}},
		}}).digest()
	}
	same := folder(nil)
	if folder(nil) != same {
		t.Error("two digests of the same content")
	}
	for name, change := range map[string]func(*folderEntry){
		"size": func(e *folderEntry) { e.size++ }, "written": func(e *folderEntry) { e.written = e.written.Add(100) },
		"created": func(e *folderEntry) { e.created++ }, "changed": func(e *folderEntry) { e.changed++ },
		"kind": func(e *folderEntry) { e.directory = true },
	} {
		if folder(change) == same {
			t.Errorf("%s: the same digest", name)
		}
	}
	var missing *folderEntry
	empty := folderEntry{directory: true}
	if missing.digest() == 0 || missing.digest() == empty.digest() {
		t.Error("a missing entry has the digest of others")
	}
	if later := (folderEntry{directory: true, written: time.Now(), changed: 1}); later.digest() != empty.digest() {
		t.Error("the times of a directory count")
	}
}
