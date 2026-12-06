//go:build windows && bundledengine

package desktop

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

// The Windows updater replaces only the desktop executable. Carry the scanned
// engine and its source notices in that same authenticated update.
//
//go:embed engine-bundle.zip
var engineBundle []byte

func bundledSyncthing(directory string) (string, error) {
	bundle, err := zip.NewReader(bytes.NewReader(engineBundle), int64(len(engineBundle)))
	if err != nil {
		return "", err
	}
	sum, err := fs.ReadFile(bundle, "SHA256SUM")
	if err != nil {
		return "", err
	}
	digest := strings.TrimSpace(string(sum))
	if hash, err := hex.DecodeString(digest); err != nil || len(hash) != sha256.Size {
		return "", errors.New("invalid bundled Syncthing digest")
	}
	installed := filepath.Join(directory, "syncthing", "syncthing.exe")
	if matchesEngine(installed, digest) {
		return installed, nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	cache = filepath.Join(cache, "Syncworking", "engines", digest)
	if err := os.MkdirAll(cache, 0700); err != nil {
		return "", err
	}
	target := filepath.Join(cache, "syncthing.exe")
	if matchesEngine(target, digest) {
		return target, nil
	}
	for _, name := range []string{"LICENSE.txt", "AUTHORS.txt", "README.txt", "SOURCE.txt", "syncthing.exe"} {
		data, err := fs.ReadFile(bundle, name)
		if err != nil {
			return "", err
		}
		if name == "syncthing.exe" {
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != digest {
				return "", errors.New("bundled Syncthing failed integrity verification")
			}
		}
		if err := atomicfile.Replace(filepath.Join(cache, name), cache, data); err != nil {
			// Another process may have just installed and started the same image.
			if matchesEngine(target, digest) {
				return target, nil
			}
			return "", err
		}
	}
	return target, nil
}

func matchesEngine(path, digest string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 128<<20 {
		return false
	}
	hash := sha256.New()
	_, err = io.Copy(hash, io.LimitReader(f, 128<<20+1))
	return err == nil && hex.EncodeToString(hash.Sum(nil)) == digest
}
