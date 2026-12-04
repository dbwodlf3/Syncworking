package main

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

func (app *App) projectStorageDirectory(spaceID, name string) (string, error) {
	if !validLabel(name) {
		return "", errors.New("프로젝트 이름을 1~100자로 입력하세요")
	}
	projectLibraryMu.Lock()
	defer projectLibraryMu.Unlock()
	spaces, err := app.readSpacesLocked()
	if err != nil {
		return "", err
	}
	index := spaceIndex(spaces, spaceID)
	if index < 0 {
		return "", errSpaceMissing
	}
	return filepath.Join(storageComponent(spaces[index].Name), storageComponent(name)), nil
}

func (d *Desktop) ProjectStorage(id, spaceID, name string) (string, error) {
	app := d.registry()
	if id != "" {
		entry, err := app.readEntry(id)
		if err != nil {
			return "", err
		}
		if entry.StorageDirectory != "" {
			return filepath.Join(d.joinRoot, entry.StorageDirectory), nil
		}
		spaceID, name = entry.SpaceID, entry.displayName()
	}
	directory, err := app.projectStorageDirectory(spaceID, name)
	if err != nil {
		return "", err
	}
	return filepath.Join(d.joinRoot, directory), nil
}

func (app *App) openProjectStorage(entry *ProjectEntry) (*os.Root, error) {
	if err := os.MkdirAll(app.joinRoot, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(app.joinRoot)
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
		if err := requireStorageDir(root, space); err != nil {
			return nil, err
		}
		if err := requireStorageDir(root, entry.StorageDirectory); err != nil {
			return nil, err
		}
		return root.OpenRoot(entry.StorageDirectory)
	}
	directory, err := app.projectStorageDirectory(entry.SpaceID, entry.displayName())
	if err != nil {
		return nil, err
	}
	space := filepath.Dir(directory)
	if err := root.Mkdir(space, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	if err := requireStorageDir(root, space); err != nil {
		return nil, err
	}
	for candidate, n := directory, 2; ; n++ {
		if err := root.Mkdir(candidate, 0700); os.IsExist(err) {
			candidate = fmt.Sprintf("%s (%d)", directory, n)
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

func (app *App) setManagedFolderPath(entry *ProjectEntry, folder *ProjectFolder, received bool) error {
	if !validLabel(folder.Name) {
		return errors.New("폴더 이름을 1~100자로 입력하세요")
	}
	root, err := app.openProjectStorage(entry)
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
	folder.Path = filepath.Join(app.joinRoot, entry.StorageDirectory, name)
	return nil
}

func (app *App) assignReceivedFolders(entry *ProjectEntry, previous []ProjectFolder) error {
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
			if err := app.setManagedFolderPath(entry, folder, true); err != nil {
				return err
			}
		}
	}
	return nil
}
