package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/conflicts"
	"github.com/dbwodlf3/Syncworking/internal/diff"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

var (
	errConflictFileUnavailable = errors.New("파일을 열 수 없습니다. 충돌 목록과 파일 위치를 확인하세요")
	errConflictLauncher        = errors.New("외부 파일 열기는 데스크톱에서 사용할 수 있습니다")
)

// ConflictComparison also says when and how large each version was saved. Of
// files without text, that is all that a person can compare here.
type ConflictComparison struct {
	diff.Comparison
	Original, Copy FileVersion
}

type FileVersion struct {
	Modified time.Time
	Size     int64
}

func (d *Desktop) OpenConflictFile(id, path string, external bool) (diff.Preview, error) {
	file, err := d.readConflictFile(id, path)
	if err != nil {
		return diff.Preview{}, err
	}
	if file.content.Mode == "text" && !external {
		return file.content, nil
	}
	if d.launcher == nil {
		return diff.Preview{}, errConflictLauncher
	}
	// Use the OS association for document types. Other files can be selected
	// in the file manager, so clicking a synced program never launches it.
	switch strings.ToLower(filepath.Ext(file.path)) {
	case ".txt", ".md", ".log", ".csv", ".tsv", ".json", ".gd", ".tscn", ".tres", ".godot",
		".rtf", ".pdf", ".docx", ".xlsx", ".pptx",
		".odt", ".ods", ".odp", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff",
		".mp3", ".wav", ".ogg", ".flac", ".m4a", ".mp4", ".mov", ".mkv", ".webm", ".blend", ".psd":
		err = d.launcher.OpenFile(file.path)
		if err == nil {
			return diff.Preview{}, nil
		}
	}
	return diff.Preview{}, d.launcher.ShowInFolder(file.path)
}

// ShowConflictFile selects a file in the file manager, where a person can move or
// delete a copy that is no longer needed.
func (d *Desktop) ShowConflictFile(id, path string) error {
	file, err := d.readConflictFile(id, path)
	if err != nil {
		return err
	}
	if d.launcher == nil {
		return errConflictLauncher
	}
	return d.launcher.ShowInFolder(file.path)
}

func (d *Desktop) readConflictFile(id, path string) (conflictVersion, error) {
	folder, err := d.openConflictFolder(id, path, "")
	if err != nil {
		return conflictVersion{}, err
	}
	defer folder.root.Close()
	return folder.read(path)
}

func (d *Desktop) CompareConflictFiles(id, original, copyPath string) (ConflictComparison, error) {
	left, right, err := d.readConflict(id, original, copyPath, "")
	if err != nil {
		return ConflictComparison{}, err
	}
	return ConflictComparison{Comparison: diff.Compare(left.content, right.content), Original: left.saved, Copy: right.saved}, nil
}

func (d *Desktop) readConflict(id, original, copyPath, expectedRoot string) (left, right conflictVersion, err error) {
	folder, err := d.openConflictFolder(id, original, expectedRoot)
	if err != nil {
		return left, right, err
	}
	defer folder.root.Close()
	if !folder.files.ContainsPair(original, copyPath) {
		return left, right, errConflictFileUnavailable
	}
	if left, err = folder.read(original); err != nil {
		return left, right, err
	}
	right, err = folder.read(copyPath)
	return left, right, err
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
		physical, err := realpath.ResolveKeepingDrive(folder.Path)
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

// conflictVersion is one side of a conflict.
type conflictVersion struct {
	content diff.Preview
	path    string
	saved   FileVersion
}

func (folder conflictFolder) read(path string) (conflictVersion, error) {
	relative, err := filepath.Rel(folder.registered, path)
	if err != nil || !conflicts.ReviewablePath(relative) {
		return conflictVersion{}, errConflictFileUnavailable
	}
	file, info, err := atomicfile.OpenRegular(folder.root, filepath.ToSlash(relative))
	if err != nil {
		return conflictVersion{}, errConflictFileUnavailable
	}
	defer file.Close()
	preview := diff.Preview{Mode: "large"}
	if info.Size() <= diff.MaxTextBytes {
		preview, err = diff.Read(file)
		if err != nil {
			return conflictVersion{}, errConflictFileUnavailable
		}
	}
	current, err := folder.root.Lstat(relative)
	if err != nil || !os.SameFile(info, current) || info.Size() != current.Size() || !info.ModTime().Equal(current.ModTime()) {
		return conflictVersion{}, errConflictFileUnavailable
	}
	return conflictVersion{preview, filepath.Join(folder.root.Name(), relative), FileVersion{info.ModTime(), info.Size()}}, nil
}
