package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/conflicts"
	"github.com/dbwodlf3/Syncworking/internal/diff"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

var errConflictFileUnavailable = errors.New("파일을 열 수 없습니다. 충돌 목록과 파일 위치를 확인하세요")

func (d *Desktop) OpenConflictFile(id, path string, external bool) (diff.Preview, error) {
	folder, err := d.openConflictFolder(id, path, "")
	if err != nil {
		return diff.Preview{}, err
	}
	content, resolved, err := folder.read(path)
	folder.root.Close()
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
	return d.compareConflictFiles(id, original, copyPath, "")
}

func (d *Desktop) compareConflictFiles(id, original, copyPath, expectedRoot string) (diff.Comparison, error) {
	folder, err := d.openConflictFolder(id, original, expectedRoot)
	if err != nil {
		return diff.Comparison{}, err
	}
	defer folder.root.Close()
	if !folder.files.ContainsPair(original, copyPath) {
		return diff.Comparison{}, errConflictFileUnavailable
	}
	left, _, err := folder.read(original)
	if err != nil {
		return diff.Comparison{}, err
	}
	right, _, err := folder.read(copyPath)
	if err != nil {
		return diff.Comparison{}, err
	}
	return diff.Compare(left, right), nil
}

type conflictFolder struct {
	root       *os.Root
	registered string
	files      conflicts.List
}

func (d *Desktop) openConflictFolder(id, path, expectedRoot string) (conflictFolder, error) {
	entry, err := d.registry().Read(id)
	if err != nil {
		return conflictFolder{}, errConflictFileUnavailable
	}
	snapshot, _ := d.conflictSnapshot(id)
	for _, folder := range entry.Project.Folders {
		if !filepath.IsAbs(folder.Path) || !projects.ContainsPath(folder.Path, path) {
			continue
		}
		if err := d.registry().CheckFolderOwnership(entry.ID, []projects.Folder{folder}); err != nil {
			return conflictFolder{}, errConflictFileUnavailable
		}
		physical, err := filepath.EvalSymlinks(folder.Path)
		if err != nil || (expectedRoot != "" && physical != expectedRoot) {
			return conflictFolder{}, errConflictFileUnavailable
		}
		files, _ := snapshot.ForFolder(folder, physical)
		if !files.ContainsPath(path) {
			return conflictFolder{}, errConflictFileUnavailable
		}
		root, err := os.OpenRoot(physical)
		if err != nil {
			return conflictFolder{}, errConflictFileUnavailable
		}
		return conflictFolder{root: root, registered: folder.Path, files: files}, nil
	}
	return conflictFolder{}, errConflictFileUnavailable
}

func (folder conflictFolder) read(path string) (diff.Preview, string, error) {
	relative, err := filepath.Rel(folder.registered, path)
	if err != nil || !conflicts.ReviewablePath(relative) {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	file, info, err := atomicfile.OpenRegular(folder.root, filepath.ToSlash(relative))
	if err != nil {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	defer file.Close()
	preview := diff.Preview{Mode: "large"}
	if info.Size() <= diff.MaxTextBytes {
		preview, err = diff.Read(file)
		if err != nil {
			return diff.Preview{}, "", errConflictFileUnavailable
		}
	}
	current, err := folder.root.Lstat(relative)
	if err != nil || !os.SameFile(info, current) || info.Size() != current.Size() || !info.ModTime().Equal(current.ModTime()) {
		return diff.Preview{}, "", errConflictFileUnavailable
	}
	return preview, filepath.Join(folder.root.Name(), relative), nil
}
