package manifest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCacheReadsOnlyChangedRecords(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "manifest")
	var cache Cache[string]
	var reads []string
	list := func() []string {
		t.Helper()
		reads = nil
		records, err := cache.Records(dir, "note-", func(id string) (string, bool, error) {
			reads = append(reads, id[:1])
			return ReadIntact[string](filepath.Join(dir, "note-"+id+".json"))
		})
		if err != nil {
			t.Fatal(err)
		}
		return records
	}
	if records := list(); len(records) != 0 {
		t.Fatal("found records in a missing directory", records)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	write := func(id, data string, at time.Time) {
		t.Helper()
		path := filepath.Join(dir, "note-"+strings.Repeat(id, 32)+".json")
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	check := func(step string, records, read []string) {
		t.Helper()
		if got := list(); !slices.Equal(got, records) || !slices.Equal(reads, read) {
			t.Fatalf("%s: listed %q after reading %q, want %q after %q", step, got, reads, records, read)
		}
	}
	write("a", `"one"`, past)
	write("b", `"two`, past) // Damaged.
	write("c", `"three"`, past)
	check("cold", []string{"one", "three"}, []string{"a", "b", "c"})
	check("unchanged", []string{"one", "three"}, nil)
	write("a", `"uno"`, past.Add(time.Second)) // The same size.
	write("b", `"dos!"`, past)
	check("changed", []string{"uno", "dos!", "three"}, []string{"a", "b"})
	if err := os.Remove(filepath.Join(dir, "note-"+strings.Repeat("b", 32)+".json")); err != nil {
		t.Fatal(err)
	}
	check("removed", []string{"uno", "three"}, nil)
	now := time.Now().Add(time.Minute) // It stays recent for the rest of the test.
	write("c", `"3rd__"`, now)
	check("recent", []string{"uno", "3rd__"}, []string{"c"})
	write("c", `"trois"`, now) // The same size within the same tick.
	check("same tick", []string{"uno", "trois"}, []string{"c"})
	locked := &fs.PathError{Op: "open", Path: "note", Err: fs.ErrPermission}
	if _, err := cache.Records(dir, "note-", func(string) (string, bool, error) { return "", false, locked }); !errors.Is(err, fs.ErrPermission) {
		t.Fatal("an unreadable file was left out without a word", err)
	}
	check("readable again", []string{"uno", "trois"}, []string{"c"})
}
