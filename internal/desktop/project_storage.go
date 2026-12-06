package desktop

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func (d *Desktop) PreviewProjectFolders(spaceID, projectName string, folderNames []string) (projects.FolderPreview, error) {
	return d.registry().PreviewFolders(spaceID, projectName, folderNames)
}

func folderToOpen(path string, allowParent bool) (string, error) {
	if filepath.IsAbs(path) {
		for path = filepath.Clean(path); ; path = filepath.Dir(path) {
			info, err := os.Stat(path)
			if err == nil && info.IsDir() {
				return path, nil
			}
			if !allowParent || !os.IsNotExist(err) || filepath.Dir(path) == path {
				break
			}
		}
	}
	return "", errors.New("폴더를 열 수 없습니다. 폴더 위치를 확인하세요")
}
