package desktop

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

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const (
	activityAuditFile  = "activity-audit.log"
	activityBatchSize  = 64
	activityBatchLimit = 4 << 20
)

var activityBatchName = regexp.MustCompile(`^activity-((?:[A-Z2-7]{7}-){7}[A-Z2-7]{7})-[0-9]{20}\.json$`)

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

type ActivityFile struct {
	FolderID, Folder, Path string
	Time                   time.Time
	Comparison             string `json:",omitempty"`
	Before                 string `json:",omitempty"`
	After                  string `json:",omitempty"`
	AuthorVerified         bool   `json:",omitempty"`
}

type ProjectContributor struct {
	DeviceID, Name string
	Files          []ActivityFile
}

// Keep the exact batch locally until both the shared report and its local
// cursor are durable. A retry must not recapture a later version of a file.
type activityPublication struct {
	Start                  int64
	Next                   activityCursor
	Batch                  ProjectContributor
	Certificate, Signature []byte `json:",omitempty"`
}

func (p activityPublication) commit(directory, cursorPath, pendingPath, projectID string) error {
	name := fmt.Sprintf("activity-%s-%020d.json", p.Batch.DeviceID, p.Start)
	batch := activityBatch{ProjectContributor: p.Batch, Certificate: p.Certificate, Signature: p.Signature}
	if batch.Signature == nil && batch.Certificate == nil {
		if err := batch.sign(filepath.Dir(directory), projectID, name); err != nil {
			return err
		}
		// Persist the signature with the pending record before publishing it.
		// ECDSA may produce different valid signatures for an identical payload.
		p.Certificate, p.Signature = batch.Certificate, batch.Signature
		if err := manifest.Write(pendingPath, p); err != nil {
			return err
		}
	} else if verified, _ := batch.verify(projectID, name); !verified {
		return errors.New("pending activity signature is invalid")
	}
	if err := manifest.Write(filepath.Join(directory, name), batch); err != nil {
		return err
	}
	if err := manifest.Write(cursorPath, p.Next); err != nil {
		return err
	}
	return os.Remove(pendingPath)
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

func (file ActivityFile) valid(projectID string) bool {
	return projects.ValidFolderID(projectID, file.FolderID) && !file.Time.IsZero() &&
		file.Path != "." && len(file.Path) <= 8192 && fs.ValidPath(file.Path) &&
		!strings.ContainsRune(file.Path, 0) && !conflictCopyPattern.MatchString(path.Base(file.Path))
}

func (session *syncSession) publishActivity() error {
	if !deviceIDPattern.MatchString(session.deviceID) {
		return nil
	}
	profile := filepath.Dir(session.manifestDir)
	cursorPath := filepath.Join(profile, "activity-cursor.json")
	pendingPath := filepath.Join(profile, "activity-pending.json")
	if pending, err := os.Open(pendingPath); err == nil {
		var publication activityPublication
		err := json.NewDecoder(io.LimitReader(pending, activityBatchLimit)).Decode(&publication)
		pending.Close()
		if err != nil {
			return err
		}
		if !deviceIDPattern.MatchString(publication.Batch.DeviceID) || publication.Start < 0 || publication.Next.Offset <= publication.Start {
			return errors.New("파일 활동 로그의 위치를 확인할 수 없습니다")
		}
		return publication.commit(session.manifestDir, cursorPath, pendingPath, session.projectID)
	} else if !os.IsNotExist(err) {
		return err
	}
	cursor := activityCursor{Scanned: make(map[string]bool)}
	if _, err := manifest.Read(cursorPath, &cursor); err != nil {
		return err
	}
	if cursor.Scanned == nil {
		cursor.Scanned = make(map[string]bool)
	}
	if cursor.Sequences == nil {
		cursor.Sequences = make(map[string]int64)
	}
	if cursor.HistoryStart.IsZero() {
		cursor.HistoryStart = session.activityStarted
		if err := manifest.Write(cursorPath, cursor); err != nil {
			return err
		}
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
	reader := bufio.NewReaderSize(audit, 64<<10)
	var batch ProjectContributor
	observations := 0
	budget := time.Now().Add(200 * time.Millisecond)
	for cursor.Offset-start < 2<<20 && observations < activityBatchSize && (observations == 0 || time.Now().Before(budget)) {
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
		if json.Unmarshal(line, &event) != nil || !projects.ValidFolderID(session.projectID, event.Data.Folder) {
			continue
		}
		if event.Type == "LocalIndexUpdated" {
			// The following file events belong to this indexed scan. A later
			// sequence must never be displayed as the contents of an older edit.
			cursor.Sequences[event.Data.Folder] = event.Data.Sequence
			continue
		}
		if event.Type == "StateChanged" && event.Data.From == "scanning" && event.Data.To == "idle" {
			cursor.Scanned[event.Data.Folder] = true
		}
		if (event.Type != "LocalChangeDetected" && event.Type != "RemoteChangeDetected") ||
			event.Data.Type != "file" {
			continue
		}
		file := ActivityFile{FolderID: event.Data.Folder, Folder: event.Data.Label, Path: filepath.ToSlash(event.Data.Path), Time: event.Time}
		if !file.valid(session.projectID) {
			continue
		}
		observations++
		if event.Data.Action == "deleted" {
			if !event.Time.Before(cursor.HistoryStart) {
				if err := session.removeActivityBaseline(file); err != nil {
					return err
				}
			}
			continue
		}
		if event.Data.Action != "modified" {
			continue
		}
		// Initial inventory and incoming changes establish the next local edit's baseline.
		publish := cursor.Scanned[file.FolderID] && event.Type == "LocalChangeDetected"
		if !event.Time.Before(cursor.HistoryStart) {
			if err := session.captureActivity(&file, event.Data.ModifiedBy, cursor.Sequences[file.FolderID], publish); err != nil {
				return err
			}
		}
		if publish {
			batch.Files = append(batch.Files, file)
		}
	}
	if len(batch.Files) > 0 {
		batch.DeviceID = session.deviceID
		if session.deviceName != nil {
			batch.Name = session.deviceName()
		}
		publication := activityPublication{Start: start, Next: cursor, Batch: batch}
		if err := manifest.Write(pendingPath, publication); err != nil {
			return err
		}
		return publication.commit(session.manifestDir, cursorPath, pendingPath, session.projectID)
	}
	if cursor.Offset != start {
		return manifest.Write(cursorPath, cursor)
	}
	return nil
}

func (d *Desktop) ProjectActivity(id string, days int) ([]ProjectContributor, error) {
	directory, projectID, since, err := d.activityQuery(id, days)
	if err != nil {
		return nil, err
	}
	return readProjectActivity(directory, projectID, since)
}

func (d *Desktop) activityQuery(id string, days int) (string, string, time.Time, error) {
	if days != 7 && days != 30 && days != 0 {
		return "", "", time.Time{}, errors.New("파일 활동 기간을 확인하세요")
	}
	entry, err := d.registry().Read(id)
	if err != nil {
		return "", "", time.Time{}, err
	}
	profile := (&syncEngine{root: d.root}).profilePath(entry.Role + ":" + entry.ID)
	var since time.Time
	if days != 0 {
		since = time.Now().AddDate(0, 0, -days)
	}
	return filepath.Join(profile, "manifest"), entry.Project.ID, since, nil
}

func visitProjectActivity(manifestDir, projectID, deviceID string, since time.Time, visit func(string, string, ActivityFile)) error {
	entries, err := os.ReadDir(manifestDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(manifestDir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		match := activityBatchName.FindStringSubmatch(entry.Name())
		if match == nil || !entry.Type().IsRegular() || (deviceID != "" && match[1] != deviceID) {
			continue
		}
		batch, err := readActivityBatch(root, projectID, entry.Name(), match[1])
		if err != nil {
			return err
		}
		for _, change := range batch.Files {
			if !change.Time.Before(since) {
				visit(batch.DeviceID, batch.Name, change)
			}
		}
	}
	return nil
}

func readActivityBatch(root *os.Root, projectID, name, device string) (ProjectContributor, error) {
	var empty ProjectContributor
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > activityBatchLimit {
		return empty, err
	}
	f, err := root.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(opened, info) {
		return empty, err
	}
	data, err := io.ReadAll(io.LimitReader(f, activityBatchLimit+1))
	if err != nil || len(data) > activityBatchLimit {
		return empty, err
	}
	var batch activityBatch
	if json.Unmarshal(data, &batch) != nil || batch.DeviceID != device || len(batch.Files) > activityBatchSize {
		return empty, nil
	}
	verified, ok := batch.verify(projectID, name)
	if !ok {
		return empty, nil
	}
	files := batch.Files[:0]
	for _, change := range batch.Files {
		if !change.valid(projectID) {
			continue
		}
		if !projects.ValidLabel(change.Folder) {
			change.Folder = change.FolderID
		}
		switch change.Comparison {
		case "", "unavailable", "baseline", "text", "binary", "large", "same":
		default:
			change.Comparison = "unavailable"
		}
		if !validVersionHash(change.Before) {
			change.Before = ""
		}
		if !validVersionHash(change.After) {
			change.After = ""
		}
		change.AuthorVerified = verified
		files = append(files, change)
	}
	if !projects.ValidLabel(batch.Name) {
		batch.Name = ""
	}
	batch.Files = files
	return batch.ProjectContributor, nil
}

func readProjectActivity(manifestDir, projectID string, since time.Time) ([]ProjectContributor, error) {
	type fileKey struct{ folder, path string }
	type contributor struct {
		name         string
		verifiedName bool
		namedAt      time.Time
		files        map[fileKey]ActivityFile
	}
	contributors := make(map[string]*contributor)
	err := visitProjectActivity(manifestDir, projectID, "", since, func(id, name string, change ActivityFile) {
		person := contributors[id]
		if person == nil {
			person = &contributor{files: make(map[fileKey]ActivityFile)}
			contributors[id] = person
		}
		if change.AuthorVerified && !person.verifiedName {
			person.name, person.namedAt, person.verifiedName = "", time.Time{}, true
		}
		if projects.ValidLabel(name) && person.verifiedName == change.AuthorVerified && change.Time.After(person.namedAt) {
			person.name, person.namedAt = name, change.Time
		}
		key := fileKey{change.FolderID, change.Path}
		if previous, ok := person.files[key]; !ok || (!previous.AuthorVerified && change.AuthorVerified) ||
			(previous.AuthorVerified == change.AuthorVerified && change.Time.After(previous.Time)) {
			person.files[key] = change
		}
	})
	if err != nil {
		return nil, err
	}
	result := make([]ProjectContributor, 0, len(contributors))
	for device, person := range contributors {
		item := ProjectContributor{DeviceID: device, Name: person.name, Files: make([]ActivityFile, 0, len(person.files))}
		for _, file := range person.files {
			item.Files = append(item.Files, file)
		}
		sort.Slice(item.Files, func(i, j int) bool {
			left, right := item.Files[i], item.Files[j]
			if !left.Time.Equal(right.Time) {
				return left.Time.After(right.Time)
			}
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
