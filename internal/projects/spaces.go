package projects

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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

func (s Store) readSpacesLocked() ([]Space, error) {
	data, err := os.ReadFile(s.spaceFile())
	if os.IsNotExist(err) {
		return []Space{{ID: DefaultSpaceID, Name: "Default"}}, nil
	}
	if err != nil {
		return nil, err
	}
	var spaces []Space
	err = json.Unmarshal(data, &spaces)
	return spaces, err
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
	spaces, err := s.readSpacesLocked()
	if err == nil && spaceIndex(spaces, id) < 0 {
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
	spaces, err := s.readSpacesLocked()
	if err != nil {
		return Space{}, err
	}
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
