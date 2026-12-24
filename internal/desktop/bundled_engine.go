package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

// prepareEngine unpacks the bundled engine where this PC does not have it yet.
// Its path stays the same across updates, because Windows ties the permission
// to accept connections to the path of the program.
func prepareEngine(bundle fs.FS, installation, local string) (string, error) {
	sum, err := fs.ReadFile(bundle, "SHA256SUM")
	if err != nil {
		return "", err
	}
	digest := strings.TrimSpace(string(sum))
	folders := []string{filepath.Join(local, "engine")}
	// Only this app's engine comes with SOURCE.txt. Any other Syncthing beside
	// the app is not ours to replace.
	installed := filepath.Join(installation, "syncthing")
	if _, err := os.Stat(filepath.Join(installed, "SOURCE.txt")); err == nil {
		folders = []string{installed, folders[0]}
	}
	for _, folder := range folders {
		engine := filepath.Join(folder, "syncthing.exe")
		if matchesEngine(engine, digest) {
			return engine, nil
		}
		err = unpackEngine(bundle, folder, digest)
		// Another process may have just installed and started the same image.
		if matchesEngine(engine, digest) {
			return engine, nil
		}
		if err == nil {
			err = errors.New("the unpacked Syncthing was removed or changed")
		}
		log.Printf("prepare the sync engine in %s: %v", folder, err)
	}
	return "", err
}

func unpackEngine(bundle fs.FS, folder, digest string) error {
	if err := os.MkdirAll(folder, 0700); err != nil {
		return err
	}
	// The program comes last, so an interrupted copy starts over.
	for _, name := range []string{"LICENSE.txt", "AUTHORS.txt", "README.txt", "SOURCE.txt", "syncthing.exe"} {
		data, err := fs.ReadFile(bundle, name)
		if err != nil {
			return err
		}
		if sum := sha256.Sum256(data); name == "syncthing.exe" && hex.EncodeToString(sum[:]) != digest {
			return errors.New("bundled Syncthing failed integrity verification")
		}
		if err := atomicfile.Replace(filepath.Join(folder, name), folder, data); err != nil {
			return err
		}
	}
	return nil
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
