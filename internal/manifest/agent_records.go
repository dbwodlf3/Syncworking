package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Listing belongs to one read of a project. Tasks, questions and handoffs
// share a directory with the entire file history. Keep only agent records
// and sort each group by ID so that equal timestamps have a stable order.
type Listing struct {
	dir    string
	groups map[string][]Record
}

type Record struct {
	ID string
	fs.DirEntry
}

func ReadListing(dir string) (*Listing, error) {
	list := &Listing{dir: dir, groups: make(map[string][]Record)}
	f, err := os.Open(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return list, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	for {
		entries, err := f.ReadDir(256)
		for _, entry := range entries {
			name, json := strings.CutSuffix(entry.Name(), ".json")
			const idLength = 32
			if !json || len(name) < idLength || !entry.Type().IsRegular() {
				continue
			}
			prefix, id := name[:len(name)-idLength], name[len(name)-idLength:]
			if projects.ValidID(id) {
				list.groups[prefix] = append(list.groups[prefix], Record{id, entry})
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	for _, records := range list.groups {
		slices.SortFunc(records, func(a, b Record) int { return strings.Compare(a.ID, b.ID) })
	}
	return list, nil
}

// Records returns a read-only slice. A later request takes a new listing,
// even if an in-place modification left the directory timestamp unchanged.
func (l *Listing) Records(prefix string) []Record { return l.groups[prefix] }

func RecordIDs(dir, prefix string) ([]string, error) {
	list, err := ReadListing(dir)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, record := range list.Records(prefix) {
		ids = append(ids, record.ID)
	}
	return ids, nil
}

// The private key is known only to the caller. Peers receive the derived public
// ID, which cannot be used to update a task through the folder-scoped tools.
func ScopedID(kind, folderID, key string) string {
	hash := sha256.Sum256([]byte("Syncworking MCP " + kind + "\x00" + folderID + "\x00" + key))
	return hex.EncodeToString(hash[:16])
}

// LocalWriterID reads the installation identity without creating one on a peer.
func LocalWriterID(dir string) (string, error) {
	var writer string
	found, err := Read(filepath.Join(filepath.Dir(dir), "task-writer.json"), &writer)
	if err != nil || !found {
		return "", err
	}
	if !projects.ValidChangeID(writer) {
		return "", errors.New("invalid task writer ID")
	}
	return writer, nil
}

// Persist the local identity outside the synced manifest. The caller holds
// the installation lock while reading or creating the ID.
func WriterID(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	writer, err := LocalWriterID(dir)
	if err != nil || writer != "" {
		return writer, err
	}
	writer, err = projects.NewChangeID()
	if err != nil {
		return "", err
	}
	return writer, atomicfile.WriteJSON(filepath.Join(filepath.Dir(dir), "task-writer.json"), writer)
}
