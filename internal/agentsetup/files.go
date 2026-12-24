// Package agentsetup connects locally installed clients to one registered folder.
package agentsetup

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

var ErrConflict = errors.New("the existing client configuration needs review")

// settings is a client's private directory in a shared folder. Keep all file
// operations on an opened directory. A linked settings file or directory
// could belong to another project or to the user's global settings.
type settings struct {
	folder *os.Root
	name   string
	dir    *os.Root // nil while the directory does not exist.
}

func openSettings(folder, name string) (*settings, error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	s := &settings{folder: root, name: name}
	if err := s.open(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *settings) open() error {
	info, err := s.folder.Lstat(s.name)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return ErrConflict
	}
	dir, err := s.folder.OpenRoot(s.name)
	if err != nil {
		return err
	}
	current, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		dir.Close()
		return ErrConflict
	}
	s.dir = dir
	return nil
}

func (s *settings) close() {
	if s.dir != nil {
		s.dir.Close()
		s.dir = nil
	}
	s.folder.Close()
}

func (s *settings) read(name string) (configFile, error) {
	if s.dir == nil {
		return configFile{name: name, mode: 0600}, nil
	}
	return readConfig(s.dir, name)
}

type configFile struct {
	name string
	data []byte
	mode fs.FileMode
	info fs.FileInfo
}

func readConfig(dir *os.Root, name string) (configFile, error) {
	c := configFile{name: name, mode: 0600}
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

type update struct {
	file configFile
	next []byte // nil removes the file.
}

func (u update) changes() bool { return !bytes.Equal(u.file.data, u.next) }

func (u update) save(dir *os.Root) error {
	if !u.changes() {
		return nil
	}
	var id [12]byte
	rand.Read(id[:])
	tmp := ".syncworking-" + hex.EncodeToString(id[:]) + ".tmp"
	if u.next != nil {
		out, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, u.file.mode)
		if err != nil {
			return err
		}
		defer dir.Remove(tmp)
		_, err = out.Write(u.next)
		if err = errors.Join(err, atomicfile.Flush(out), out.Close()); err != nil {
			return err
		}
	}
	f := u.file
	current, err := readConfig(dir, f.name)
	if err != nil {
		return err
	}
	if (current.info == nil) != (f.info == nil) || (f.info != nil && !os.SameFile(f.info, current.info)) || !bytes.Equal(current.data, f.data) {
		return ErrConflict
	}
	if u.next == nil {
		return dir.Remove(f.name)
	}
	return dir.Rename(tmp, f.name)
}

const ignoreSelf = "/.gitignore\n"

// save writes the settings and, if the directory has none, an ignore file for
// all files of the client.
func (s *settings) save(files []string, updates ...update) error {
	if !slices.ContainsFunc(updates, update.changes) {
		return nil
	}
	if s.dir == nil {
		if err := s.folder.Mkdir(s.name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := s.open(); err != nil {
			return err
		}
	}
	ignore, err := s.read(".gitignore")
	if err != nil {
		return err
	}
	if ignore.info == nil {
		updates = append([]update{{ignore, []byte(ignoreSelf + "/" + strings.Join(files, "\n/") + "\n")}}, updates...)
	}
	return s.apply(updates)
}

func (s *settings) apply(updates []update) error {
	for _, u := range updates {
		if err := u.save(s.dir); err != nil {
			return err
		}
	}
	return nil
}

// withdraw saves the remaining settings and removes what the setup created
// around them once it is empty.
func (s *settings) withdraw(updates ...update) error {
	if s.dir == nil {
		return nil
	}
	if err := s.apply(updates); err != nil {
		return err
	}
	ignore, err := s.read(".gitignore")
	if err != nil {
		return err
	}
	if rules, ours := strings.CutPrefix(string(ignore.data), ignoreSelf); ours {
		for rule := range strings.Lines(rules) {
			name := strings.TrimPrefix(strings.TrimSpace(rule), "/")
			_, err := s.dir.Lstat(name)
			if !slices.Contains(slices.Concat(codexFiles, claudeFiles), name) || !errors.Is(err, fs.ErrNotExist) {
				return nil
			}
		}
		if err := s.dir.Remove(ignore.name); err != nil {
			return err
		}
	}
	s.dir.Close()
	s.dir = nil
	_ = s.folder.Remove(s.name) // It stays while the person has other files there.
	return nil
}
