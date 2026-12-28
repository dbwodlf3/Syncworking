package desktop

import (
	"bufio"
	"encoding/json"
	"io"
	"log"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const (
	activityAuditFile = "activity-audit.log"
	// One scan of a large import names every changed file in a single record.
	activityLineLimit = 4 << 20
)

// One report takes in the edits that it can read in about this time.
var activityScanTime = 200 * time.Millisecond

type activityCursor struct {
	Base         int64 `json:",omitempty"` // Added to Offset for a log that started over.
	Offset       int64
	Scanned      map[string]bool
	Sequences    map[string]int64
	HistoryStart time.Time
}

// position names the next batch, so it must stay unique for the whole history.
func (c activityCursor) position() int64 { return c.Base + c.Offset }

// restart continues at offset under names that no earlier batch can have. The
// clock moves on faster than any log grows.
func (c *activityCursor) restart(offset int64) {
	c.Base, c.Offset = time.Now().UnixNano(), offset
}

type activityEvent struct {
	Type string
	Time time.Time
	Data struct {
		Folder, Label, Path, Type, Action, From, To, ModifiedBy string
		Sequence                                                int64
		Folders                                                 []struct{ ID string } // Of a saved configuration.
	}
}

func (event activityEvent) changesFile() bool {
	return (event.Type == "LocalChangeDetected" || event.Type == "RemoteChangeDetected") && event.Data.Type == "file"
}

// follow notes what an event says about the later events of its folder.
func (c activityCursor) follow(event activityEvent, projectID string) {
	folder := event.Data.Folder
	switch {
	case event.Type == "ConfigSaved":
		// The engine drops the index of a folder that it removes. If the folder
		// comes back, at another place for example, its first scan is an
		// inventory again and not a list of edits.
		dropped := func(id string) bool {
			return !slices.ContainsFunc(event.Data.Folders, func(kept struct{ ID string }) bool { return kept.ID == id })
		}
		maps.DeleteFunc(c.Scanned, func(id string, _ bool) bool { return dropped(id) })
		maps.DeleteFunc(c.Sequences, func(id string, _ int64) bool { return dropped(id) })
	case !projects.ValidFolderID(projectID, folder):
	case event.Type == "LocalIndexUpdated":
		// The following file events belong to this indexed scan. A later
		// sequence must never be displayed as the contents of an older edit.
		c.Sequences[folder] = event.Data.Sequence
	case event.Type == "StateChanged" && event.Data.From == "scanning" && event.Data.To == "idle":
		c.Scanned[folder] = true
	}
}

// prepareActivityAudit runs before the engine opens the log. Only a log that the
// engine cannot use either keeps the project from starting.
func prepareActivityAudit(filename, projectID string) error {
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	journal := newActivityJournal(filepath.Join(filepath.Dir(filename), "manifest"), projectID)
	if err := journal.prepareLog(file); err != nil {
		log.Printf("file activity of project %s: %v", projectID, err)
	}
	return nil
}

// The engine records every event for the life of the project. Start its log over
// once all of it has been used.
func (j activityJournal) prepareLog(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	cursor, err := j.loadCursor(size)
	if err != nil || size == 0 {
		return err
	}
	used, err := j.finished(file, cursor)
	if err != nil {
		return err
	}
	if used {
		// An interruption before the cursor is saved leaves it beyond the end
		// of the log, which loadCursor recognizes.
		if err := file.Truncate(0); err != nil {
			return err
		}
		cursor.restart(0)
		return manifest.Write(j.cursorPath, cursor)
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], size-1); err != nil {
		return err
	}
	if last[0] != '\n' {
		// Isolate a partial record if Syncthing was interrupted while writing.
		_, err = file.WriteAt([]byte("\n"), size)
	}
	return err
}

// finished reports whether no change in the log is still to be published, and
// then moves the cursor past the other events. Those of an ordinary shutdown
// always follow the last position.
func (j activityJournal) finished(audit io.ReaderAt, cursor activityCursor) (bool, error) {
	if _, err := os.Lstat(j.pendingPath); !os.IsNotExist(err) {
		return false, err
	}
	reader := bufio.NewReaderSize(io.NewSectionReader(audit, cursor.Offset, math.MaxInt64-cursor.Offset), 64<<10)
	for {
		line, _, err := readAuditLine(reader)
		if err == io.EOF {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		var event activityEvent
		if json.Unmarshal(line, &event) != nil {
			continue
		}
		if event.changesFile() && projects.ValidFolderID(j.projectID, event.Data.Folder) {
			return false, nil
		}
		cursor.follow(event, j.projectID)
	}
}

// A scan advances only over complete lines. The caller persists its cursor
// together with the resulting batch so an incomplete line is retried.
type activityScan struct {
	session      *syncSession
	cursor       *activityCursor
	observations int
	files        []ActivityFile
}

func (s *activityScan) read(audit io.Reader) error {
	reader := bufio.NewReaderSize(audit, 64<<10)
	start := s.cursor.Offset
	deadline := time.Now().Add(activityScanTime)
	for s.cursor.Offset-start < 2<<20 && s.observations < activityBatchSize && (s.observations == 0 || time.Now().Before(deadline)) {
		line, size, err := readAuditLine(reader)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		var event activityEvent
		usable := json.Unmarshal(line, &event) == nil
		if usable && event.Type == "LocalChangeDetected" && len(s.files) > 0 && event.Data.Folder != s.files[0].FolderID {
			break // Any device can delete a batch about one folder together with it.
		}
		s.cursor.Offset += size
		if !usable {
			continue
		}
		s.cursor.follow(event, s.session.projectID)
		if _, shared := s.session.project.FolderByID(event.Data.Folder); !shared || !event.changesFile() {
			continue
		}
		// Conflict copies are excluded from shared history. Keep a local
		// scan hint before observe applies that filter.
		s.session.conflictChanges.Note(event.Data.Folder, event.Data.Path)
		if err := s.observe(event); err != nil {
			return err
		}
	}
	return nil
}

// Consume an oversized record without keeping its contents in memory.
func readAuditLine(reader *bufio.Reader) ([]byte, int64, error) {
	line, err := reader.ReadSlice('\n')
	size := int64(len(line))
	if err != bufio.ErrBufferFull {
		return line, size, err
	}
	long := slices.Clone(line)
	for err == bufio.ErrBufferFull {
		line, err = reader.ReadSlice('\n')
		if size += int64(len(line)); size <= activityLineLimit {
			long = append(long, line...)
		} else {
			long = nil
		}
	}
	return long, size, err
}

func (s *activityScan) observe(event activityEvent) error {
	file := ActivityFile{FolderID: event.Data.Folder, Folder: event.Data.Label, Path: filepath.ToSlash(event.Data.Path), Time: event.Time}
	if !file.valid(s.session.projectID) {
		return nil
	}
	s.observations++
	if event.Data.Action == "deleted" {
		if !event.Time.Before(s.cursor.HistoryStart) {
			if err := s.session.removeActivityBaseline(file); err != nil {
				return err
			}
		}
		return nil
	}
	if event.Data.Action != "modified" {
		return nil
	}
	// Initial inventory and incoming changes establish the next local edit's baseline.
	publish := s.cursor.Scanned[file.FolderID] && event.Type == "LocalChangeDetected"
	if !event.Time.Before(s.cursor.HistoryStart) {
		if err := s.session.captureActivity(&file, event.Data.ModifiedBy, s.cursor.Sequences[file.FolderID], publish); err != nil {
			return err
		}
	}
	if publish {
		s.files = append(s.files, file)
	}
	return nil
}
