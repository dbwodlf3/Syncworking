package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"golang.org/x/sys/windows/registry"
)

// runDecision is what the person at this PC has decided about commands of a
// project device. Without one they are asked at its first command.
type runDecision struct {
	Allowed bool
	Decided time.Time
	PC      string
	Nearby  string // The other PC. Its device ID differs in each project.
	Name    string // Its name at that time.
}

// The directory is private to this PC. In a synchronized folder another PC
// could write its own permission.
func runDecisions(profile string) string { return filepath.Join(profile, "peer-runs") }

func readRunDecision(profile, device string) (decision runDecision, decided bool) {
	if !deviceIDPattern.MatchString(device) {
		return runDecision{}, false
	}
	found, err := manifest.Read(filepath.Join(runDecisions(profile), device+".json"), &decision)
	if err != nil || !found || decision.PC == "" || decision.PC != thisWindows() {
		return runDecision{}, false
	}
	return decision, true
}

func saveRunDecision(peer secretPeer, device string, allowed bool) error {
	if !deviceIDPattern.MatchString(device) {
		return errors.New("invalid device ID")
	}
	pc := thisWindows()
	if pc == "" {
		return errors.New("cannot identify this Windows installation")
	}
	if err := os.MkdirAll(runDecisions(peer.profile), 0700); err != nil {
		return err
	}
	return atomicfile.WriteJSON(filepath.Join(runDecisions(peer.profile), device+".json"), runDecision{allowed, time.Now().UTC(), pc, peer.nearbyID, peer.name})
}

// thisWindows identifies the installation, so that nobody can run commands on
// a new PC only because the files of this account were copied to it.
var thisWindows = sync.OnceValue(func() string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return ""
	}
	defer key.Close()
	id, _, err := key.GetStringValue("MachineGuid")
	if err != nil || id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("Syncworking peer runs\x00" + id))
	return hex.EncodeToString(sum[:])
})

func (d *Desktop) runDecision(peer secretPeer, device string) (decision runDecision, decided bool) {
	decision, decided = readRunDecision(peer.profile, device)
	if !decision.Allowed {
		return decision, decided
	}
	roots, err := d.registeredProgramRoots()
	if err != nil || privateSSHPath(runDecisions(peer.profile), roots) != nil {
		return runDecision{}, false
	}
	return decision, true
}

// holdRunDecisions lets nobody save a decision until the returned function is
// called. It comes before the locks of a session.
func (d *Desktop) holdRunDecisions() (release func()) {
	d.lent.decisions.Lock()
	return d.lent.decisions.Unlock
}

// forgetRunDecisions is for a project that this PC joins again. A program can
// have kept the old files from being deleted.
func forgetRunDecisions(profile string) error { return os.RemoveAll(runDecisions(profile)) }

// withdrawRuns forgets the decision about a device, or about all devices of the
// project without one, and ends what they are running. This also counts for an
// answer that is about to be saved.
func (d *Desktop) withdrawRuns(entry projects.Entry, device string) error {
	if device != "" && !deviceIDPattern.MatchString(device) {
		return errors.New("invalid device ID")
	}
	d.lent.saving.Lock()
	defer d.lent.saving.Unlock()
	path := runDecisions(filepath.Dir(d.projectManifestDir(entry)))
	if device != "" {
		path = filepath.Join(path, device+".json")
	}
	err := os.RemoveAll(path)
	d.lent.stop(entry.ID, device, 0)
	return err
}
