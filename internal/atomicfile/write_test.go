package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExchangeKeepsALaterVersion(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first.md"), filepath.Join(dir, "second.md")
	put := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name, want string) {
		t.Helper()
		if got, err := os.ReadFile(name); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v, want %q", filepath.Base(name), got, err, want)
		}
	}
	put(first, "read")
	put(second, "read")
	if err := errors.Join(Exchange(first, dir, []byte("read"), []byte("next")), Link(first, second, []byte("read"))); err != nil {
		t.Fatal(err)
	}
	a, errA := os.Stat(first)
	b, errB := os.Stat(second)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		t.Error("the names lead to different files", errA, errB)
	}
	check(first, "next")
	for _, later := range []string{"mine", "", "saved by somebody"} {
		for _, name := range []string{first, second} {
			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
			put(name, later)
		}
		if err := Exchange(first, dir, []byte("next"), []byte("last")); !errors.Is(err, ErrChanged) {
			t.Errorf("replaced %q: %v", later, err)
		}
		if err := Link(first, second, []byte("next")); !errors.Is(err, ErrChanged) {
			t.Errorf("linked in place of %q: %v", later, err)
		}
		check(first, later)
		check(second, later)
	}
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if err := Exchange(second, dir, nil, []byte("last")); !errors.Is(err, os.ErrNotExist) {
		t.Error("brought back a file that somebody has deleted:", err)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 1 {
		t.Errorf("left %v, %v", left, err)
	}
}

func TestReplaceWaitsForAReader(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "record.json")
	for _, content := range []string{"first", "second"} {
		reader, err := os.Open(file)
		if err == nil {
			time.AfterFunc(20*time.Millisecond, func() { reader.Close() })
		}
		if err := Replace(file, dir, []byte(content)); err != nil {
			t.Fatal("a reader made the replacement fail", err)
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != content {
			t.Fatalf("file = %q, %v", got, err)
		}
	}
	exists := Create(file, []byte("third"))
	if !errors.Is(exists, os.ErrExist) {
		t.Fatal("replaced an existing file", exists)
	}
	missing := Replace(filepath.Join(dir, "missing", "record.json"), dir, nil)
	if !errors.Is(missing, os.ErrNotExist) {
		t.Fatal(missing)
	}
	if inUse(exists) || inUse(missing) {
		t.Error("waits for the end of a failure that stays")
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 1 {
		t.Fatalf("left %v, %v", left, err)
	}
}
