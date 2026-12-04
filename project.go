package main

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

const maxFolders = 12

var folderIDPattern = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$")

var projectIDPattern = regexp.MustCompile("^[a-f0-9]{32}$")

type Project struct {
	ID          string
	Name        string
	DisplayName string `json:",omitempty"`
	Folders     []ProjectFolder
}

type ProjectFolder struct {
	ID   string
	Name string
	Path string `json:",omitempty"`
}

func newProject(name string, paths []string) (Project, error) {
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		return Project{}, err
	}
	project := Project{ID: hex.EncodeToString(key), Name: strings.TrimSpace(name)}
	for i, path := range paths {
		path = strings.TrimSpace(path)
		project.Folders = append(project.Folders, ProjectFolder{
			ID: fmt.Sprintf("%s-%02d", project.ID, i+1), Name: filepath.Base(path), Path: path,
		})
	}
	return project, project.validate()
}

func (project Project) validate() error {
	if !projectIDPattern.MatchString(project.ID) || !validLabel(project.Name) ||
		(project.DisplayName != "" && !validLabel(project.DisplayName)) ||
		len(project.Folders) > maxFolders {
		return errors.New("프로젝트 이름과 공유 폴더를 확인하세요")
	}
	ids := make(map[string]bool, len(project.Folders))
	for _, folder := range project.Folders {
		if !strings.HasPrefix(folder.ID, project.ID+"-") || !folderIDPattern.MatchString(folder.ID) ||
			folder.ID == project.ID+"-manifest" || ids[folder.ID] || !validLabel(folder.Name) {
			return errors.New("프로젝트의 폴더 ID 또는 이름이 올바르지 않습니다")
		}
		ids[folder.ID] = true
	}
	return nil
}

func validLabel(value string) bool {
	return strings.TrimSpace(value) != "" && utf8.ValidString(value) &&
		utf8.RuneCountInString(value) <= 100 && strings.IndexFunc(value, unicode.IsControl) == -1
}

func (project Project) public() Project {
	public := project
	public.Folders = append([]ProjectFolder(nil), project.Folders...)
	for i := range public.Folders {
		public.Folders[i].Path = ""
	}
	return public
}

func (project Project) displayName() string {
	if project.DisplayName != "" {
		return project.DisplayName
	}
	return project.Name
}

func safeName(label string) string {
	var name strings.Builder
	for _, r := range label {
		if name.Len() >= 54 {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			name.WriteRune(r)
		} else {
			name.WriteByte('-')
		}
	}
	if value := strings.Trim(name.String(), "-_"); value != "" {
		return value
	}
	return "folder"
}
