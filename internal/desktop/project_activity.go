package desktop

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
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

func (d *Desktop) ProjectActivity(id string, days int) ([]ProjectContributor, error) {
	directory, projectID, since, err := d.activityQuery(id, days)
	if err != nil {
		return nil, err
	}
	return readProjectActivity(directory, projectID, since)
}

func validActivityDays(days int) bool {
	return days == 0 || days == 7 || days == 30
}

func (d *Desktop) activityQuery(id string, days int) (string, string, time.Time, error) {
	if !validActivityDays(days) {
		return "", "", time.Time{}, errors.New("파일 활동 기간을 확인하세요")
	}
	entry, err := d.registry().Read(id)
	if err != nil {
		return "", "", time.Time{}, err
	}
	var since time.Time
	if days != 0 {
		since = time.Now().AddDate(0, 0, -days)
	}
	return d.projectManifestDir(entry), entry.Project.ID, since, nil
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
	f, info, err := atomicfile.OpenRegular(root, name)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	defer f.Close()
	if info.Size() > activityBatchLimit {
		return empty, nil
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
