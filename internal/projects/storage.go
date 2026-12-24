package projects

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var windowsDeviceName = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|COM[1-9¹²³]|LPT[1-9¹²³])$`)

var (
	errStoragePath  = errors.New("저장된 프로젝트 경로가 올바르지 않습니다")
	errFolderExists = errors.New("프로젝트 저장 경로에 같은 이름의 폴더가 있습니다")
)

func storageComponent(label string) string {
	label = strings.TrimSpace(label)
	if strings.HasPrefix(label, ".") || strings.EqualFold(label, "node_modules") {
		// The name can come from another PC. A directory such as .git or node_modules
		// would apply to everything beside it. A code such as %2E would break batch
		// files in it, which can take %2 for an argument.
		label = "_" + label
	}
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
	catalog, err := s.readCatalogLocked()
	if err != nil {
		return "", err
	}
	index := spaceIndex(catalog.Spaces, spaceID)
	if index < 0 {
		return "", ErrSpaceMissing
	}
	return storageComponent(catalog.Spaces[index].Name), nil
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
	if entry.StorageDirectory != "" {
		if !validStorageDirectory(entry.StorageDirectory) {
			return nil, errStoragePath
		}
		path := filepath.Join(s.FolderRoot, entry.StorageDirectory)
		if err := s.CheckFolderOwnership(entry.ID, []Folder{{Path: path}}); err != nil {
			return nil, err
		}
		// A previously emptied container can now sit inside a linked
		// share of this same project. Managed children remain valid.
		storage, err := ResolveFolderPath(path)
		if err != nil {
			return nil, err
		}
		for _, folder := range entry.Project.Folders {
			if folder.Path == "" {
				continue
			}
			linked, err := ResolveFolderPath(folder.Path)
			if err != nil {
				return nil, err
			}
			if ContainsPath(linked, storage) {
				return nil, fmt.Errorf("서로 겹치는 폴더는 한 프로젝트에 넣을 수 없습니다: %s", folder.Path)
			}
		}
		root, err := s.openStorageRoot()
		if err != nil {
			return nil, err
		}
		defer root.Close()
		// A person can have deleted the emptied directories.
		for _, name := range []string{filepath.Dir(entry.StorageDirectory), entry.StorageDirectory} {
			if err := ensureStorageDir(root, name); err != nil {
				return nil, err
			}
		}
		return root.OpenRoot(entry.StorageDirectory)
	}
	directory, err := s.projectStorageDirectory(entry.SpaceID, entry.Label())
	if err != nil {
		return nil, err
	}
	for n := 1; ; n++ {
		candidate := storageCandidate(directory, n)
		path := filepath.Join(s.FolderRoot, candidate)
		if _, err := os.Lstat(path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		// Do not create even the storage root inside a linked share. The
		// entry's own folders may not have reached the catalog yet.
		folders := append(slices.Clone(entry.Project.Folders), Folder{Path: path})
		if err := s.CheckFolderOwnership(entry.ID, folders); err != nil {
			return nil, err
		}
		result, err := s.createStorageDirectory(candidate)
		if errors.Is(err, errFolderExists) {
			continue
		}
		if err != nil {
			return nil, err
		}
		entry.StorageDirectory = candidate
		return result, nil
	}
}

func (s Store) openStorageRoot() (*os.Root, error) {
	if err := os.MkdirAll(s.FolderRoot, 0700); err != nil {
		return nil, err
	}
	return os.OpenRoot(s.FolderRoot)
}

func (s Store) createStorageDirectory(candidate string) (*os.Root, error) {
	root, err := s.openStorageRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := ensureStorageDir(root, filepath.Dir(candidate)); err != nil {
		return nil, err
	}
	if err := root.Mkdir(candidate, 0700); os.IsExist(err) {
		return nil, errFolderExists
	} else if err != nil {
		return nil, err
	}
	return root.OpenRoot(candidate)
}

func validStorageDirectory(name string) bool {
	return filepath.IsLocal(name) && filepath.Clean(name) == name &&
		validStorageComponent(filepath.Dir(name)) && validStorageComponent(filepath.Base(name))
}

func validStorageComponent(name string) bool {
	return name != "." && filepath.IsLocal(name) && filepath.Base(name) == name
}

func ensureStorageDir(root *os.Root, name string) error {
	if err := root.Mkdir(name, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("프로젝트 저장 경로에 일반 폴더가 필요합니다")
	}
	return nil
}

func (s Store) AssignFolderPath(entry *Entry, folder *Folder) error {
	return s.assignFolderPaths(entry, []*Folder{folder}, nil)
}

func (s Store) assignFolderPaths(entry *Entry, folders []*Folder, plan *PendingStorage) error {
	if len(folders) == 0 {
		return nil
	}
	for i, folder := range folders {
		if !ValidLabel(folder.Name) {
			return errors.New("폴더 이름을 1~100자로 입력하세요")
		}
		if plan != nil {
			if !ValidFolderID(entry.Project.ID, folder.ID) {
				return errors.New("프로젝트의 폴더 ID 또는 이름이 올바르지 않습니다")
			}
			continue
		}
		for _, previous := range folders[:i] {
			if sameName(previous.Name, folder.Name) {
				return errFolderExists
			}
		}
	}
	root, err := s.openProjectStorage(entry)
	if err != nil {
		return err
	}
	defer root.Close()
	if plan != nil {
		if err := plan.bind(root, entry); err != nil {
			return err
		}
	}
	for _, folder := range folders {
		name := storageComponent(folder.Name)
		if plan != nil {
			name, err = plan.allocate(root, folder.ID, name)
			if err != nil {
				return err
			}
		} else if err := root.Mkdir(name, 0700); os.IsExist(err) {
			return errFolderExists
		} else if err != nil {
			return err
		}
		folder.Path = filepath.Join(s.FolderRoot, entry.StorageDirectory, name)
	}
	return nil
}

// DiscardFolders removes the directories that a failed change created, so the
// next attempt gets the same names. It keeps a directory with any content.
func (s Store) DiscardFolders(entry Entry, created []Folder) {
	for _, folder := range created {
		if folder.Path != "" {
			discardDirectory(folder.Path)
		}
	}
	if entry.StorageDirectory != "" {
		storage := filepath.Join(s.FolderRoot, entry.StorageDirectory)
		_ = os.Remove(storage) // Only an empty directory can be removed.
		_ = os.Remove(filepath.Dir(storage))
	}
}

func discardDirectory(path string) {
	files, err := os.ReadDir(path)
	if err != nil {
		return
	}
	for _, file := range files {
		if name := file.Name(); name != ".stignore" && name != ".stfolder" { // Added by sharing the folder.
			return
		}
	}
	for _, file := range files {
		_ = os.RemoveAll(filepath.Join(path, file.Name()))
	}
	_ = os.Remove(path)
}

func (s Store) AssignReceivedFolders(entry *Entry, previous []Folder) error {
	return new(PendingStorage).Assign(s, entry, previous)
}

// PendingStorage remembers directories created during an admission or a
// manifest refresh. A retry after an engine or catalog error must neither
// allocate another copy nor silently adopt unrelated local files.
type PendingStorage struct {
	entryID, directory string
	info               os.FileInfo
	created            map[string]os.FileInfo
}

func (plan *PendingStorage) bind(root *os.Root, entry *Entry) error {
	// Capture identities through the open directory. On Windows os.Lstat
	// alone can defer resolving a file ID until the next SameFile call.
	info, err := root.Stat(".")
	if err != nil {
		return err
	}
	if plan.entryID != entry.ID || plan.info == nil || !os.SameFile(plan.info, info) {
		*plan = PendingStorage{entry.ID, entry.StorageDirectory, info, make(map[string]os.FileInfo)}
	}
	return nil
}

func (plan *PendingStorage) allocate(root *os.Root, id, name string) (string, error) {
	if prior := plan.created[id]; prior != nil {
		info, err := root.Lstat(prior.Name())
		if err == nil && info.IsDir() && os.SameFile(info, prior) {
			return prior.Name(), nil
		}
	}
	for n := 1; ; n++ {
		candidate := storageCandidate(name, n)
		if err := root.Mkdir(candidate, 0700); os.IsExist(err) {
			continue
		} else if err != nil {
			return "", err
		}
		info, err := root.Lstat(candidate)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", errStoragePath
		}
		plan.created[id] = info
		return candidate, nil
	}
}

// Discard removes the directories of folders that were never registered.
func (plan *PendingStorage) Discard(s Store) {
	var created []Folder
	for _, info := range plan.created {
		created = append(created, Folder{Path: filepath.Join(s.FolderRoot, plan.directory, info.Name())})
	}
	s.DiscardFolders(Entry{StorageDirectory: plan.directory}, created)
	*plan = PendingStorage{}
}

// Assign gives registered and locally linked paths precedence over a pending
// allocation. Forget the plan once the catalog is saved, and discard it when
// sync stops before that.
func (plan *PendingStorage) Assign(s Store, entry *Entry, previous []Folder) error {
	// Strip all remote paths before doing fallible work. A retry can only
	// retain paths assigned on this computer, even after partial failure.
	entry.Project = entry.Project.ForSharing()
	if err := entry.Project.Validate(); err != nil {
		return err
	}
	paths := make(map[string]string, len(previous))
	for _, folder := range previous {
		paths[folder.ID] = folder.Path
	}
	var pending []*Folder
	for i := range entry.Project.Folders {
		folder := &entry.Project.Folders[i]
		folder.Path = paths[folder.ID]
		if folder.Path == "" {
			folder.Path = entry.LocalFolders[folder.ID]
		}
		if folder.Path == "" {
			pending = append(pending, folder)
		}
	}
	if len(pending) > 0 && entry.StorageDirectory == "" && plan.entryID == entry.ID && plan.info != nil {
		info, err := os.Lstat(filepath.Join(s.FolderRoot, plan.directory))
		if err == nil && info.IsDir() && os.SameFile(info, plan.info) {
			entry.StorageDirectory = plan.directory
		}
	}
	return s.assignFolderPaths(entry, pending, plan)
}

func (s Store) PrepareHostProject(spaceID, name string, paths, names []string) (Entry, error) {
	if len(paths)+len(names) > MaxFolders {
		return Entry{}, ErrTooManyFolders
	}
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
	pending := make([]*Folder, len(names))
	for i := range pending {
		pending[i] = &entry.Project.Folders[len(paths)+i]
	}
	if err := s.assignFolderPaths(&entry, pending, nil); err != nil {
		s.DiscardFolders(entry, entry.Project.Folders[len(paths):])
		return Entry{}, err
	}
	return entry, nil
}
