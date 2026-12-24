package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func RecordIDs(dir, prefix string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		if id, ok := recordID(entry, prefix); ok {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func recordID(entry fs.DirEntry, prefix string) (string, bool) {
	id, ok := strings.CutPrefix(entry.Name(), prefix)
	id, suffix := strings.CutSuffix(id, ".json")
	return id, ok && suffix && projects.ValidID(id) && entry.Type().IsRegular()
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
