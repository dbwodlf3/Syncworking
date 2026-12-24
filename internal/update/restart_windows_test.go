package update

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

const fixtureMode = "SYNCWORKING_TEST_UPDATE_PROCESS"
const oldImageMarker = "\nSyncworking previous test build\n"

func TestMain(m *testing.M) {
	if os.Getenv(fixtureMode) == "1" {
		updater.HandleHelperMode()
		if err := runUpdateFixture(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runUpdateFixture() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	image, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	if !bytes.HasSuffix(image, []byte(oldImageMarker)) {
		// The replacement process, launched by the real Wails helper.
		return os.WriteFile(filepath.Join(dir, "restarted"), []byte(fmt.Sprintf("%x", sha256.Sum256(image))), 0600)
	}
	next, err := os.ReadFile(filepath.Join(dir, "next-image"))
	if err != nil {
		return err
	}
	http.DefaultTransport = &releaseServer{tag: "v1.2.3", image: next}
	host := &testHost{}
	m, err := New("v1.0.1", updater.New(host), nil)
	if err != nil {
		return err
	}
	defer m.Close()
	version, err := m.Prepare()
	if err != nil {
		return err
	}
	// Hand over to the real Windows swap helper.
	if err := m.Restart(version, func() error { return nil }); err != nil || !host.quit {
		return fmt.Errorf("restart into %s: %v (quit %t)", version, err, host.quit)
	}
	return nil
}

func TestWindowsUpdateRestartsIntoVerifiedImage(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "Syncworking.exe")
	// A PE overlay lets two copies of the test executable have different
	// digests while running the same harness. Only the disposable copy runs.
	if err := os.WriteFile(filepath.Join(dir, "next-image"), image, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, append(bytes.Clone(image), oldImageMarker...), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), target)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), fixtureMode+"=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("previous app: %s: %v", output, err)
	}
	want := fmt.Sprintf("%x", sha256.Sum256(image))
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); {
		data, err := os.ReadFile(filepath.Join(dir, "restarted"))
		// Windows keeps the file of a program that still runs, also of the helper.
		programs, _ := filepath.Glob(target + "*")
		if err == nil && string(data) == want && !slices.ContainsFunc(programs, func(name string) bool { return os.Remove(name) != nil }) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("replacement executable did not start and exit")
}
