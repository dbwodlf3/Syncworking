package desktop

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const activityAuditFile = "activity-audit.log"

type activityCursor struct {
	Offset       int64
	Scanned      map[string]bool
	Sequences    map[string]int64
	HistoryStart time.Time
}

type activityEvent struct {
	Type string
	Time time.Time
	Data struct {
		Folder, Label, Path, Type, Action, From, To, ModifiedBy string
		Sequence                                                int64
	}
}

func prepareActivityAudit(filename string) error {
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() == 0 {
		return err
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], info.Size()-1); err != nil {
		return err
	}
	if last[0] != '\n' {
		// Isolate a partial record if Syncthing was interrupted while writing.
		_, err = file.WriteString("\n")
	}
	return err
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
	deadline := time.Now().Add(200 * time.Millisecond)
	for s.cursor.Offset-start < 2<<20 && s.observations < activityBatchSize && (s.observations == 0 || time.Now().Before(deadline)) {
		line, size, err := readAuditLine(reader)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		s.cursor.Offset += size
		var event activityEvent
		if line == nil || json.Unmarshal(line, &event) != nil || !projects.ValidFolderID(s.session.projectID, event.Data.Folder) {
			continue
		}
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
	for err == bufio.ErrBufferFull {
		line, err = reader.ReadSlice('\n')
		size += int64(len(line))
	}
	return nil, size, err
}

func (s *activityScan) observe(event activityEvent) error {
	if event.Type == "LocalIndexUpdated" {
		// The following file events belong to this indexed scan. A later
		// sequence must never be displayed as the contents of an older edit.
		s.cursor.Sequences[event.Data.Folder] = event.Data.Sequence
		return nil
	}
	if event.Type == "StateChanged" && event.Data.From == "scanning" && event.Data.To == "idle" {
		s.cursor.Scanned[event.Data.Folder] = true
	}
	if (event.Type != "LocalChangeDetected" && event.Type != "RemoteChangeDetected") ||
		event.Data.Type != "file" {
		return nil
	}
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
