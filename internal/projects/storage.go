package projects

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var windowsDeviceName = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|COM[1-9¹²³]|LPT[1-9¹²³])$`)

// IsWindowsDeviceName checks one component, including a reserved stem
// followed by spaces or a file extension.
func IsWindowsDeviceName(name string) bool {
	stem, _, _ := strings.Cut(name, ".")
	return windowsDeviceName.MatchString(strings.TrimRight(stem, " "))
}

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
	encodeFirst := IsWindowsDeviceName(label)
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

type projectStorage struct {
	*os.Root
	createdProject bool
	createdSpace   os.FileInfo
}

func (s Store) openProjectStorage(entry *Entry) (*projectStorage, error) {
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
			if _, err := ensureStorageDir(root, name); err != nil {
				return nil, err
			}
		}
		// Keep a registered project's storage, even if we had to recreate it.
		project, err := root.OpenRoot(entry.StorageDirectory)
		return &projectStorage{Root: project}, err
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

func (s Store) createStorageDirectory(candidate string) (*projectStorage, error) {
	root, err := s.openStorageRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	space, err := ensureStorageDir(root, filepath.Dir(candidate))
	if err != nil {
		return nil, err
	}
	if err := root.Mkdir(candidate, 0700); os.IsExist(err) {
		return nil, errFolderExists
	} else if err != nil {
		return nil, err
	}
	project, err := root.OpenRoot(candidate)
	return &projectStorage{Root: project, createdProject: true, createdSpace: space}, err
}

func validStorageDirectory(name string) bool {
	return filepath.IsLocal(name) && filepath.Clean(name) == name &&
		validStorageComponent(filepath.Dir(name)) && validStorageComponent(filepath.Base(name))
}

func validStorageComponent(name string) bool {
	return name != "." && filepath.IsLocal(name) && filepath.Base(name) == name
}

// Return an identity for cleanup only when we created the directory.
func ensureStorageDir(root *os.Root, name string) (os.FileInfo, error) {
	mkdir := root.Mkdir(name, 0700)
	if mkdir != nil && !os.IsExist(mkdir) {
		return nil, mkdir
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("프로젝트 저장 경로에 일반 폴더가 필요합니다")
	}
	if mkdir != nil {
		return nil, nil
	}
	return info, nil
}

func (s Store) AssignFolderPath(entry *Entry, folder *Folder) error {
	return new(PendingStorage).AddFolder(s, entry, folder)
}

// AddFolder remembers the directory until its registration can be saved.
func (plan *PendingStorage) AddFolder(s Store, entry *Entry, folder *Folder) error {
	return plan.assignFolderPaths(s, entry, []*Folder{folder}, false)
}

func (plan *PendingStorage) assignFolderPaths(s Store, entry *Entry, folders []*Folder, received bool) error {
	if len(folders) == 0 {
		return nil
	}
	for i, folder := range folders {
		if !ValidLabel(folder.Name) {
			return errors.New("폴더 이름을 1~100자로 입력하세요")
		}
		if received {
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
	if err := plan.bind(root, entry); err != nil {
		return err
	}
	for _, folder := range folders {
		name, err := plan.allocate(root.Root, folder.ID, storageComponent(folder.Name), received)
		if err != nil {
			return err
		}
		folder.Path = filepath.Join(s.FolderRoot, entry.StorageDirectory, name)
	}
	return nil
}

// Discard removes the directories that a failed change created, so the next
// attempt gets the same names. Never use the name alone to decide ownership.
func (plan *PendingStorage) Discard(s Store) {
	pending := *plan
	*plan = PendingStorage{}
	if pending.info == nil || !validStorageDirectory(pending.directory) {
		return
	}
	root, err := os.OpenRoot(s.FolderRoot)
	if err != nil {
		return
	}
	defer root.Close()
	discardChild(root, filepath.Dir(pending.directory), pending.createdSpace, pending.createdSpace != nil, func(space *os.Root) {
		discardChild(space, filepath.Base(pending.directory), pending.info, pending.createdProject, func(project *os.Root) {
			for _, info := range pending.created {
				discardChild(project, info.Name(), info, true, discardSyncFiles)
			}
		})
	})
}

// Never follow a replacement link or clean another directory moved into the
// same place. Remove only an empty directory after closing its handle.
func discardChild(parent *os.Root, name string, expected os.FileInfo, remove bool, clean func(*os.Root)) {
	before, err := parent.Lstat(name)
	if err != nil || !before.IsDir() || expected != nil && !os.SameFile(before, expected) {
		return
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return
	}
	if opened, err := child.Stat("."); err != nil || !os.SameFile(opened, before) {
		child.Close()
		return
	}
	clean(child)
	child.Close()
	if !remove {
		return
	}
	if after, err := parent.Lstat(name); err == nil && os.SameFile(after, before) {
		_ = parent.Remove(name)
	}
}

var folderMarker = regexp.MustCompile(`^syncthing-folder-[0-9a-f]{6}\.txt$`)

func discardSyncFiles(folder *os.Root) {
	files, err := fs.ReadDir(folder.FS(), ".")
	if err != nil {
		return
	}
	for _, file := range files {
		if file.Name() == ".stignore" && file.Type().IsRegular() {
			continue
		}
		if file.Name() != ".stfolder" || !file.IsDir() {
			return
		}
	}
	discardChild(folder, ".stfolder", nil, true, func(marker *os.Root) {
		files, err := fs.ReadDir(marker.FS(), ".")
		if err != nil {
			return
		}
		for _, file := range files {
			if !file.IsDir() && (!file.Type().IsRegular() || !folderMarker.MatchString(file.Name())) {
				return
			}
		}
		for _, file := range files {
			_ = marker.Remove(file.Name()) // Never recursive.
		}
	})
	if _, err := folder.Lstat(".stfolder"); os.IsNotExist(err) {
		_ = folder.Remove(".stignore")
	}
}

func (s Store) AssignReceivedFolders(entry *Entry, previous []Folder) error {
	return new(PendingStorage).Assign(s, entry, previous)
}

// PendingStorage remembers directories created locally or during an admission
// or manifest refresh. A retry after an engine or catalog error must neither
// allocate another copy nor silently adopt unrelated local files.
type PendingStorage struct {
	entryID, directory string
	info               os.FileInfo
	createdProject     bool
	createdSpace       os.FileInfo
	created            map[string]os.FileInfo
}

func (plan *PendingStorage) bind(root *projectStorage, entry *Entry) error {
	// Capture identities through the open directory. On Windows os.Lstat
	// alone can defer resolving a file ID until the next SameFile call.
	info, err := root.Stat(".")
	if err != nil {
		return err
	}
	if plan.entryID != entry.ID || plan.info == nil || !os.SameFile(plan.info, info) {
		*plan = PendingStorage{
			entryID: entry.ID, directory: entry.StorageDirectory, info: info,
			createdProject: root.createdProject, createdSpace: root.createdSpace,
			created: make(map[string]os.FileInfo),
		}
	}
	return nil
}

func (plan *PendingStorage) allocate(root *os.Root, id, name string, received bool) (string, error) {
	if prior := plan.created[id]; received && prior != nil {
		info, err := root.Lstat(prior.Name())
		if err == nil && info.IsDir() && os.SameFile(info, prior) {
			return prior.Name(), nil
		}
	}
	for n := 1; ; n++ {
		candidate := storageCandidate(name, n)
		if err := root.Mkdir(candidate, 0700); os.IsExist(err) {
			if !received {
				return "", errFolderExists
			}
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
	return plan.assignFolderPaths(s, entry, pending, true)
}

func (s Store) PrepareHostProject(spaceID, name string, paths, names []string) (Entry, error) {
	return new(PendingStorage).PrepareHostProject(s, spaceID, name, paths, names)
}

// PrepareHostProject records only the newly allocated directories. The caller
// can discard them if the engine or registration fails.
func (plan *PendingStorage) PrepareHostProject(s Store, spaceID, name string, paths, names []string) (Entry, error) {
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
	if err := plan.assignFolderPaths(s, &entry, pending, false); err != nil {
		plan.Discard(s)
		return Entry{}, err
	}
	return entry, nil
}
