package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIdleActivityScanDoesNotRewriteBatches(t *testing.T) {
	a := startActivity(t, 1)
	a.save(0, "one.txt", "first")
	a.publish()
	a.save(0, "two.txt", "second")
	a.publish()
	a.checkHistory("one.txt", "first")
	idx, err := a.d.activityIndexes.acquire(a.manifestDir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.d.activityIndexes.release(idx)
	writes := func() int64 {
		t.Helper()
		var n int64
		if err := idx.db.QueryRow("SELECT total_changes()").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := writes()
	// Simulate a heartbeat changing the directory, with the same activity.
	putFixture(t, filepath.Join(a.manifestDir, "unrelated.json"), "ok")
	idx.listing = directoryListing{}
	activityIndexTime = 0
	for n := 0; ; n++ {
		ready, err := idx.advance(t.Context(), a.manifestDir, a.projectID)
		if err != nil || n > 100 {
			t.Fatalf("index did not finish: %v", err)
		}
		if ready {
			break
		}
	}
	if n := writes() - before; n != 0 || idx.unseen != nil {
		t.Fatalf("unchanged scan wrote %d rows or retained file metadata", n)
	}
}

func TestActivityIndexLargeInventoryAndReturnToSmallScan(t *testing.T) {
	a := startActivity(t, 1)
	a.save(0, "keep.txt", "kept")
	a.publish()
	a.checkHistory("keep.txt", "kept")
	idx, err := a.d.activityIndexes.acquire(a.manifestDir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.d.activityIndexes.release(idx)
	// Simulate a large history whose obsolete batches have been removed.
	if _, err := idx.db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<8200)
		INSERT INTO batches(name, modified, size, seen) SELECT 'gone-' || x, 1, 1, 0 FROM n`); err != nil {
		t.Fatal(err)
	}
	idx.listing = directoryListing{}
	activityIndexTime = 0
	if ready, err := idx.advance(t.Context(), a.manifestDir, a.projectID); err != nil || ready || idx.unseen != nil {
		t.Fatal("large directory did not use incremental indexing", ready, err)
	}
	activityIndexTime = time.Minute
	if ready, err := idx.advance(t.Context(), a.manifestDir, a.projectID); err != nil || !ready {
		t.Fatal("large inventory failed", ready, err)
	}
	versions, err := idx.batchVersions(t.Context())
	if err != nil || len(versions) != 1 {
		t.Fatalf("expected one surviving batch, got %d: %v", len(versions), err)
	}
	for name := range versions {
		if err := os.Remove(filepath.Join(a.manifestDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	idx.listing = directoryListing{}
	if ready, err := idx.advance(t.Context(), a.manifestDir, a.projectID); err != nil || !ready {
		t.Fatal(ready, err)
	}
	var left int
	if err := idx.db.QueryRow("SELECT COUNT(*) FROM events").Scan(&left); err != nil || left != 0 {
		t.Fatal("deleted batch left active rows", left, err)
	}
}

func TestActivityDisconnectReleasesIndexAfterRead(t *testing.T) {
	a := startActivity(t, 1)
	a.save(0, "keep.txt", "version")
	a.publish()
	a.checkHistory("keep.txt", "version")
	pool := &a.d.activityIndexes
	idx, err := pool.acquire(a.manifestDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.d.RemoveProject(a.entry.ID); err != nil {
		t.Fatal(err)
	}
	if idx.db == nil || idx.db.Ping() != nil {
		t.Fatal("disconnect interrupted an active history reader")
	}
	pool.release(idx)
	if idx.db != nil || len(pool.open) != 0 {
		t.Fatal("left the removed project open after the reader returned")
	}
	if len(a.records()) == 0 {
		t.Fatal("disconnect deleted the published history")
	}
}
