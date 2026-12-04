package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	activityAuditFile  = "activity-audit.log"
	activityBatchSize  = 64
	activityBatchLimit = 4 << 20
)

var activityBatchName = regexp.MustCompile(`^activity-((?:[A-Z2-7]{7}-){7}[A-Z2-7]{7})-[0-9]{20}\.json$`)

type activityCursor struct {
	Offset  int64
	Scanned map[string]bool
}

type activityEvent struct {
	Type string
	Time time.Time
	Data struct {
		Folder, Label, Path, Type, Action, From, To string
	}
}

type ActivityFile struct {
	FolderID, Folder, Path string
	Time                   time.Time
}

type ProjectContributor struct {
	DeviceID, Name string
	Files          []ActivityFile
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

func (d *Desktop) activityDeviceName() string {
	if d.nearby != nil {
		d.nearby.mu.Lock()
		name := d.nearby.self.Name
		d.nearby.mu.Unlock()
		return name
	}
	name, _ := os.Hostname()
	return name
}

func activityFolder(projectID, folderID string) bool {
	return strings.HasPrefix(folderID, projectID+"-") && folderID != projectID+"-manifest" && folderIDPattern.MatchString(folderID)
}

func (file ActivityFile) valid(projectID string) bool {
	return activityFolder(projectID, file.FolderID) && !file.Time.IsZero() &&
		file.Path != "." && len(file.Path) <= 8192 && fs.ValidPath(file.Path) &&
		!strings.ContainsRune(file.Path, 0) && !conflictCopyPattern.MatchString(path.Base(file.Path))
}

func (engine *syncEngine) publishActivity() error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil || engine.active.project.ID == "" {
		return nil
	}
	return engine.active.publishActivity()
}

func (session *syncSession) publishActivity() error {
	if !deviceIDPattern.MatchString(session.deviceID) {
		return nil
	}
	profile := filepath.Dir(session.manifestDir)
	cursorPath := filepath.Join(profile, "activity-cursor.json")
	cursor := activityCursor{Scanned: make(map[string]bool)}
	if _, err := readProjectMetadata(cursorPath, &cursor); err != nil {
		return err
	}
	if cursor.Scanned == nil {
		cursor.Scanned = make(map[string]bool)
	}
	audit, err := os.Open(filepath.Join(profile, activityAuditFile))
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
	if cursor.Offset == info.Size() {
		return nil
	}
	if _, err := audit.Seek(cursor.Offset, io.SeekStart); err != nil {
		return err
	}
	start := cursor.Offset
	reader := bufio.NewReaderSize(audit, 64<<10)
	var batch ProjectContributor
	for cursor.Offset-start < 2<<20 && len(batch.Files) < activityBatchSize {
		line, err := reader.ReadSlice('\n')
		size := len(line)
		oversized := err == bufio.ErrBufferFull
		for err == bufio.ErrBufferFull {
			line, err = reader.ReadSlice('\n')
			size += len(line)
		}
		if err == io.EOF {
			break // Retry a record that Syncthing is still writing.
		}
		if err != nil {
			return err
		}
		cursor.Offset += int64(size)
		if oversized {
			continue
		}
		var event activityEvent
		if json.Unmarshal(line, &event) != nil || !activityFolder(session.projectID, event.Data.Folder) {
			continue
		}
		if event.Type == "StateChanged" && event.Data.From == "scanning" && event.Data.To == "idle" {
			cursor.Scanned[event.Data.Folder] = true
		}
		// Syncthing also calls the first inventory "modified". Begin after that scan.
		if !cursor.Scanned[event.Data.Folder] || event.Type != "LocalChangeDetected" ||
			event.Data.Type != "file" || event.Data.Action != "modified" {
			continue
		}
		file := ActivityFile{FolderID: event.Data.Folder, Folder: event.Data.Label, Path: filepath.ToSlash(event.Data.Path), Time: event.Time}
		if file.valid(session.projectID) {
			batch.Files = append(batch.Files, file)
		}
	}
	if len(batch.Files) > 0 {
		batch.DeviceID = session.deviceID
		if session.activityName != nil {
			batch.Name = session.activityName()
		}
		name := fmt.Sprintf("activity-%s-%020d.json", session.deviceID, start)
		if err := writeProjectMetadata(filepath.Join(session.manifestDir, name), batch); err != nil {
			return err
		}
	}
	if cursor.Offset != start {
		// Commit the cursor after publishing. A retry uses the same batch filename.
		return writeProjectMetadata(cursorPath, cursor)
	}
	return nil
}

func (d *Desktop) ProjectActivity(id string, days int) ([]ProjectContributor, error) {
	if days != 7 && days != 30 && days != 0 {
		return nil, errors.New("파일 활동 기간을 확인하세요")
	}
	entry, err := d.registry().readEntry(id)
	if err != nil {
		return nil, err
	}
	profile := (&syncEngine{root: d.root}).profilePath(entry.Role + ":" + entry.ID)
	var since time.Time
	if days != 0 {
		since = time.Now().AddDate(0, 0, -days)
	}
	return readProjectActivity(filepath.Join(profile, "manifest"), entry.Project.ID, since)
}

func readProjectActivity(manifestDir, projectID string, since time.Time) ([]ProjectContributor, error) {
	entries, err := os.ReadDir(manifestDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	type fileKey struct{ folder, path string }
	type contributor struct {
		name    string
		namedAt time.Time
		files   map[fileKey]ActivityFile
	}
	contributors := make(map[string]*contributor)
	for _, entry := range entries {
		match := activityBatchName.FindStringSubmatch(entry.Name())
		if match == nil || !entry.Type().IsRegular() {
			continue
		}
		file, err := os.Open(filepath.Join(manifestDir, entry.Name()))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var batch ProjectContributor
		decodeErr := json.NewDecoder(io.LimitReader(file, activityBatchLimit)).Decode(&batch)
		file.Close()
		if decodeErr != nil || batch.DeviceID != match[1] || len(batch.Files) > activityBatchSize {
			continue
		}
		for _, change := range batch.Files {
			if change.Time.Before(since) || !change.valid(projectID) {
				continue
			}
			if !validLabel(change.Folder) {
				change.Folder = change.FolderID
			}
			person := contributors[batch.DeviceID]
			if person == nil {
				person = &contributor{files: make(map[fileKey]ActivityFile)}
				contributors[batch.DeviceID] = person
			}
			if validLabel(batch.Name) && change.Time.After(person.namedAt) {
				person.name, person.namedAt = batch.Name, change.Time
			}
			key := fileKey{change.FolderID, change.Path}
			if previous, ok := person.files[key]; !ok || change.Time.After(previous.Time) {
				person.files[key] = change
			}
		}
	}
	result := make([]ProjectContributor, 0, len(contributors))
	for device, person := range contributors {
		item := ProjectContributor{DeviceID: device, Name: person.name, Files: make([]ActivityFile, 0, len(person.files))}
		for _, file := range person.files {
			item.Files = append(item.Files, file)
		}
		sort.Slice(item.Files, func(i, j int) bool {
			left, right := item.Files[i], item.Files[j]
			if left.Folder != right.Folder {
				return left.Folder < right.Folder
			}
			if left.Path != right.Path {
				return left.Path < right.Path
			}
			return left.FolderID < right.FolderID
		})
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Name != result[j].Name {
			return result[i].Name < result[j].Name
		}
		return result[i].DeviceID < result[j].DeviceID
	})
	return result, nil
}
