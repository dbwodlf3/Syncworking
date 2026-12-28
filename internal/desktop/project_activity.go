package desktop

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/conflicts"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const (
	activityBatchSize  = 64
	activityBatchLimit = 4 << 20
)

var activityBatchName = regexp.MustCompile(`^activity-(` + projects.DeviceIDFormat + `)-[0-9]{20}\.json$`)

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

func (d *Desktop) activityDeviceName() string {
	if d.nearby != nil {
		d.nearby.mu.Lock()
		name := d.nearby.self.Name
		d.nearby.mu.Unlock()
		return name
	}
	if d.supervisedGuest != nil {
		return d.supervisedGuest.engine.localDeviceName() // The other PCs find its work by this name.
	}
	name, _ := os.Hostname()
	return name
}

// History outlives individual sync rules. Apply the local-only name policy
// independently of the reporting device's ignore file, including during replay.
func validActivityPath(name string) bool {
	if name == "." || len(name) > 8192 || !fs.ValidPath(name) || strings.ContainsAny(name, "\x00\\") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if projects.IsPrivateName(part) || conflicts.IsCopyName(part) {
			return false
		}
	}
	return true
}

func (file ActivityFile) valid(projectID string) bool {
	return projects.ValidFolderID(projectID, file.FolderID) && !file.Time.IsZero() && validActivityPath(file.Path)
}

// accepted returns the entries that belong to the project. One whose name is private
// loses only the name: no list shows it then, but the cleanup of its folder still
// finds its texts.
func (person ProjectContributor) accepted(projectID string) []ActivityFile {
	var files []ActivityFile
	for _, file := range person.Files {
		if !projects.ValidFolderID(projectID, file.FolderID) || file.Time.IsZero() {
			continue
		}
		if !validActivityPath(file.Path) {
			file.Path = ""
		}
		files = append(files, file)
	}
	return files
}

func validActivityDays(days int) bool {
	return days == 0 || days == 7 || days == 30
}

type activitySource struct {
	directory, projectID string
	folders              []string // IDs of the folders that belong to the project now.
}

func (d *Desktop) activitySource(id string) (activitySource, error) {
	entry, err := d.registry().Read(id)
	if err != nil {
		return activitySource{}, err
	}
	source := activitySource{directory: d.projectManifestDir(entry), projectID: entry.Project.ID, folders: []string{}}
	for _, folder := range entry.Project.Folders {
		source.folders = append(source.folders, folder.ID)
	}
	return source, nil
}

// While Indexing is set, a report lacks recent changes, or all of them at first.
// Each further request indexes some more of the history.
type ProjectActivityReport struct {
	Contributors []ProjectContributor
	Indexing     bool
}

func (d *Desktop) ProjectActivity(id string, days int) (ProjectActivityReport, error) {
	report := ProjectActivityReport{Contributors: []ProjectContributor{}}
	source, err := d.activitySource(id)
	if err != nil {
		return report, err
	}
	changes, indexing, err := d.readActivity(source, activityPage{days: days, limit: -1})
	report.Indexing = indexing
	people := make(map[string]int)
	signed := make(map[string]bool)
	for _, change := range changes {
		index, known := people[change.DeviceID]
		if !known {
			index = len(report.Contributors)
			people[change.DeviceID] = index
			report.Contributors = append(report.Contributors, ProjectContributor{DeviceID: change.DeviceID})
		}
		person := &report.Contributors[index]
		person.Files = append(person.Files, ActivityFile(change.agentFileChange))
		// The newest name counts, but any member can write an unsigned report.
		if change.AuthorVerified && !signed[change.DeviceID] {
			signed[change.DeviceID], person.Name = true, ""
		}
		if person.Name == "" && change.AuthorVerified == signed[change.DeviceID] {
			person.Name = change.Device
		}
	}
	slices.SortFunc(report.Contributors, func(a, b ProjectContributor) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.DeviceID, b.DeviceID))
	})
	return report, err
}

// RecentChange is the last recorded change that a device made to a file.
type RecentChange struct {
	ActivityFile
	DeviceID, Device string
}

type RecentChangesReport struct {
	Changes  []RecentChange
	Indexing bool
}

// RecentChanges lists the newest changes of the last week. The project page asks
// for them again and again, so they come without the rest of the history.
func (d *Desktop) RecentChanges(id string, limit int) (RecentChangesReport, error) {
	report := RecentChangesReport{Changes: []RecentChange{}}
	source, err := d.activitySource(id)
	if err != nil {
		return report, err
	}
	changes, indexing, err := d.readActivity(source, activityPage{days: 7, limit: min(max(limit, 0), 100)})
	report.Indexing = indexing
	names := make(map[string]string)
	for _, change := range changes {
		// The list of the devices shows their present names too.
		name, found := names[change.DeviceID]
		if !found {
			name = recordedDeviceName(source.directory, change.DeviceID)
			names[change.DeviceID] = name
		}
		report.Changes = append(report.Changes, RecentChange{ActivityFile(change.agentFileChange), change.DeviceID, cmp.Or(name, change.Device)})
	}
	return report, err
}

// FileHistory lists the recorded changes of one file, the newest first.
type FileHistory struct {
	Versions []ActivityFile
	Indexing bool
}

func (d *Desktop) ProjectFileHistory(id, deviceID, folderID, name string, days int) (FileHistory, error) {
	history := FileHistory{Versions: []ActivityFile{}}
	source, err := d.activitySource(id)
	if err != nil {
		return history, err
	}
	target := fileHistoryTarget{deviceID: deviceID, folderID: folderID, path: name}
	if !target.validFor(source.projectID) {
		return history, errActivityVersion
	}
	changes, indexing, err := d.readActivity(source, activityPage{days: days, limit: -1, history: &target})
	history.Indexing = indexing
	for _, change := range changes {
		history.Versions = append(history.Versions, ActivityFile(change.agentFileChange))
	}
	return history, err
}

// readActivity serves the window. It waits its turn while an agent is reading the
// same history, and has the window ask again if that takes long.
func (d *Desktop) readActivity(source activitySource, page activityPage) (changes []agentDeviceChange, indexing bool, err error) {
	if !validActivityDays(page.days) {
		return nil, false, errors.New("파일 활동 기간을 확인하세요")
	}
	page.rowsOnly = true
	result, err := d.queryActivity(context.Background(), source, page)
	for until := time.Now().Add(5 * time.Second); errors.Is(err, errActivityBusy); {
		if time.Now().After(until) {
			return nil, true, nil
		}
		time.Sleep(50 * time.Millisecond)
		result, err = d.queryActivity(context.Background(), source, page)
	}
	changes = make([]agentDeviceChange, len(result.changes))
	for i, body := range result.changes {
		err = errors.Join(err, json.Unmarshal(body, &changes[i]))
	}
	if err != nil {
		log.Printf("reading the file activity of project %s: %v", source.projectID, err)
		return nil, false, errors.New("파일 활동을 불러오지 못했습니다. 잠시 후 다시 시도하세요")
	}
	return changes, !result.current, nil
}

// loadActivityBatch returns a batch as its author signed it, or an empty one if it
// cannot be used.
func loadActivityBatch(root *os.Root, projectID, name string) (batch activityBatch, verified bool, err error) {
	match := activityBatchName.FindStringSubmatch(name)
	if match == nil {
		return batch, false, nil
	}
	data, _, err := atomicfile.ReadRegularAt(root, name, activityBatchLimit)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, fs.ErrInvalid) || errors.Is(err, atomicfile.ErrTooLarge) {
		return batch, false, nil
	}
	if err != nil {
		return batch, false, err
	}
	if json.Unmarshal(data, &batch) != nil || batch.DeviceID != match[1] {
		return activityBatch{}, false, nil
	}
	verified, ok := batch.verify(projectID, name)
	if !ok {
		return activityBatch{}, false, nil
	}
	return batch, verified, nil
}

func readActivityBatch(root *os.Root, projectID, name string) (ProjectContributor, error) {
	batch, verified, err := loadActivityBatch(root, projectID, name)
	if err != nil {
		return ProjectContributor{}, err
	}
	batch.Files = batch.accepted(projectID)
	for i := range batch.Files {
		change := &batch.Files[i]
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
	}
	if !projects.ValidLabel(batch.Name) {
		batch.Name = ""
	}
	return batch.ProjectContributor, nil
}
