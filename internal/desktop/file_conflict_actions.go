package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/diff"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

var errConflictFileUnavailable = errors.New("파일을 열 수 없습니다. 충돌 목록과 파일 위치를 확인하세요")

func (d *Desktop) OpenConflictFile(id, path string, external bool) (diff.Preview, error) {
	content, resolved, err := d.readConflictFile(id, path)
	if err != nil {
		return diff.Preview{}, err
	}
	if content.Mode == "text" && !external {
		return content, nil
	}
	if d.launcher == nil {
		return diff.Preview{}, errors.New("외부 파일 열기는 데스크톱에서 사용할 수 있습니다")
	}
	// Use the OS association for document types. Other files can be selected
	// in the file manager, so clicking a synced program never launches it.
	switch strings.ToLower(filepath.Ext(resolved)) {
	case ".txt", ".md", ".log", ".csv", ".tsv", ".json", ".gd", ".tscn", ".tres", ".godot",
		".rtf", ".pdf", ".docx", ".xlsx", ".pptx",
		".odt", ".ods", ".odp", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff",
		".mp3", ".wav", ".ogg", ".flac", ".m4a", ".mp4", ".mov", ".mkv", ".webm", ".blend", ".psd":
		err = d.launcher.OpenFile(resolved)
		if err == nil {
			return diff.Preview{}, nil
		}
	}
	return diff.Preview{}, d.launcher.OpenFileManager(resolved, true)
}

func (d *Desktop) CompareConflictFiles(id, original, copyPath string) (diff.Comparison, error) {
	d.mu.Lock()
	conflicts := d.fileConflicts[id]
	d.mu.Unlock()
	found := slices.ContainsFunc(conflicts, func(conflict FileConflict) bool {
		return conflict.Original == original && slices.Contains(conflict.Copies, copyPath)
	})
	if !found {
		return diff.Comparison{}, errConflictFileUnavailable
	}
	left, _, err := d.readConflictFile(id, original)
	if err != nil {
		return diff.Comparison{}, err
	}
	right, _, err := d.readConflictFile(id, copyPath)
	if err != nil {
		return diff.Comparison{}, err
	}
	return diff.Compare(left, right), nil
}

func (d *Desktop) readConflictFile(id, path string) (diff.Preview, string, error) {
	d.mu.Lock()
	conflicts := d.fileConflicts[id]
	d.mu.Unlock()
	allowed := slices.ContainsFunc(conflicts, func(conflict FileConflict) bool {
		return conflict.Original == path || slices.Contains(conflict.Copies, path)
	})
	if !allowed {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	entry, err := d.registry().Read(id)
	if err != nil {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	for _, folder := range entry.Project.Folders {
		if !filepath.IsAbs(folder.Path) || !projects.ContainsPath(folder.Path, path) {
			continue
		}
		if err := d.registry().CheckFolderOwnership(entry.ID, []projects.Folder{folder}); err != nil {
			return diff.Preview{}, "", errConflictFileUnavailable
		}
		relative, err := filepath.Rel(folder.Path, path)
		if err != nil {
			return diff.Preview{}, "", errConflictFileUnavailable
		}
		return readSharedConflictFile(folder.Path, relative)
	}
	return diff.Preview{}, "", errConflictFileUnavailable
}

func readSharedConflictFile(folder, relative string) (diff.Preview, string, error) {
	resolvedFolder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(resolvedFolder, relative))
	if err != nil || !projects.ContainsPath(resolvedFolder, resolved) {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	root, err := os.OpenRoot(resolvedFolder)
	if err != nil {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	defer root.Close()
	relative, err = filepath.Rel(resolvedFolder, resolved)
	if err != nil {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	info, err := root.Lstat(relative)
	if err != nil || !info.Mode().IsRegular() {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	if info.Size() > diff.MaxTextBytes {
		return diff.Preview{Mode: "large"}, resolved, nil
	}
	file, err := root.Open(relative)
	if err != nil {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	defer file.Close()
	preview, err := diff.Read(file)
	if err != nil {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	return preview, resolved, nil
}
