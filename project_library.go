package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

var (
	projectLibraryMu    sync.Mutex
	entryIDPattern      = regexp.MustCompile("^[a-f0-9]{32}(-[a-f0-9]{16})?$")
	errProjectNameTaken = errors.New("이 프로젝트 스페이스에 같은 이름의 프로젝트가 있습니다")
)

type ProjectEntry struct {
	ID                string
	SpaceID           string
	StorageDirectory  string `json:",omitempty"`
	LocalName         string `json:",omitempty"`
	Role              string
	HostID            string `json:",omitempty"`
	Project           Project
	LocalFolders      map[string]string     `json:",omitempty"`
	PendingRename     *pendingRename        `json:",omitempty"`
	PendingFolderAdds []string              `json:",omitempty"`
	GitFolders        map[string]GitBinding `json:",omitempty"`
}

func (entry ProjectEntry) displayName() string {
	if entry.LocalName != "" {
		return entry.LocalName
	}
	return entry.Project.displayName()
}

func (app *App) readStoredEntry(id string) (ProjectEntry, error) {
	var entry ProjectEntry
	if !entryIDPattern.MatchString(id) {
		return entry, errors.New("저장된 프로젝트 ID가 올바르지 않습니다")
	}
	data, err := os.ReadFile(filepath.Join(app.library, id+".json"))
	if err != nil {
		return entry, err
	}
	if err := json.Unmarshal(data, &entry); err != nil {
		return entry, err
	}
	if entry.ID != id || (entry.Role != "host" && entry.Role != "guest") {
		return entry, errors.New("저장된 프로젝트를 읽을 수 없습니다")
	}
	return entry, entry.Project.validate()
}

func writeLibraryJSON(filename string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return replaceProjectFile(filename, filepath.Dir(filename), data)
}

func replaceProjectFile(filename, tempDir string, data []byte) error {
	file, err := os.CreateTemp(tempDir, "project-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), filename)
}

func projectNameTaken(entries []ProjectEntry, entry ProjectEntry, name string) bool {
	for _, other := range entries {
		if other.ID != entry.ID && other.SpaceID == entry.SpaceID && sameName(other.displayName(), name) {
			return true
		}
	}
	return false
}

func assignUniqueProjectName(entries []ProjectEntry, entry *ProjectEntry) {
	name := entry.displayName()
	for n := 2; projectNameTaken(entries, *entry, entry.displayName()); n++ {
		suffix := fmt.Sprintf(" (%d)", n)
		base := []rune(strings.TrimSpace(name))
		if limit := 100 - utf8.RuneCountInString(suffix); len(base) > limit {
			base = base[:limit]
		}
		entry.LocalName = string(base) + suffix
	}
}

func (app *App) readProjectsLocked() ([]ProjectEntry, error) {
	files, err := os.ReadDir(app.library)
	if err != nil {
		return nil, err
	}
	entries := make([]ProjectEntry, 0, len(files))
	var legacy []ProjectEntry
	for _, file := range files {
		id, isJSON := strings.CutSuffix(file.Name(), ".json")
		if file.IsDir() || !isJSON || !entryIDPattern.MatchString(id) {
			continue
		}
		entry, err := app.readStoredEntry(id)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if entry.SpaceID == "" {
			entry.SpaceID = defaultSpaceID
			legacy = append(legacy, entry)
		} else {
			entries = append(entries, entry)
		}
	}
	var duplicates []ProjectEntry
	for _, entry := range legacy {
		if projectNameTaken(entries, entry, entry.displayName()) {
			duplicates = append(duplicates, entry)
		} else {
			entries = append(entries, entry)
		}
	}
	for _, entry := range duplicates {
		assignUniqueProjectName(entries, &entry)
		entries = append(entries, entry)
	}
	if len(legacy) > 0 {
		for _, entry := range entries[len(entries)-len(legacy):] {
			if err := app.writeEntryLocked(entry); err != nil {
				return nil, err
			}
		}
	}
	return entries, nil
}

func (app *App) catalog() ([]ProjectSpace, []ProjectEntry, error) {
	projectLibraryMu.Lock()
	defer projectLibraryMu.Unlock()
	spaces, err := app.readSpacesLocked()
	if err != nil {
		return nil, nil, err
	}
	entries, err := app.readProjectsLocked()
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].displayName() < entries[j].displayName() })
	return spaces, entries, err
}

func (app *App) Projects() ([]ProjectEntry, error) {
	_, entries, err := app.catalog()
	return entries, err
}

func (app *App) readEntry(id string) (ProjectEntry, error) {
	projectLibraryMu.Lock()
	defer projectLibraryMu.Unlock()
	entry, err := app.readStoredEntry(id)
	if err != nil || entry.SpaceID != "" {
		return entry, err
	}
	if _, err := app.readProjectsLocked(); err != nil {
		return ProjectEntry{}, err
	}
	return app.readStoredEntry(id)
}

func (app *App) writeEntryLocked(entry ProjectEntry) error {
	return writeLibraryJSON(filepath.Join(app.library, entry.ID+".json"), entry)
}

func (app *App) prepareEntryLocked(entry *ProjectEntry, allowSuffix bool) error {
	if entry.SpaceID == "" {
		entry.SpaceID = defaultSpaceID
	}
	spaces, err := app.readSpacesLocked()
	if err != nil {
		return err
	}
	if spaceIndex(spaces, entry.SpaceID) < 0 {
		return errSpaceMissing
	}
	entries, err := app.readProjectsLocked()
	if err != nil {
		return err
	}
	if allowSuffix {
		assignUniqueProjectName(entries, entry)
	} else if projectNameTaken(entries, *entry, entry.displayName()) {
		return errProjectNameTaken
	}
	return nil
}

func (app *App) checkNewEntry(entry ProjectEntry) error {
	projectLibraryMu.Lock()
	defer projectLibraryMu.Unlock()
	return app.prepareEntryLocked(&entry, false)
}

func (app *App) storeEntry(entry *ProjectEntry, allowSuffix bool) error {
	projectLibraryMu.Lock()
	defer projectLibraryMu.Unlock()
	if err := app.prepareEntryLocked(entry, allowSuffix); err != nil {
		return err
	}
	return app.writeEntryLocked(*entry)
}

func (app *App) saveEntry(entry ProjectEntry) error {
	return app.storeEntry(&entry, false)
}
