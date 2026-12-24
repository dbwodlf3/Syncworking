package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func TestReleaseUnregisteredProjectPorts(t *testing.T) {
	d := testDesktop(t)
	orphan := filepath.Join(d.library, strings.Repeat("2", 32)+".port")
	available, err := (&Desktop{library: t.TempDir()}).projectPort("fixture")
	if err != nil {
		t.Fatal(err)
	}
	putFixture(t, orphan, fmt.Sprint(available))
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(orphan, past, past); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(t.TempDir(), "syncthing.exe")
	putFixture(t, broken, "")
	if err := os.Chmod(broken, 0700); err != nil {
		t.Fatal(err)
	}
	_, err = d.CreateProjectWithFolders("default", "Draft", []string{t.TempDir()}, nil, broken)
	if err == nil {
		t.Fatal("expected startup error")
	}
	if ports, err := filepath.Glob(filepath.Join(d.library, "*.port")); err != nil || len(ports) != 0 || len(d.snapshot()) != 0 {
		t.Fatalf("unused session or reservation survived: %v, %v", ports, err)
	}
	entry := registerAgentProject(t, d, "Saved")
	ws, err := d.session(entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	port := filepath.Join(d.library, entry.ID+".port")
	d.releaseSession(entry.ID, ws, true)
	if _, err := os.Stat(port); err != nil {
		t.Fatal("saved port lost", err)
	}
	if err := d.RemoveProject(entry.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(port); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("removed project still reserved", err)
	}
	id := strings.Repeat("3", 32)
	first, err := d.session(id)
	if err != nil {
		t.Fatal(err)
	}
	second, err := d.session(id)
	if err != nil {
		t.Fatal(err)
	}
	d.releaseSession(id, first, true)
	if first != second || d.lookup(id) == nil {
		t.Fatal("active borrower lost its reservation")
	}
	d.releaseSession(id, second, true)
	if d.lookup(id) != nil {
		t.Fatal("idle unregistered session survived")
	}
}

func TestActivityIndexBudgetAndLegacyTrust(t *testing.T) {
	d := testDesktop(t)
	entry := registerAgentProject(t, d, "History")
	dir := d.projectManifestDir(entry)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	folder := entry.Project.Folders[0]
	device := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	now := time.Now().UTC()
	defer func(limit time.Duration) { activityIndexTime = limit }(activityIndexTime)
	activityIndexTime = 0 // Every request indexes one batch.
	const batches = 3
	for i := range batches {
		f := ActivityFile{FolderID: folder.ID, Folder: folder.Name, Path: "readme", Time: now.Add(time.Duration(i) * time.Second), AuthorVerified: true}
		b := ProjectContributor{DeviceID: device, Name: "Local", Files: []ActivityFile{f}}
		if err := manifest.Write(filepath.Join(dir, fmt.Sprintf("activity-%s-%020d.json", device, i)), b); err != nil {
			t.Fatal(err)
		}
	}
	path := "/api/v1/projects/" + entry.ID + "/activity"
	for range batches {
		credentialRequest(t, d, "manage-token", "GET", path, nil, 202, nil)
	}
	activityIndexTime = time.Minute
	var page struct {
		Total   int
		Changes []agentDeviceChange
	}
	credentialRequest(t, d, "manage-token", "GET", path, nil, 200, &page)
	if page.Total != 1 || len(page.Changes) != 1 || page.Changes[0].AuthorVerified || !page.Changes[0].Time.Equal(now.Add((batches-1)*time.Second)) {
		t.Fatal("unexpected latest change", page)
	}
	history := path + "/history?device_id=" + device + "&folder_id=" + folder.ID + "&path=readme&limit=1&offset=1"
	credentialRequest(t, d, "manage-token", "GET", history, nil, 200, &page)
	if page.Total != batches || len(page.Changes) != 1 || !page.Changes[0].Time.Equal(now.Add((batches-2)*time.Second)) {
		t.Fatal("unexpected history", page)
	}
	idx, err := d.activityIndexes.acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	credentialRequest(t, d, "manage-token", "GET", path, nil, 429, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	idx.listing = directoryListing{} // One that is still current needs no scan.
	if _, err := idx.advance(ctx, dir, entry.Project.ID); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled scan", err)
	}
	d.activityIndexes.release(idx)
	if err := os.Remove(filepath.Join(dir, fmt.Sprintf("activity-%s-%020d.json", device, batches-1))); err != nil {
		t.Fatal(err)
	}
	credentialRequest(t, d, "manage-token", "GET", history, nil, 200, &page)
	if page.Total != batches-1 {
		t.Fatal("removed batch still indexed", page)
	}
}
