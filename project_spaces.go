package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const defaultSpaceID = "default"

var errSpaceMissing = errors.New("프로젝트 스페이스를 찾을 수 없습니다")

type ProjectSpace struct {
	ID   string
	Name string
}

func sameName(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func (app *App) spaceFile() string {
	return filepath.Join(app.library, "spaces.json")
}

func (app *App) readSpacesLocked() ([]ProjectSpace, error) {
	data, err := os.ReadFile(app.spaceFile())
	if os.IsNotExist(err) {
		return []ProjectSpace{{ID: defaultSpaceID, Name: "Default"}}, nil
	}
	if err != nil {
		return nil, err
	}
	var spaces []ProjectSpace
	err = json.Unmarshal(data, &spaces)
	return spaces, err
}

func spaceIndex(spaces []ProjectSpace, id string) int {
	for i, space := range spaces {
		if space.ID == id {
			return i
		}
	}
	return -1
}

func (app *App) checkSpace(id string) error {
	projectLibraryMu.Lock()
	defer projectLibraryMu.Unlock()
	spaces, err := app.readSpacesLocked()
	if err == nil && spaceIndex(spaces, id) < 0 {
		return errSpaceMissing
	}
	return err
}

func (d *Desktop) SaveProjectSpace(id, name string) (ProjectSpace, error) {
	name = strings.TrimSpace(name)
	if !validLabel(name) {
		return ProjectSpace{}, errors.New("프로젝트 스페이스 이름을 1~100자로 입력하세요")
	}
	projectLibraryMu.Lock()
	defer projectLibraryMu.Unlock()
	app := d.registry()
	spaces, err := app.readSpacesLocked()
	if err != nil {
		return ProjectSpace{}, err
	}
	for _, space := range spaces {
		if space.ID != id && sameName(space.Name, name) {
			return ProjectSpace{}, errors.New("같은 이름의 프로젝트 스페이스가 있습니다")
		}
	}
	space := ProjectSpace{ID: id, Name: name}
	if id == "" {
		space.ID, err = newChangeID()
		if err != nil {
			return ProjectSpace{}, err
		}
		spaces = append(spaces, space)
	} else if index := spaceIndex(spaces, id); index >= 0 {
		spaces[index] = space
	} else {
		return ProjectSpace{}, errSpaceMissing
	}
	return space, writeLibraryJSON(app.spaceFile(), spaces)
}
