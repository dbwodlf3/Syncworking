package projects

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

var windowsDeviceName = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|COM[1-9¹²³]|LPT[1-9¹²³])$`)

func storageComponent(label string) string {
	label = strings.TrimSpace(label)
	stem, _, _ := strings.Cut(label, ".")
	encodeFirst := windowsDeviceName.MatchString(strings.TrimRight(stem, " "))
	trailing := len(strings.TrimRight(label, ". "))
	var name strings.Builder
	for i, r := range label {
		if strings.ContainsRune(`<>:"/\|?*%`, r) || unicode.IsControl(r) || i >= trailing || (i == 0 && encodeFirst) {
			for _, b := range []byte(string(r)) {
				fmt.Fprintf(&name, "%%%02X", b)
			}
		} else {
			name.WriteRune(r)
		}
	}
	if name.Len() <= 170 {
		return name.String()
	}
	hash := sha256.Sum256([]byte(name.String()))
	for i := range name.String() {
		if i >= 140 {
			return fmt.Sprintf("%s-%x", name.String()[:i], hash[:8])
		}
	}
	return name.String()
}

func (s Store) spaceStorageDirectory(spaceID string) (string, error) {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	spaces, err := s.readSpacesLocked()
	if err != nil {
		return "", err
	}
	index := spaceIndex(spaces, spaceID)
	if index < 0 {
		return "", ErrSpaceMissing
	}
	return storageComponent(spaces[index].Name), nil
}

func (s Store) projectStorageDirectory(spaceID, name string) (string, error) {
	if !ValidLabel(name) {
		return "", errors.New("프로젝트 이름을 1~100자로 입력하세요")
	}
	space, err := s.spaceStorageDirectory(spaceID)
	if err != nil {
		return "", err
	}
	return filepath.Join(space, storageComponent(name)), nil
}

func storageCandidate(directory string, number int) string {
	if number == 1 {
		return directory
	}
	return fmt.Sprintf("%s (%d)", directory, number)
}

func (s Store) StoragePath(id, spaceID, name string) (string, error) {
	if id != "" {
		entry, err := s.Read(id)
		if err != nil {
			return "", err
		}
		if entry.StorageDirectory != "" {
			return filepath.Join(s.FolderRoot, entry.StorageDirectory), nil
		}
		spaceID, name = entry.SpaceID, entry.Label()
	}
	directory, err := s.projectStorageDirectory(spaceID, name)
	if err != nil {
		return "", err
	}
	for n := 1; ; n++ {
		path := filepath.Join(s.FolderRoot, storageCandidate(directory, n))
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			return path, nil
		} else if err != nil {
			return "", err
		}
	}
}

type FolderPreview struct {
	Directory string
	Paths     map[string]string
}

func (s Store) PreviewFolders(spaceID, projectName string, folderNames []string) (FolderPreview, error) {
	if projectName == "" {
		space, err := s.spaceStorageDirectory(spaceID)
		if err != nil {
			return FolderPreview{}, err
		}
		return FolderPreview{Directory: filepath.Join(s.FolderRoot, space)}, nil
	}
	directory, err := s.StoragePath("", spaceID, projectName)
	if err != nil {
		return FolderPreview{}, err
	}
	paths := make(map[string]string, len(folderNames))
	for _, name := range folderNames {
		if !ValidLabel(name) {
			return FolderPreview{}, errors.New("폴더 이름을 1~100자로 입력하세요")
		}
		paths[name] = filepath.Join(directory, storageComponent(name))
	}
	return FolderPreview{Directory: directory, Paths: paths}, nil
}

func (s Store) openProjectStorage(entry *Entry) (*os.Root, error) {
	if err := os.MkdirAll(s.FolderRoot, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(s.FolderRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if entry.StorageDirectory != "" {
		space, project := filepath.Split(entry.StorageDirectory)
		space = strings.TrimSuffix(space, string(filepath.Separator))
		if !validStorageComponent(space) || !validStorageComponent(project) {
			return nil, errors.New("저장된 프로젝트 경로가 올바르지 않습니다")
		}
		if err := s.CheckFolderOwnership(entry.ID, []Folder{{Path: filepath.Join(s.FolderRoot, entry.StorageDirectory)}}); err != nil {
			return nil, err
		}
		if err := requireStorageDir(root, space); err != nil {
			return nil, err
		}
		if err := requireStorageDir(root, entry.StorageDirectory); err != nil {
			return nil, err
		}
		return root.OpenRoot(entry.StorageDirectory)
	}
	directory, err := s.projectStorageDirectory(entry.SpaceID, entry.Label())
	if err != nil {
		return nil, err
	}
	space := filepath.Dir(directory)
	for n := 1; ; n++ {
		candidate := storageCandidate(directory, n)
		if _, err := root.Lstat(candidate); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		if err := s.CheckFolderOwnership(entry.ID, []Folder{{Path: filepath.Join(s.FolderRoot, candidate)}}); err != nil {
			return nil, err
		}
		if err := root.Mkdir(space, 0700); err != nil && !os.IsExist(err) {
			return nil, err
		}
		if err := requireStorageDir(root, space); err != nil {
			return nil, err
		}
		if err := root.Mkdir(candidate, 0700); os.IsExist(err) {
			continue
		} else if err != nil {
			return nil, err
		}
		result, err := root.OpenRoot(candidate)
		if err != nil {
			return nil, err
		}
		entry.StorageDirectory = candidate
		return result, nil
	}
}

func validStorageComponent(name string) bool {
	return name != "." && filepath.IsLocal(name) && filepath.Base(name) == name
}

func requireStorageDir(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("프로젝트 저장 경로에 일반 폴더가 필요합니다")
	}
	return nil
}

func (s Store) AssignFolderPath(entry *Entry, folder *Folder, received bool) error {
	if !ValidLabel(folder.Name) {
		return errors.New("폴더 이름을 1~100자로 입력하세요")
	}
	root, err := s.openProjectStorage(entry)
	if err != nil {
		return err
	}
	defer root.Close()
	name := storageComponent(folder.Name)
	if received {
		name += "-" + strings.TrimPrefix(folder.ID, entry.Project.ID+"-")
	}
	if err := root.Mkdir(name, 0700); err != nil {
		if !os.IsExist(err) {
			return err
		}
		if !received {
			return errors.New("프로젝트 저장 경로에 같은 이름의 폴더가 있습니다")
		}
		if err := requireStorageDir(root, name); err != nil {
			return err
		}
	}
	folder.Path = filepath.Join(s.FolderRoot, entry.StorageDirectory, name)
	return nil
}

func (s Store) AssignReceivedFolders(entry *Entry, previous []Folder) error {
	paths := make(map[string]string, len(previous))
	for _, folder := range previous {
		paths[folder.ID] = folder.Path
	}
	for i := range entry.Project.Folders {
		folder := &entry.Project.Folders[i]
		folder.Path = paths[folder.ID]
		if folder.Path == "" {
			folder.Path = entry.LocalFolders[folder.ID]
		}
		if folder.Path == "" {
			if err := s.AssignFolderPath(entry, folder, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s Store) PrepareHostProject(spaceID, name string, paths, names []string) (Entry, error) {
	release, err := s.LockFolderChanges()
	if err != nil {
		return Entry{}, err
	}
	defer release()
	project, err := New(name, paths)
	if err != nil {
		return Entry{}, err
	}
	entry := Entry{ID: project.ID, SpaceID: spaceID, Role: "host", Project: project}
	if err := s.checkNewEntry(entry); err != nil {
		return Entry{}, err
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		entry.Project.Folders = append(entry.Project.Folders, Folder{
			ID: fmt.Sprintf("%s-%02d", project.ID, len(entry.Project.Folders)+1), Name: name,
		})
	}
	if err := entry.Project.Validate(); err != nil {
		return Entry{}, err
	}
	for i := len(paths); i < len(entry.Project.Folders); i++ {
		if err := s.AssignFolderPath(&entry, &entry.Project.Folders[i], false); err != nil {
			return Entry{}, err
		}
	}
	return entry, nil
}
