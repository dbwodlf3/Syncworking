package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/diff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const activityBlockSize = 128 << 10 // Syncthing's smallest file block.

var errActivityVersion = errors.New("파일 활동 버전을 확인할 수 없습니다")

func activityHash(data []byte, blockSize int) string {
	blocks := sha256.New()
	for len(data) > blockSize {
		block := sha256.Sum256(data[:blockSize])
		blocks.Write(block[:])
		data = data[blockSize:]
	}
	last := sha256.Sum256(data) // An empty file also has one block.
	blocks.Write(last[:])
	return hex.EncodeToString(blocks.Sum(nil))
}

func matchesActivityHash(data []byte, hash string) bool {
	// Syncthing can retain a larger block size when a file shrinks.
	for size := activityBlockSize; ; size *= 2 {
		if activityHash(data, size) == hash {
			return true
		}
		if size >= len(data) {
			return false
		}
	}
}

func activityVersionName(hash string) string { return "activity-text-" + hash + ".bin" }

func (s *syncSession) baseline(file ActivityFile) string {
	return filepath.Join(filepath.Dir(s.manifestDir), "activity-bases", activityBaselineName(file.FolderID, file.Path))
}

func activityBaselineName(folderID, name string) string {
	key := sha256.Sum256([]byte(folderID + "\x00" + name))
	return fmt.Sprintf("%x", key)
}

func (s *syncSession) removeActivityBaseline(file ActivityFile) error {
	err := os.Remove(s.baseline(file))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// Open relative to a directory handle so even a concurrently replaced symlink
// cannot take a read outside its registered folder.
func activityBytes(directory, relative string) ([]byte, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(relative)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > diff.MaxTextBytes {
		return nil, errActivityVersion
	}
	f, err := root.Open(relative)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() > diff.MaxTextBytes {
		return nil, errActivityVersion
	}
	// One extra byte detects growth while reading, including from an empty file.
	data := make([]byte, opened.Size()+1)
	n, err := io.ReadFull(f, data)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	if int64(n) != opened.Size() {
		return nil, errActivityVersion
	}
	return data[:n], nil
}

func validVersionHash(hash string) bool {
	if len(hash) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

func activityVersion(directory, hash string) ([]byte, error) {
	if !validVersionHash(hash) {
		return nil, errActivityVersion
	}
	data, err := activityBytes(directory, activityVersionName(hash))
	if err == nil && !matchesActivityHash(data, hash) {
		return nil, errActivityVersion
	}
	return data, err
}

type indexedLocalFile struct {
	Name, Type, ModifiedBy                string
	Deleted, Ignored, Invalid, MustRescan bool
	Size, Sequence                        int64
	BlocksHash, PreviousBlocksHash        []byte
}

func (s *syncSession) indexedFile(folder, name string) (indexedLocalFile, bool) {
	var index struct{ Local indexedLocalFile }
	query := url.Values{"folder": {folder}, "file": {name}}
	if err := s.api(http.MethodGet, "db/file?"+query.Encode(), nil, &index); err != nil {
		return indexedLocalFile{}, false
	}
	local := index.Local
	return local, filepath.ToSlash(local.Name) == name && local.Type == "FILE_INFO_TYPE_FILE" &&
		!local.Deleted && !local.Invalid && !local.Ignored && !local.MustRescan
}

func (s *syncSession) captureActivity(file *ActivityFile, modifiedBy string, scanSequence int64, publish bool) error {
	file.Comparison = "unavailable"
	relative, err := filepath.Localize(file.Path)
	folder, _ := s.project.FolderByID(file.FolderID)
	if err != nil || relative == "." || !filepath.IsAbs(folder.Path) {
		return nil
	}
	local, ok := s.indexedFile(file.FolderID, file.Path)
	if !ok || (modifiedBy != "" && local.ModifiedBy != modifiedBy) ||
		(!file.Time.IsZero() && (local.Sequence <= 0 || local.Sequence > scanSequence)) {
		return nil
	}
	if local.Size > diff.MaxTextBytes {
		file.Comparison = "large"
		return nil
	}
	after := hex.EncodeToString(local.BlocksHash)
	data, err := activityBytes(folder.Path, relative)
	if err != nil || int64(len(data)) != local.Size || !matchesActivityHash(data, after) {
		return nil // The on-disk file may already be newer than this scan.
	}
	if diff.FromBytes(data).Mode != "text" {
		file.Comparison = "binary"
		return nil
	}
	base := s.baseline(*file)
	if publish {
		if err := s.recordActivityPair(file, base, data, hex.EncodeToString(local.PreviousBlocksHash), after); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(base), 0700); err != nil {
		return err
	}
	return manifest.WriteBytes(base, data)
}

func (s *syncSession) recordActivityPair(file *ActivityFile, base string, data []byte, before, after string) error {
	file.Comparison = "baseline"
	if before == after {
		file.Comparison = "same"
		return nil
	}
	if err := manifest.WriteBytes(filepath.Join(s.manifestDir, activityVersionName(after)), data); err != nil {
		return err
	}
	file.After = after
	if len(before) != sha256.Size*2 {
		return nil
	}
	// A retry may have advanced the private baseline. In that case reuse
	// the immutable version already published for this change.
	prior, err := activityBytes(filepath.Dir(base), filepath.Base(base))
	if err == nil && matchesActivityHash(prior, before) {
		if err := manifest.WriteBytes(filepath.Join(s.manifestDir, activityVersionName(before)), prior); err != nil {
			return err
		}
	} else if _, err := activityVersion(s.manifestDir, before); err != nil {
		return nil
	}
	file.Comparison, file.Before = "text", before
	return nil
}

type activitySeedItem struct {
	folder, path string
	directory    bool
}

// An existing Syncthing index need not emit another initial scan on upgrade.
// Seed missing baselines incrementally from its inventory, prioritizing live events.
func (s *syncSession) seedActivityBaselines(scanned map[string]bool) {
	select {
	case <-s.done:
		return
	default:
	}
	if s.activitySeedRoots == nil {
		s.activitySeedRoots = make(map[string]string)
	}
	for _, folder := range s.project.Folders {
		if scanned[folder.ID] && s.activitySeedRoots[folder.ID] != folder.Path {
			s.activitySeedRoots[folder.ID] = folder.Path
			s.activitySeedQueue = append(s.activitySeedQueue, activitySeedItem{folder: folder.ID, directory: true})
		}
	}
	until := time.Now().Add(50 * time.Millisecond)
	for n := 0; n < 64 && len(s.activitySeedQueue) > 0 && time.Now().Before(until); n++ {
		item := s.activitySeedQueue[0]
		s.activitySeedQueue = s.activitySeedQueue[1:]
		if !item.directory {
			file := ActivityFile{FolderID: item.folder, Path: item.path}
			if _, err := os.Lstat(s.baseline(file)); os.IsNotExist(err) {
				_ = s.captureActivity(&file, "", 0, false)
			}
			continue
		}
		var entries []struct {
			Name, Type string
			Size       int64
		}
		query := url.Values{"folder": {item.folder}, "prefix": {item.path}, "levels": {"0"}}
		if err := s.api(http.MethodGet, "db/browse?"+query.Encode(), nil, &entries); err != nil {
			if folder, _ := s.project.FolderByID(item.folder); folder.Path != "" {
				s.activitySeedQueue = append(s.activitySeedQueue, item)
			}
			return // Retry a temporary index outage on the next pass.
		}
		for _, entry := range entries {
			if !fs.ValidPath(entry.Name) || entry.Name == "." || strings.Contains(entry.Name, "/") || conflictCopyPattern.MatchString(entry.Name) {
				continue
			}
			dir := entry.Type == "FILE_INFO_TYPE_DIRECTORY"
			if dir || (entry.Type == "FILE_INFO_TYPE_FILE" && entry.Size <= diff.MaxTextBytes) {
				s.activitySeedQueue = append(s.activitySeedQueue, activitySeedItem{item.folder, path.Join(item.path, entry.Name), dir})
			}
		}
	}
}

type fileHistoryTarget struct {
	deviceID, folderID, path string
}

func (target fileHistoryTarget) validFor(projectID string) bool {
	return deviceIDPattern.MatchString(target.deviceID) && projects.ValidFolderID(projectID, target.folderID) && fs.ValidPath(target.path)
}

func (d *Desktop) ProjectFileHistory(id, deviceID, folderID, name string, days int) ([]ActivityFile, error) {
	directory, projectID, since, err := d.activityQuery(id, days)
	if err != nil {
		return nil, err
	}
	target := fileHistoryTarget{deviceID: deviceID, folderID: folderID, path: name}
	if !target.validFor(projectID) {
		return nil, errActivityVersion
	}
	var result []ActivityFile
	err = visitProjectActivity(directory, projectID, target.deviceID, since, func(_, _ string, file ActivityFile) {
		if file.FolderID == target.folderID && file.Path == target.path {
			result = append(result, file)
		}
	})
	sort.SliceStable(result, func(i, j int) bool { return result[i].Time.After(result[j].Time) })
	return result, err
}

func recordedActivityText(directory, hash string) (diff.Preview, error) {
	data, err := activityVersion(directory, hash)
	if os.IsNotExist(err) {
		return diff.Preview{Mode: "pending"}, nil
	}
	if err != nil {
		return diff.Preview{}, errActivityVersion
	}
	return diff.FromBytes(data), nil
}

func (d *Desktop) ActivityVersionPreview(id, hash string) (diff.Preview, error) {
	directory, _, _, err := d.activityQuery(id, 0)
	if err != nil {
		return diff.Preview{}, err
	}
	return recordedActivityText(directory, hash)
}

func (d *Desktop) CompareActivityVersions(id, before, after string) (diff.Comparison, error) {
	directory, _, _, err := d.activityQuery(id, 0)
	if err != nil {
		return diff.Comparison{}, err
	}
	var versions [2]diff.Preview
	for i, hash := range []string{before, after} {
		versions[i], err = recordedActivityText(directory, hash)
		if err != nil {
			return diff.Comparison{}, err
		}
		if versions[i].Mode == "pending" {
			return diff.Comparison{Mode: "pending"}, nil
		}
	}
	return diff.Compare(versions[0], versions[1]), nil
}
