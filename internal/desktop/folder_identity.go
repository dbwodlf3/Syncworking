package desktop

import (
	"cmp"
	"errors"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
	"github.com/dbwodlf3/Syncworking/internal/recycle"
)

// folderIdentities remembers which directory the engine's index of each folder
// describes. A directory that is moved or renamed on its NTFS drive stays the
// same one, also under another drive letter. A copy is another directory, even
// if it has the same files. Only Windows tells them apart.
type folderIdentities struct {
	file  string
	known map[string]indexedDirectory // By folder ID.
}

// indexedDirectory has no identity once the index describes no directory that
// the project still uses. The former one still tells whether another directory
// has taken its place.
type indexedDirectory struct {
	Path, Identity string
	Former         string `json:",omitempty"`
}

func readFolderIdentities(profile string) (folderIdentities, error) {
	file := filepath.Join(profile, "folder-identities.json")
	known, _, err := manifest.ReadIntactUpTo[map[string]indexedDirectory](file, 4<<20)
	if known == nil {
		known = make(map[string]indexedDirectory)
	}
	return folderIdentities{file, known}, err
}

// matches reports whether the index of a folder describes the directory at path.
// Files can be missing from one that has lost the engine's marker.
func (ids folderIdentities) matches(id, path string) bool {
	directory, err := realpath.Resolve(path)
	if err != nil {
		return false
	}
	identity, err := recycle.TargetIdentity(directory) // A volume can be mounted here.
	if err != nil || identity != ids.known[id].Identity {
		return false
	}
	_, err = os.Lstat(filepath.Join(directory, ".stfolder"))
	return err == nil
}

// moved reports whether the directory that the engine has at one path is the one
// at another path now. An earlier version of this app changes the path in the
// engine without a note here.
func (ids folderIdentities) moved(id, from, to string) bool {
	return ids.known[id].Path == filepath.Clean(from) && ids.matches(id, to)
}

// familiar reports whether each folder is still the directory that the index
// describes, at the same place. Otherwise a path can lead into a folder of
// another project. A substituted drive can lead anywhere, so none is familiar.
func (ids folderIdentities) familiar(folders []projects.Folder) bool {
	return !slices.ContainsFunc(folders, func(folder projects.Folder) bool {
		path, err := realpath.Resolve(folder.Path)
		return err != nil || !ids.moved(folder.ID, path, path)
	})
}

// reachable leaves out the folders that are missing, for example because their
// drive is away. Their paths lead into no other folder. The places are the
// physical paths of the others.
func reachable(folders []projects.Folder) ([]projects.Folder, []string) {
	found, places := []projects.Folder{}, []string{}
	for _, folder := range folders {
		if place, err := realpath.Resolve(folder.Path); err == nil {
			found, places = append(found, folder), append(places, place)
		}
	}
	return found, places
}

// replaced reports whether another directory has taken the place of the one that
// the index describes, for example a restored backup or a second disk with the
// same drive letter. The engine would take the files missing there for deleted.
func (ids folderIdentities) replaced(id, path string) bool {
	known := ids.known[id]
	return samePlace(known.Path, path) && recycle.Replaced(path, cmp.Or(known.Identity, known.Former))
}

// outdated reports whether the engine must not read the directory of a folder
// before it has dropped the index.
func (ids folderIdentities) outdated(id string) bool {
	known, noted := ids.known[id]
	return noted && known.Identity == ""
}

// forget comes before the engine drops an index. After an interruption, the
// index must not count for any directory, not even for one at the same path.
func (ids folderIdentities) forget(id string) error {
	known, noted := ids.known[id]
	if !noted {
		return nil
	}
	ids.known[id] = indexedDirectory{Path: known.Path, Former: cmp.Or(known.Identity, known.Former)}
	return manifest.Write(ids.file, ids.known)
}

// startOver has the files of a folder compared with the other PCs from the
// beginning, whichever directory is at its path.
func (ids folderIdentities) startOver(id string) error {
	ids.known[id] = indexedDirectory{Path: ids.known[id].Path}
	return manifest.Write(ids.file, ids.known)
}

func (ids folderIdentities) remember(shared sharedFolders) {
	current := make(map[string]indexedDirectory)
	for _, folder := range shared.folders {
		if shared.unavailable[folder.ID] == "" {
			if identity, err := recycle.TargetIdentity(folder.Path); err == nil {
				current[folder.ID] = indexedDirectory{Path: filepath.Clean(folder.Path), Identity: identity}
			}
		} else if known, found := ids.known[folder.ID]; found {
			current[folder.ID] = known
		}
	}
	if maps.Equal(current, ids.known) {
		return
	}
	if err := manifest.Write(ids.file, current); err != nil {
		log.Printf("saving the identities of project folders: %v", err)
	}
}

// IsMovedFolder reports whether path is the directory that the folder had at its
// former place. Sync then continues there where it stopped. Any other directory
// is compared with the other PCs from the beginning.
func (d *Desktop) IsMovedFolder(id, folderID, path string) bool {
	entry, err := d.registry().Read(id)
	if err != nil {
		return false
	}
	identities, err := readFolderIdentities(filepath.Dir(d.projectManifestDir(entry)))
	return err == nil && identities.matches(folderID, path)
}

// chooseDirectory prepares the engine for a directory that a person chose for a
// folder. It can be the one that already is at the folder's path.
func chooseDirectory(profile, folderID, path string) error {
	if _, err := os.Stat(profile); errors.Is(err, fs.ErrNotExist) {
		return nil // No engine has an index yet.
	}
	identities, err := readFolderIdentities(profile)
	if err != nil || identities.matches(folderID, path) {
		return err
	}
	if known, noted := identities.known[folderID]; noted && !samePlace(known.Path, path) {
		// The change can still fail. Nobody chose what is at the former place now.
		return identities.forget(folderID)
	}
	return identities.startOver(folderID)
}
