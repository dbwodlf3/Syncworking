package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestListingSplitsPrefixesAndPreservesOrder(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 299; i >= 0; i-- {
		write(fmt.Sprintf("task-%032x.json", i))
	}
	id := strings.Repeat("f", 32)
	for _, name := range []string{"worker-a." + id + ".json", "worker-ab." + id + ".json",
		"activity-text-" + id + ".bin", "task-" + id + ".json.tmp", "task-invalid.json",
		"task-" + strings.ToUpper(id) + ".json", "task-" + id[1:] + ".json"} {
		write(name)
	}
	if err := os.Mkdir(filepath.Join(dir, "task-"+strings.Repeat("e", 32)+".json"), 0700); err != nil {
		t.Fatal(err)
	}
	list, err := ReadListing(dir)
	if err != nil {
		t.Fatal(err)
	}
	tasks := list.Records("task-")
	if len(tasks) != 300 {
		t.Fatalf("expected 300 task files, got %d", len(tasks))
	}
	for i, task := range tasks {
		if task.ID != fmt.Sprintf("%032x", i) {
			t.Fatalf("wrong order at %d: %s", i, task.ID)
		}
	}
	if workers := list.Records("worker-a."); len(workers) != 1 || workers[0].ID != id {
		t.Fatal("mixed workers of different folders", workers)
	}
	write("question-" + id + ".json")
	if len(list.Records("question-")) != 0 {
		t.Fatal("a new file changed the current enumeration")
	}
	if ids, err := RecordIDs(dir, "question-"); err != nil || !slices.Equal(ids, []string{id}) {
		t.Fatal("a new request did not see an arriving file", ids, err)
	}
}

func TestForgetRecordsOfOnlyOneProject(t *testing.T) {
	var cache Cache[string]
	a, b := t.TempDir(), t.TempDir()
	for _, dir := range []string{a, b} {
		for _, prefix := range []string{"task-", "closure-"} {
			name := prefix + strings.Repeat("a", 32) + ".json"
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := cache.Records(dir, prefix, func(id string) (string, bool, error) { return id, true, nil }); err != nil {
				t.Fatal(err)
			}
		}
	}
	cache.Forget(a)
	if len(cache.kept) != 2 || cache.kept[filepath.Join(b, "task-")] == nil || cache.kept[filepath.Join(b, "closure-")] == nil {
		t.Fatal("dropped records from a different project")
	}
}
