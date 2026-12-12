package projects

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

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/gitrepo"
)

var (
	libraryMu      sync.Mutex
	entryIDPattern = regexp.MustCompile("^[a-f0-9]{32}(-[a-f0-9]{16})?$")
	ErrNameTaken   = errors.New("이 프로젝트 스페이스에 같은 이름의 프로젝트가 있습니다")
)

// Store manages the project catalog in Directory and new shared folders under FolderRoot.
type Store struct {
	Directory  string
	FolderRoot string
}

type PendingRename struct {
	ID   string
	Name string
}

type Entry struct {
	ID                string
	SpaceID           string
	StorageDirectory  string `json:",omitempty"`
	LocalName         string `json:",omitempty"`
	Role              string
	HostID            string `json:",omitempty"`
	Project           Project
	LocalFolders      map[string]string          `json:",omitempty"`
	PendingRename     *PendingRename             `json:",omitempty"`
	PendingFolderAdds []string                   `json:",omitempty"`
	GitFolders        map[string]gitrepo.Binding `json:",omitempty"`
}

func (entry Entry) Label() string {
	if entry.LocalName != "" {
		return entry.LocalName
	}
	return entry.Project.Label()
}

func ValidEntryID(id string) bool {
	return entryIDPattern.MatchString(id)
}

// Keep the catalog readable after every save. The optional entry ID suffix
// identifies a guest's host, while the prefix always identifies the project.
func (entry Entry) validate() error {
	projectID, _, _ := strings.Cut(entry.ID, "-")
	if !ValidEntryID(entry.ID) || projectID != entry.Project.ID {
		return errors.New("저장된 프로젝트 ID가 올바르지 않습니다")
	}
	if (entry.Role != "host" && entry.Role != "guest") || (entry.LocalName != "" && !ValidLabel(entry.LocalName)) {
		return errors.New("저장된 프로젝트를 읽을 수 없습니다")
	}
	if entry.StorageDirectory != "" && !validStorageDirectory(entry.StorageDirectory) {
		return errStoragePath
	}
	return entry.Project.Validate()
}

func (s Store) Remove(id string) error {
	if !ValidEntryID(id) {
		return errors.New("프로젝트 ID가 올바르지 않습니다")
	}
	libraryMu.Lock()
	defer libraryMu.Unlock()
	return os.Remove(filepath.Join(s.Directory, id+".json"))
}

func (s Store) readStoredEntry(id string) (Entry, error) {
	var entry Entry
	if !ValidEntryID(id) {
		return entry, errors.New("저장된 프로젝트 ID가 올바르지 않습니다")
	}
	data, err := os.ReadFile(filepath.Join(s.Directory, id+".json"))
	if err != nil {
		return entry, err
	}
	if err := json.Unmarshal(data, &entry); err != nil {
		return entry, err
	}
	if entry.ID != id {
		return entry, errors.New("저장된 프로젝트를 읽을 수 없습니다")
	}
	return entry, entry.validate()
}

func projectNameTaken(entries []Entry, entry Entry, name string) bool {
	for _, other := range entries {
		if other.ID != entry.ID && other.SpaceID == entry.SpaceID && sameName(other.Label(), name) {
			return true
		}
	}
	return false
}

func assignUniqueProjectName(entries []Entry, entry *Entry) {
	name := entry.Label()
	for n := 2; projectNameTaken(entries, *entry, entry.Label()); n++ {
		suffix := fmt.Sprintf(" (%d)", n)
		base := []rune(strings.TrimSpace(name))
		if limit := 100 - utf8.RuneCountInString(suffix); len(base) > limit {
			base = base[:limit]
		}
		entry.LocalName = string(base) + suffix
	}
}

func (s Store) readProjectsLocked() ([]Entry, error) {
	files, err := os.ReadDir(s.Directory)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(files))
	var legacy []Entry
	for _, file := range files {
		id, isJSON := strings.CutSuffix(file.Name(), ".json")
		if file.IsDir() || !isJSON || !ValidEntryID(id) {
			continue
		}
		entry, err := s.readStoredEntry(id)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if entry.SpaceID == "" {
			entry.SpaceID = DefaultSpaceID
			legacy = append(legacy, entry)
		} else {
			entries = append(entries, entry)
		}
	}
	return s.migrateLegacyProjects(entries, legacy)
}

func (s Store) migrateLegacyProjects(entries, legacy []Entry) ([]Entry, error) {
	firstLegacy := len(entries)
	// Reserve existing labels before assigning suffixes to duplicates.
	var duplicates []Entry
	for _, entry := range legacy {
		if projectNameTaken(entries, entry, entry.Label()) {
			duplicates = append(duplicates, entry)
		} else {
			entries = append(entries, entry)
		}
	}
	for _, entry := range duplicates {
		assignUniqueProjectName(entries, &entry)
		entries = append(entries, entry)
	}
	for _, entry := range entries[firstLegacy:] {
		if err := s.writeEntryLocked(entry); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

func (s Store) Catalog() ([]Space, []Entry, error) {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	spaces, err := s.readSpacesLocked()
	if err != nil {
		return nil, nil, err
	}
	entries, err := s.readProjectsLocked()
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Label() < entries[j].Label() })
	return spaces, entries, err
}

func (s Store) Projects() ([]Entry, error) {
	_, entries, err := s.Catalog()
	return entries, err
}

func (s Store) Read(id string) (Entry, error) {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	entry, err := s.readStoredEntry(id)
	if err != nil || entry.SpaceID != "" {
		return entry, err
	}
	if _, err := s.readProjectsLocked(); err != nil {
		return Entry{}, err
	}
	return s.readStoredEntry(id)
}

func (s Store) writeEntryLocked(entry Entry) error {
	return atomicfile.WriteJSON(filepath.Join(s.Directory, entry.ID+".json"), entry)
}

func (s Store) prepareEntryLocked(entry *Entry, allowSuffix bool) error {
	if err := entry.validate(); err != nil {
		return err
	}
	if entry.SpaceID == "" {
		entry.SpaceID = DefaultSpaceID
	}
	spaces, err := s.readSpacesLocked()
	if err != nil {
		return err
	}
	if spaceIndex(spaces, entry.SpaceID) < 0 {
		return ErrSpaceMissing
	}
	entries, err := s.readProjectsLocked()
	if err != nil {
		return err
	}
	if allowSuffix {
		assignUniqueProjectName(entries, entry)
	} else if projectNameTaken(entries, *entry, entry.Label()) {
		return ErrNameTaken
	}
	return s.FolderOwnership(entries, *entry)
}

func (s Store) checkNewEntry(entry Entry) error {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	return s.prepareEntryLocked(&entry, false)
}

func (s Store) storeEntry(entry *Entry, allowSuffix bool) error {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	if err := s.prepareEntryLocked(entry, allowSuffix); err != nil {
		return err
	}
	return s.writeEntryLocked(*entry)
}

func (s Store) Save(entry Entry) error {
	return s.storeEntry(&entry, false)
}

func (s Store) SaveReceived(entry *Entry) error {
	updated := *entry
	if err := s.storeEntry(&updated, true); err != nil {
		return err
	}
	*entry = updated
	return nil
}
