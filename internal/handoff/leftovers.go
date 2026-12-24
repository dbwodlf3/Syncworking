package handoff

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// temporaryName recognizes the random numbers of os.MkdirTemp, except for the few
// that are short. People keep the profiles of their programs in the same directory
// and can put scripts beside them, for example in run-tests or app-2026.
var temporaryName = regexp.MustCompile(`^(?:` + runPrefix + `|` + appPrefix + `)[0-9]{9,10}$`)

// RemoveLeftovers deletes what a crash left behind: private copies of inputs
// and results, and result directories in the shared folders that were never
// completed. Call it before the receiver starts work. Another Syncworking
// process that runs a program in the same state keeps everything. A registered
// folder that is unavailable has no session.
func (l *ProgramLoader) RemoveLeftovers(folders map[string]*Session) {
	if l.directory == "" || l.shared {
		return
	}
	for _, name := range []string{programLock, appLock} {
		lock, err := lockRunner(filepath.Join(l.directory, name))
		if err != nil || lock == nil {
			return
		}
		defer lock.Close()
	}
	entries, _ := os.ReadDir(l.directory)
	for _, entry := range entries {
		id, run := strings.CutPrefix(entry.Name(), runPrefix)
		ours := run && projects.ValidID(id) || temporaryName.MatchString(entry.Name())
		if !entry.IsDir() || !ours || run && l.unpublished(folders, id) {
			continue
		}
		os.RemoveAll(filepath.Join(l.directory, entry.Name()))
	}
	for _, folder := range folders {
		if folder != nil {
			folder.removeStaging()
		}
	}
}

// unpublished finds a finished run whose result is still wanted.
func (l *ProgramLoader) unpublished(folders map[string]*Session, id string) bool {
	for folderID, folder := range folders {
		var receipt programReceipt
		found, err := manifest.Read(filepath.Join(l.directory, folderID+"-"+id+runClaimSuffix), &receipt)
		if !found && err != nil {
			return true // Another program can keep the file open for a moment.
		}
		if found && err == nil && receipt.Outputs == nil {
			if folder == nil {
				return true
			}
			d, err := folder.detail(id)
			return err != nil || !terminalReport(d.Report.Status)
		}
	}
	return false
}

func (s *Session) removeStaging() {
	share, err := os.OpenRoot(s.root)
	if err != nil {
		return
	}
	defer share.Close()
	results, err := share.OpenRoot("handoffs")
	if err != nil {
		return
	}
	defer results.Close()
	entries, _ := fs.ReadDir(results.FS(), ".")
	for _, entry := range entries {
		if entry.IsDir() && isStaging(entry.Name()) {
			results.RemoveAll(entry.Name())
		}
	}
}

func isStaging(name string) bool {
	id, staged := strings.CutSuffix(name, stagingSuffix)
	// Versions up to v1.0.13 used a name of the second kind.
	return staged && projects.ValidID(id) || strings.HasPrefix(name, ".syncthing.") && strings.HasSuffix(name, ".tmp")
}
