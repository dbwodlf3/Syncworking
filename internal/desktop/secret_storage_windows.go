package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"golang.org/x/sys/windows"
)

func (d *Desktop) secretPath(o secretOffer) (string, error) {
	local, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(local, "Syncworking", "secrets", o.Folder)
	roots, err := d.registeredProgramRoots()
	if err != nil || privateSSHPath(dir, roots) != nil {
		return "", errors.New("private storage unavailable")
	}
	return filepath.Join(dir, "env-"+strings.ToUpper(o.Name)+".dpapi"), nil
}

func (d *Desktop) storeSecret(o secretOffer, value []byte) error {
	path, err := d.secretPath(o)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return protectSecret(path, value)
}

func protectSecret(path string, value []byte) error {
	if !validSecret(value) {
		return errors.New("invalid secret")
	}
	in := windows.DataBlob{Size: uint32(len(value)), Data: &value[0]}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return atomicfile.Create(path, unsafe.Slice(out.Data, out.Size))
}
