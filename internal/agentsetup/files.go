// Package agentsetup connects locally installed clients to one registered folder.
package agentsetup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
)

var ErrConflict = errors.New("the existing client configuration needs review")

// Keep all file operations on an opened directory. A linked settings file or
// directory could belong to another project or to the user's global settings.
func settingsDir(folder *os.Root, name string) (*os.Root, error) {
	if err := folder.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := folder.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return nil, ErrConflict
	}
	dir, err := folder.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	current, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		dir.Close()
		return nil, ErrConflict
	}
	return dir, nil
}

type configFile struct {
	dir  *os.Root
	name string
	data []byte
	mode fs.FileMode
	info fs.FileInfo
}

func readConfig(dir *os.Root, name string) (configFile, error) {
	c := configFile{dir: dir, name: name, mode: 0600}
	info, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return c, ErrConflict
	}
	f, err := dir.Open(name)
	if err != nil {
		return c, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return c, ErrConflict
	}
	c.mode = info.Mode().Perm()
	c.info = info
	c.data, err = io.ReadAll(io.LimitReader(f, (4<<20)+1))
	if len(c.data) > 4<<20 {
		return c, ErrConflict
	}
	return c, err
}

func (f configFile) save(next []byte) error {
	if bytes.Equal(f.data, next) {
		return nil
	}
	var id [12]byte
	rand.Read(id[:])
	tmp := ".syncworking-" + hex.EncodeToString(id[:]) + ".tmp"
	out, err := f.dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, f.mode)
	if err != nil {
		return err
	}
	defer f.dir.Remove(tmp)
	_, err = out.Write(next)
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	current, err := readConfig(f.dir, f.name)
	if err != nil {
		return err
	}
	if (current.info == nil) != (f.info == nil) || (f.info != nil && !os.SameFile(f.info, current.info)) || !bytes.Equal(current.data, f.data) {
		return ErrConflict
	}
	return f.dir.Rename(tmp, f.name)
}

type configUpdate struct {
	file configFile
	next []byte
}

func saveConfigs(ctx context.Context, dir *os.Root, shares []string, updates ...configUpdate) error {
	var rules []string
	for _, u := range updates {
		if !bytes.Equal(u.file.data, u.next) {
			rules = append(rules, "/"+u.file.name)
		}
	}
	if len(rules) > 0 {
		ignore, err := readConfig(dir, ".gitignore")
		if err != nil {
			return err
		}
		if ignore.info == nil {
			if err = ignore.save([]byte("/.gitignore\n" + strings.Join(rules, "\n") + "\n")); err != nil {
				return err
			}
		}
		if err := checkPrivateSettings(ctx, dir.Name(), shares, rules); err != nil {
			return err
		}
	}
	for _, u := range updates {
		if err := u.file.save(u.next); err != nil {
			return err
		}
	}
	return nil
}
