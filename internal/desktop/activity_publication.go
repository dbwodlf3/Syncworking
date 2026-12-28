package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

// Batches sync through the manifest directory. Pending records and the audit
// cursor belong to the local profile and must survive an interrupted publish.
type activityJournal struct {
	directory, projectID    string
	cursorPath, pendingPath string
}

func newActivityJournal(directory, projectID string) activityJournal {
	profile := filepath.Dir(directory)
	return activityJournal{
		directory: directory, projectID: projectID,
		cursorPath:  filepath.Join(profile, "activity-cursor.json"),
		pendingPath: filepath.Join(profile, "activity-pending.json"),
	}
}

func activityBatchFile(deviceID string, position int64) string {
	return fmt.Sprintf("activity-%s-%020d.json", deviceID, position)
}

// Keep the exact batch locally until both the shared report and its local
// cursor are durable. A retry must not recapture a later version of a file.
type activityPublication struct {
	Start                  int64
	Next                   activityCursor
	Batch                  ProjectContributor
	Certificate, Signature []byte `json:",omitempty"`
}

func (j activityJournal) commit(p activityPublication) error {
	if err := j.publish(p); err != nil {
		return err
	}
	if err := manifest.Write(j.cursorPath, p.Next); err != nil {
		return err
	}
	return os.Remove(j.pendingPath)
}

func (j activityJournal) publish(p activityPublication) error {
	name := activityBatchFile(p.Batch.DeviceID, p.Start)
	batch := activityBatch{ProjectContributor: p.Batch, deviceSignature: deviceSignature{p.Certificate, p.Signature}}
	files := batch.accepted(j.projectID)
	if len(files) == 0 {
		return nil
	}
	if !slices.Equal(files, batch.Files) {
		p.Batch.Files, batch.Files = files, files
		batch.deviceSignature = deviceSignature{}
	}
	if batch.Signature == nil && batch.Certificate == nil {
		if err := batch.sign(filepath.Dir(j.directory), j.projectID, name); err != nil {
			return err
		}
		// Persist the signature with the pending record before publishing it.
		// ECDSA may produce different valid signatures for an identical payload.
		p.Certificate, p.Signature = batch.Certificate, batch.Signature
		if err := manifest.Write(j.pendingPath, p); err != nil {
			return err
		}
	}
	return manifest.Write(filepath.Join(j.directory, name), batch)
}

// resume finishes an interrupted publication. Drop a record that cannot be used
// again: the cursor moves last, so its events are still ahead in the log.
func (j activityJournal) resume(deviceID string) error {
	data, err := atomicfile.ReadRegular(j.pendingPath, activityBatchLimit)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil && !errors.Is(err, fs.ErrInvalid) && !errors.Is(err, atomicfile.ErrTooLarge) {
		return err
	}
	var p activityPublication
	if json.Unmarshal(data, &p) != nil || !p.usable(j.projectID, deviceID) {
		log.Printf("file activity of project %s: dropped a damaged unfinished report", j.projectID)
		return os.Remove(j.pendingPath)
	}
	return j.commit(p)
}

// An upgrade may resume a batch assembled under older privacy rules.
// Authenticate the original before publish filters and re-signs any remainder.
func (p activityPublication) usable(projectID, deviceID string) bool {
	batch := activityBatch{ProjectContributor: p.Batch, deviceSignature: deviceSignature{p.Certificate, p.Signature}}
	_, acceptable := batch.verify(projectID, activityBatchFile(deviceID, p.Start))
	return acceptable && p.Batch.DeviceID == deviceID && p.Start >= 0 && p.Next.position() > p.Start
}

// loadCursor returns the place to continue from. The cursor and the log are
// private bookkeeping that may be deleted or damaged. Continue at the end then:
// this misses a few events, but going back would report old edits as new ones.
func (j activityJournal) loadCursor(size int64) (activityCursor, error) {
	cursor, found, err := manifest.ReadIntact[activityCursor](j.cursorPath)
	if err != nil {
		return cursor, err
	}
	usable := found && cursor.Offset >= 0 && cursor.Offset <= size && cursor.position() >= 0
	if !usable {
		if size > 0 {
			log.Printf("file activity of project %s: lost the position in the log and continue at its end", j.projectID)
		}
		cursor.restart(size)
	}
	if cursor.Scanned == nil {
		cursor.Scanned = make(map[string]bool)
	}
	if cursor.Sequences == nil {
		cursor.Sequences = make(map[string]int64)
	}
	if usable && !cursor.HistoryStart.IsZero() {
		return cursor, nil
	}
	if cursor.HistoryStart.IsZero() {
		cursor.HistoryStart = time.Now()
	}
	return cursor, manifest.Write(j.cursorPath, cursor)
}

// One refresh spends about this long on publishing, which leaves most of the time
// between two refreshes to everything else.
var activityPublicationTime = 500 * time.Millisecond

// publishActivity continues after a large transfer until it has caught up.
func (session *syncSession) publishActivity() error {
	if !deviceIDPattern.MatchString(session.deviceID) {
		return nil
	}
	journal := newActivityJournal(session.manifestDir, session.projectID)
	if err := journal.resume(session.deviceID); err != nil {
		return err
	}
	audit, err := os.Open(filepath.Join(filepath.Dir(session.manifestDir), activityAuditFile))
	if err != nil {
		return err
	}
	defer audit.Close()
	info, err := audit.Stat()
	if err != nil {
		return err
	}
	cursor, err := journal.loadCursor(info.Size())
	if err != nil {
		return err
	}
	for until := time.Now().Add(activityPublicationTime); cursor.Offset < info.Size() && time.Now().Before(until); {
		start := cursor.Offset
		if err := session.publishBatch(journal, &cursor, io.NewSectionReader(audit, start, info.Size()-start)); err != nil {
			return err
		}
		if cursor.Offset == start {
			return nil // The last line is still being written.
		}
	}
	if cursor.Offset == info.Size() {
		session.seedActivityBaselines(cursor.Scanned)
	}
	return nil
}

func (session *syncSession) publishBatch(journal activityJournal, cursor *activityCursor, audit io.Reader) error {
	start := cursor.position()
	scan := activityScan{session: session, cursor: cursor}
	if err := scan.read(audit); err != nil {
		return err
	}
	if cursor.position() == start {
		return nil // A partial line has not advanced the durable position.
	}
	if len(scan.files) == 0 {
		return manifest.Write(journal.cursorPath, cursor)
	}
	// A power cut can bring back an older cursor. Never replace a batch that
	// was already published from the same place.
	if _, err := os.Lstat(filepath.Join(session.manifestDir, activityBatchFile(session.deviceID, start))); err == nil {
		return manifest.Write(journal.cursorPath, cursor)
	} else if !os.IsNotExist(err) {
		return err
	}
	batch := ProjectContributor{DeviceID: session.deviceID, Files: scan.files}
	if session.deviceName != nil {
		batch.Name = session.deviceName()
	}
	publication := activityPublication{Start: start, Next: *cursor, Batch: batch}
	if err := manifest.Write(journal.pendingPath, publication); err != nil {
		return err
	}
	return journal.commit(publication)
}

// updateActivity keeps the history up to date. Files sync without it, so a
// problem goes to the log and does not mark the project as failed.
func (session *syncSession) updateActivity(indexes *activityIndexes) {
	problem := ""
	if err := errors.Join(session.publishActivity(), session.cleanActivity(indexes)); err != nil {
		problem = err.Error()
	}
	if problem != "" && problem != session.activityProblem {
		log.Printf("file activity of project %s: %s", session.projectID, problem)
	}
	session.activityProblem = problem
}
