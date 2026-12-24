package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

const DefaultSpaceID = "default"

var ErrSpaceMissing = errors.New("프로젝트 스페이스를 찾을 수 없습니다")

type Space struct {
	ID   string
	Name string
}

func sameName(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func (s Store) spaceFile() string {
	return filepath.Join(s.Directory, "spaces.json")
}

func (s Store) readCatalogLocked() (Catalog, error) {
	catalog, err := s.readProjectsLocked()
	if err != nil {
		return catalog, err
	}
	data, err := os.ReadFile(s.spaceFile())
	if err != nil && !os.IsNotExist(err) {
		return catalog, err
	}
	if json.Unmarshal(data, &catalog.Spaces) != nil {
		catalog.Spaces = spacesOf(catalog.Projects)
	}
	return catalog, nil
}

// spacesOf stands in for a missing or damaged list. A project knows the ID of
// its space, and its storage begins with the name of the space.
func spacesOf(entries []Entry) []Space {
	spaces := []Space{{ID: DefaultSpaceID, Name: "Default"}}
	for _, entry := range entries {
		index := spaceIndex(spaces, entry.SpaceID)
		if index < 0 {
			index = len(spaces)
			spaces = append(spaces, Space{ID: entry.SpaceID, Name: fmt.Sprintf("Space %d", index+1)})
		}
		if entry.StorageDirectory != "" {
			if name, err := url.PathUnescape(filepath.Dir(entry.StorageDirectory)); err == nil && ValidLabel(name) {
				spaces[index].Name = name
			}
		}
	}
	return spaces
}

func spaceIndex(spaces []Space, id string) int {
	for i, space := range spaces {
		if space.ID == id {
			return i
		}
	}
	return -1
}

func (s Store) CheckSpace(id string) error {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	catalog, err := s.readCatalogLocked()
	if err == nil && spaceIndex(catalog.Spaces, id) < 0 {
		return ErrSpaceMissing
	}
	return err
}

func (s Store) SaveSpace(id, name string) (Space, error) {
	name = strings.TrimSpace(name)
	if !ValidLabel(name) {
		return Space{}, errors.New("프로젝트 스페이스 이름을 1~100자로 입력하세요")
	}
	libraryMu.Lock()
	defer libraryMu.Unlock()
	catalog, err := s.readCatalogLocked()
	if err != nil {
		return Space{}, err
	}
	spaces := catalog.Spaces
	for _, space := range spaces {
		if space.ID != id && sameName(space.Name, name) {
			return Space{}, errors.New("같은 이름의 프로젝트 스페이스가 있습니다")
		}
	}
	space := Space{ID: id, Name: name}
	if id == "" {
		space.ID, err = NewChangeID()
		if err != nil {
			return Space{}, err
		}
		spaces = append(spaces, space)
	} else if index := spaceIndex(spaces, id); index >= 0 {
		spaces[index] = space
	} else {
		return Space{}, ErrSpaceMissing
	}
	return space, atomicfile.WriteJSON(s.spaceFile(), spaces)
}

func (s Store) RemoveSpace(id string) error {
	if id == DefaultSpaceID {
		return errors.New("기본 프로젝트 스페이스는 삭제할 수 없습니다")
	}
	libraryMu.Lock()
	defer libraryMu.Unlock()
	catalog, err := s.readCatalogLocked()
	if err != nil {
		return err
	}
	index := spaceIndex(catalog.Spaces, id)
	if index < 0 {
		return ErrSpaceMissing
	}
	if slices.ContainsFunc(catalog.Projects, func(entry Entry) bool { return entry.SpaceID == id }) {
		return errors.New("프로젝트가 있는 스페이스는 삭제할 수 없습니다. 먼저 프로젝트를 다른 스페이스로 옮기세요")
	}
	if len(catalog.Unreadable) != 0 {
		return errors.New("정보를 읽을 수 없는 프로젝트가 이 스페이스에 있을 수 있습니다. 먼저 그 파일을 복구하거나 프로젝트 연결을 해제하세요")
	}
	return atomicfile.WriteJSON(s.spaceFile(), slices.Delete(catalog.Spaces, index, index+1))
}
