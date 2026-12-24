package projects

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxFolders limits what a person can add. Additions made on disconnected PCs can
// exceed it together, and they stay in the project.
const MaxFolders = 12

var ErrTooManyFolders = fmt.Errorf("프로젝트 하나에 폴더를 %d개까지 공유할 수 있습니다", MaxFolders)

// DeviceIDFormat is Syncthing's grouped base32 spelling in paths and metadata.
const DeviceIDFormat = `(?:[A-Z2-7]{7}-){7}[A-Z2-7]{7}`

var folderIDPattern = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$")

var projectIDPattern = regexp.MustCompile("^[a-f0-9]{32}$")

type Project struct {
	ID          string
	Name        string
	DisplayName string `json:",omitempty"`
	Folders     []Folder
}

type Folder struct {
	ID   string
	Name string
	Path string `json:",omitempty"`
}

func New(name string, paths []string) (Project, error) {
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		return Project{}, err
	}
	project := Project{ID: hex.EncodeToString(key), Name: strings.TrimSpace(name)}
	for i, path := range paths {
		path = strings.TrimSpace(path)
		project.Folders = append(project.Folders, Folder{
			ID: fmt.Sprintf("%s-%02d", project.ID, i+1), Name: filepath.Base(path), Path: path,
		})
	}
	return project, project.Validate()
}

func (project Project) Validate() error {
	if !ValidID(project.ID) || !ValidLabel(project.Name) || (project.DisplayName != "" && !ValidLabel(project.DisplayName)) {
		return errors.New("프로젝트 이름과 공유 폴더를 확인하세요")
	}
	ids := make(map[string]bool, len(project.Folders))
	for _, folder := range project.Folders {
		if !ValidFolderID(project.ID, folder.ID) || ids[folder.ID] || !ValidLabel(folder.Name) {
			return errors.New("프로젝트의 폴더 ID 또는 이름이 올바르지 않습니다")
		}
		ids[folder.ID] = true
	}
	return nil
}

func ValidID(id string) bool {
	return projectIDPattern.MatchString(id)
}

func ValidFolderID(projectID, folderID string) bool {
	return strings.HasPrefix(folderID, projectID+"-") && folderID != projectID+"-manifest" && folderIDPattern.MatchString(folderID)
}

func ValidLabel(value string) bool {
	return strings.TrimSpace(value) != "" && utf8.ValidString(value) &&
		utf8.RuneCountInString(value) <= 100 && strings.IndexFunc(value, unicode.IsControl) == -1
}

func (project Project) ForSharing() Project {
	public := project
	public.Folders = append([]Folder(nil), project.Folders...)
	for i := range public.Folders {
		public.Folders[i].Path = ""
	}
	return public
}

func (project Project) FolderByID(id string) (Folder, bool) {
	for _, folder := range project.Folders {
		if folder.ID == id {
			return folder, true
		}
	}
	return Folder{}, false
}

func (project Project) Label() string {
	if project.DisplayName != "" {
		return project.DisplayName
	}
	return project.Name
}

func (project *Project) SetDisplayName(name string) {
	if name == project.Name {
		name = ""
	}
	project.DisplayName = name
}

var changeIDPattern = regexp.MustCompile("^[a-f0-9]{24}$")

func ValidChangeID(id string) bool {
	return changeIDPattern.MatchString(id)
}

func NewChangeID() (string, error) {
	key := make([]byte, 12)
	_, err := rand.Read(key)
	return hex.EncodeToString(key), err
}
