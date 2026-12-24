//go:build windows && bundledengine

package desktop

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"os"
	"path/filepath"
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
	local, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	local = filepath.Join(local, "Syncworking")
	engine, err := prepareEngine(bundle, directory, local)
	if err == nil {
		// Up to v1.0.13 every engine build had its own folder here.
		_ = os.RemoveAll(filepath.Join(local, "engines"))
	}
	return engine, err
}
