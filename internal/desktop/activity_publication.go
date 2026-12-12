package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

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
	name := fmt.Sprintf("activity-%s-%020d.json", p.Batch.DeviceID, p.Start)
	batch := activityBatch{ProjectContributor: p.Batch, deviceSignature: deviceSignature{p.Certificate, p.Signature}}
	// An upgrade may resume a batch assembled under older privacy rules.
	// Authenticate the original before filtering and re-signing any remainder.
	if _, acceptable := batch.verify(j.projectID, name); !acceptable {
		return errors.New("pending activity signature is invalid")
	}
	files := slices.DeleteFunc(batch.Files, func(file ActivityFile) bool { return !file.valid(j.projectID) })
	if len(files) == 0 {
		return nil
	}
	if len(files) != len(batch.Files) {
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

func (j activityJournal) resume() (bool, error) {
	pending, err := os.Open(j.pendingPath)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var p activityPublication
	err = json.NewDecoder(io.LimitReader(pending, activityBatchLimit)).Decode(&p)
	pending.Close()
	if err != nil {
		return true, err
	}
	if !deviceIDPattern.MatchString(p.Batch.DeviceID) || p.Start < 0 || p.Next.Offset <= p.Start {
		return true, errors.New("파일 활동 로그의 위치를 확인할 수 없습니다")
	}
	return true, j.commit(p)
}

func (j activityJournal) loadCursor(started time.Time) (activityCursor, error) {
	var cursor activityCursor
	if _, err := manifest.Read(j.cursorPath, &cursor); err != nil {
		return cursor, err
	}
	if cursor.Scanned == nil {
		cursor.Scanned = make(map[string]bool)
	}
	if cursor.Sequences == nil {
		cursor.Sequences = make(map[string]int64)
	}
	if cursor.HistoryStart.IsZero() {
		cursor.HistoryStart = started
		return cursor, manifest.Write(j.cursorPath, cursor)
	}
	return cursor, nil
}

func (session *syncSession) publishActivity() error {
	if !deviceIDPattern.MatchString(session.deviceID) {
		return nil
	}
	journal := newActivityJournal(session.manifestDir, session.projectID)
	if resumed, err := journal.resume(); err != nil || resumed {
		return err
	}
	cursor, err := journal.loadCursor(session.activityStarted)
	if err != nil {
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
	if cursor.Offset < 0 || cursor.Offset > info.Size() {
		return errors.New("파일 활동 로그의 위치를 확인할 수 없습니다")
	}
	defer func() {
		if cursor.Offset == info.Size() {
			session.seedActivityBaselines(cursor.Scanned)
		}
	}()
	if cursor.Offset == info.Size() {
		return nil
	}
	if _, err := audit.Seek(cursor.Offset, io.SeekStart); err != nil {
		return err
	}
	start := cursor.Offset
	scan := activityScan{session: session, cursor: &cursor}
	if err := scan.read(audit); err != nil {
		return err
	}
	if len(scan.files) == 0 {
		if cursor.Offset == start {
			return nil
		}
		return manifest.Write(journal.cursorPath, cursor)
	}
	batch := ProjectContributor{DeviceID: session.deviceID, Files: scan.files}
	if session.deviceName != nil {
		batch.Name = session.deviceName()
	}
	publication := activityPublication{Start: start, Next: cursor, Batch: batch}
	if err := manifest.Write(journal.pendingPath, publication); err != nil {
		return err
	}
	return journal.commit(publication)
}
