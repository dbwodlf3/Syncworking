package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Each change has its own synced file so edits made on disconnected peers can
// be combined when they meet. Folder IDs are never reused after removal.
type projectChange struct {
	Folder   *projects.Folder `json:",omitempty"`
	RemoveID string           `json:",omitempty"`
	Name     string           `json:",omitempty"`
	Revision uint64           `json:",omitempty"`
}

// A removal has one record for each folder. Its name still identifies the folder
// when its contents are damaged, and repeating a removal changes nothing.
func removalID(folderID string) string {
	sum := sha256.Sum256([]byte("remove " + folderID))
	return hex.EncodeToString(sum[:12])
}

func (d *Desktop) projectManifestDir(entry projects.Entry) string {
	return filepath.Join(projectProfilePath(d.root, entry.Role, entry.ID), "manifest")
}

// announcedProject is for devices that have not combined the change records yet.
// Versions up to 1.0.13 refuse a project with more folders than the limit, which
// additions on disconnected PCs can exceed together.
func announcedProject(project projects.Project) projects.Project {
	project = project.ForSharing()
	project.Folders = project.Folders[:min(len(project.Folders), projects.MaxFolders)]
	return project
}

func (session *syncSession) writeProjectManifest(project projects.Project) error {
	project = announcedProject(project)
	baseline := filepath.Join(session.manifestDir, "baseline.json")
	if _, intact, err := manifest.ReadIntact[projects.Project](baseline); err != nil {
		return err
	} else if !intact {
		if err := manifest.Write(baseline, project); err != nil {
			return err
		}
	}
	return manifest.Write(filepath.Join(session.manifestDir, "project.json"), project)
}

func (engine *syncEngine) publishChange(id string, change projectChange) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return errSyncStopped
	}
	return engine.active.publishChange(id, change)
}

func (session *syncSession) publishChange(id string, change projectChange) error {
	return manifest.Write(session.changePath(id), change)
}

func (session *syncSession) changePath(id string) string {
	return filepath.Join(session.manifestDir, "change-"+id+".json")
}

func (engine *syncEngine) publishRename(entry projects.Entry) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil {
		return errSyncStopped
	}
	pending := entry.PendingRename
	if !projects.ValidChangeID(pending.ID) || !projects.ValidLabel(pending.Name) {
		return errors.New("저장된 프로젝트 이름 변경을 읽을 수 없습니다")
	}
	_, published, err := manifest.ReadIntact[projectChange](session.changePath(pending.ID))
	if published || err != nil {
		return err
	}
	merged, err := session.mergeProject(entry.Project)
	if err != nil {
		return err
	}
	return session.publishChange(pending.ID, projectChange{Name: pending.Name, Revision: merged.revision + 1})
}

// directoryListing tells when a directory was read, and its file time then.
type directoryListing struct{ modified, read time.Time }

// current reports whether the directory still holds the same files. File times are
// coarse, so one from right before the reading proves nothing. Look again after a
// while in any case, because a file can also change in place.
func (l directoryListing) current(info os.FileInfo) bool {
	return info.ModTime().Equal(l.modified) && l.read.Sub(l.modified) > 2*time.Second && time.Since(l.read) < 30*time.Second
}

type changeRecord struct {
	projectChange
	id     string
	intact bool
}

type changeRecords struct {
	directoryListing
	records []changeRecord // In the order of their names.
}

// changeRecords reads the change files. They share a directory with the history of
// the project, which can grow to tens of thousands of files.
func (session *syncSession) changeRecords() ([]changeRecord, error) {
	info, err := os.Stat(session.manifestDir)
	if err != nil {
		return nil, err
	}
	if session.changes.current(info) {
		return session.changes.records, nil
	}
	changes := changeRecords{directoryListing: directoryListing{info.ModTime(), time.Now()}}
	files, err := os.ReadDir(session.manifestDir)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		name, hasPrefix := strings.CutPrefix(file.Name(), "change-")
		id, hasSuffix := strings.CutSuffix(name, ".json")
		if !hasPrefix || !hasSuffix || !projects.ValidChangeID(id) || !file.Type().IsRegular() {
			continue
		}
		change, intact, err := manifest.ReadIntact[projectChange](session.changePath(id))
		if err != nil {
			return nil, err
		}
		changes.records = append(changes.records, changeRecord{change, id, intact})
	}
	session.changes = changes
	return changes.records, nil
}

// maxMergedFolders limits the folders that this PC takes over from others. Those
// that it has already stay in any case.
const maxMergedFolders = 100

// A partial manifest can omit an addition temporarily. Only a removal
// record confirms that a local path or checkout binding can be discarded.
type projectMerge struct {
	project  projects.Project
	revision uint64
	removed  map[string]bool
}

func (engine *syncEngine) mergedProject(current projects.Project) (projectMerge, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return projectMerge{project: current.ForSharing()}, nil
	}
	return engine.active.mergeProject(current)
}

func (session *syncSession) mergeProject(current projects.Project) (projectMerge, error) {
	current = current.ForSharing()
	base, found, err := manifest.ReadIntact[projects.Project](filepath.Join(session.manifestDir, "baseline.json"))
	if err == nil && !found && session.role == "guest" {
		base, found, err = manifest.ReadIntact[projects.Project](filepath.Join(session.manifestDir, "project.json"))
	}
	if err != nil {
		return projectMerge{}, err
	}
	if !found {
		base = current
	}
	if base.ID != current.ID || base.Name != current.Name {
		return projectMerge{}, errors.New("동기화된 프로젝트 정보가 일치하지 않습니다")
	}
	if err := base.Validate(); err != nil {
		return projectMerge{}, err
	}
	base = base.ForSharing()
	records, err := session.changeRecords()
	if err != nil {
		return projectMerge{}, err
	}
	folders := base.Folders
	// The records of a project that this PC has just joined can arrive after the
	// folders. Its files are in them already, so only a removal takes one away.
	known := current.Folders
	removed := make(map[string]bool)
	damaged := make(map[string]projectChange) // With the contents that this PC still knows.
	var revision uint64
	// The order of the names settles ties between offline renames.
	for _, record := range records {
		change := record.projectChange
		if !record.intact {
			if folder, known := current.FolderByID(base.ID + "-" + record.id); known {
				change.Folder = &folder
			}
			damaged[record.id] = change
		}
		switch {
		case change.Folder != nil && projects.ValidLabel(change.Folder.Name) &&
			change.Folder.ID == base.ID+"-"+record.id:
			folders = append(folders, projects.Folder{ID: change.Folder.ID, Name: change.Folder.Name})
		case change.RemoveID != "":
			if projects.ValidFolderID(base.ID, change.RemoveID) {
				removed[change.RemoveID] = true
			}
		case change.Revision > 0 && change.Revision < ^uint64(0) &&
			change.Revision >= revision && projects.ValidLabel(change.Name):
			revision = change.Revision
			base.SetDisplayName(change.Name)
		}
	}
	base.Folders = nil
	seen := make(map[string]bool)
	room := maxMergedFolders - len(known)
	for _, folder := range append(folders, known...) {
		if _, found := damaged[removalID(folder.ID)]; found {
			damaged[removalID(folder.ID)] = projectChange{RemoveID: folder.ID}
			removed[folder.ID] = true
		}
		if removed[folder.ID] || seen[folder.ID] {
			continue
		}
		if _, here := current.FolderByID(folder.ID); !here {
			if room <= 0 {
				continue
			}
			room--
		}
		seen[folder.ID] = true
		base.Folders = append(base.Folders, folder)
	}
	// A power cut can damage a new record, and sync spreads the damage to every PC.
	for id, change := range damaged {
		if change != (projectChange{}) {
			if err := session.publishChange(id, change); err != nil {
				return projectMerge{}, err
			}
		}
	}
	return projectMerge{project: base, revision: revision, removed: removed}, nil
}
