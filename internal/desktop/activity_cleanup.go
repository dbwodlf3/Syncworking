package desktop

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const activityCleanupPause = 10 * time.Minute

// One refresh spends about this long on the cleanup, so that other work can continue.
var activityCleanupTime = 200 * time.Millisecond

type activityCleanup struct {
	folders        int // Number of removed folders so far.
	due            time.Time
	texts, batches []string // What is left of the history to clean up.
	index          *activityIndex
	revision       int64 // Of the index when it named the texts.
}

// cleanActivity deletes what was recorded about folders after their sharing ended.
// Otherwise their text would reach everyone who joins the project later. A device
// that was away can still bring in old records, so look again now and then.
func (s *syncSession) cleanActivity(indexes *activityIndexes) error {
	records, err := s.changeRecords()
	if err != nil {
		return err
	}
	var removed []string
	for _, record := range records {
		// Sync spreads each deletion, so only a removal that this PC already follows counts.
		if _, shared := s.project.FolderByID(record.RemoveID); !shared && projects.ValidFolderID(s.projectID, record.RemoveID) {
			removed = append(removed, record.RemoveID)
		}
	}
	if len(removed) != s.cleanup.folders || s.cleanup.due.IsZero() {
		s.cleanup = activityCleanup{folders: len(removed), due: time.Now()}
	}
	if time.Now().Before(s.cleanup.due) {
		return nil
	}
	until := time.Now().Add(activityCleanupTime)
	finished, err := s.cleanBaselines(removed, until)
	if len(removed) > 0 {
		cleaned := false
		failure := indexes.use(s.manifestDir, func(idx *activityIndex) (err error) {
			cleaned, err = s.cleanHistory(idx, removed, until)
			return err
		})
		finished = finished && cleaned
		if !errors.Is(failure, errActivityBusy) {
			err = errors.Join(err, failure)
		}
	}
	if finished {
		s.cleanup = activityCleanup{folders: len(removed), due: time.Now().Add(activityCleanupPause)}
	}
	return err
}

func (s *syncSession) cleanBaselines(removed []string, until time.Time) (finished bool, err error) {
	root, err := os.OpenRoot(filepath.Join(filepath.Dir(s.manifestDir), activityBaselines))
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return false, err
	}
	renamed := s.activitySeeded()
	var obsolete []string
	for _, file := range files {
		// A name by a version up to 1.0.13 does not tell the folder. Copies that are
		// still in use have their new name once every file has been looked at.
		end := strings.LastIndexByte(file.Name(), '-')
		if end < 0 && renamed || end >= 0 && slices.Contains(removed, file.Name()[:end]) {
			obsolete = append(obsolete, file.Name())
		}
	}
	left, err := removeActivityFiles(root, obsolete, until)
	return len(left) == 0, err
}

// removeBaselines deletes this PC's copies of the files in a project that it leaves.
// The rest of the profile keeps its identity for a later return.
func removeBaselines(profile string) error {
	if err := os.RemoveAll(filepath.Join(profile, activityBaselines)); err != nil {
		log.Printf("leaving a project: %v", err)
		return errors.New("이 PC에 보관한 텍스트 사본을 삭제하지 못했습니다. 다시 시도하세요")
	}
	return nil
}

func (s *syncSession) cleanHistory(idx *activityIndex, removed []string, until time.Time) (finished bool, err error) {
	root, err := os.OpenRoot(s.manifestDir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	left := &s.cleanup
	if len(left.batches) == 0 {
		// Only the batches tell which texts belong to a folder, so they go last.
		if finished, err := s.cleanTexts(root, idx, removed, until); err != nil || !finished {
			return false, err
		}
		if left.batches, err = idx.batchesOf(context.Background(), removed, s.deviceID); err != nil {
			return false, err
		}
	}
	left.batches, err = cleanInTurn(left.batches, until, func(name string) error { return s.cleanBatch(root, name, removed) })
	return len(left.batches) == 0, err
}

func (s *syncSession) cleanTexts(root *os.Root, idx *activityIndex, removed []string, until time.Time) (finished bool, err error) {
	if complete, err := s.knowsHistory(idx); err != nil || !complete {
		return false, err
	}
	left := &s.cleanup
	// A new report can use a text again. As long as none arrives, there is no need
	// to search a long history at every refresh.
	if left.index != idx || left.revision != idx.revision {
		texts, err := idx.textsOf(context.Background(), removed)
		if err != nil {
			return false, err
		}
		for i, hash := range texts {
			texts[i] = activityVersionName(hash)
		}
		left.texts, left.index, left.revision = texts, idx, idx.revision
	}
	left.texts, err = removeActivityFiles(root, left.texts, until)
	return len(left.texts) == 0, err
}

// knowsHistory reports whether the index covers every report of the project. A report
// that is missing there may refer to a text that only a removed folder seems to use.
func (s *syncSession) knowsHistory(idx *activityIndex) (bool, error) {
	if _, err := os.Lstat(newActivityJournal(s.manifestDir, s.projectID).pendingPath); !os.IsNotExist(err) {
		return false, err // This PC has not published its last report yet.
	}
	var records engineFolder
	if err := s.api(http.MethodGet, "db/status?folder="+s.projectID+"-manifest", nil, &records); err != nil {
		return false, err
	}
	// The device that has the missing ones can be away. Do not wait for it forever.
	if records.state() != "idle" || records.NeedTotalItems > 0 && time.Since(s.cleanup.due) < activityCleanupPause {
		return false, nil
	}
	if ready, err := idx.advance(context.Background(), s.manifestDir, s.projectID); err != nil || !ready {
		return false, err
	}
	// Reading a long directory in steps misses a report that arrives meanwhile.
	info, err := os.Stat(s.manifestDir)
	return err == nil && info.ModTime().Equal(idx.listing.modified), err
}

// cleanBatch takes the entries of removed folders out of a batch. It leaves a damaged
// file alone, because other devices can still have it intact.
func (s *syncSession) cleanBatch(root *os.Root, name string, removed []string) error {
	batch, verified, err := loadActivityBatch(root, s.projectID, name)
	if err != nil {
		return err
	}
	recorded := len(batch.Files)
	batch.Files = slices.DeleteFunc(batch.Files, func(file ActivityFile) bool {
		return slices.Contains(removed, file.FolderID) || !file.valid(s.projectID)
	})
	if len(batch.Files) == recorded {
		return nil
	}
	if len(batch.Files) == 0 {
		return root.Remove(name)
	}
	if verified {
		if err := batch.sign(filepath.Dir(s.manifestDir), s.projectID, name); err != nil {
			return err
		}
	}
	return manifest.Write(filepath.Join(s.manifestDir, name), batch)
}

func removeActivityFiles(root *os.Root, names []string, until time.Time) (left []string, err error) {
	return cleanInTurn(names, until, func(name string) error {
		if err := root.Remove(name); !os.IsNotExist(err) {
			return err
		}
		return nil
	})
}

// cleanInTurn returns the names that are left when the time is up. A file that
// someone is still reading waits behind the others.
func cleanInTurn(names []string, until time.Time, clean func(name string) error) (left []string, err error) {
	for i, name := range names {
		if i > 0 && !time.Now().Before(until) {
			return slices.Concat(names[i:], left), err
		}
		if failure := clean(name); failure != nil {
			left = append(left, name)
			if err == nil {
				err = failure
			}
		}
	}
	return left, err
}
