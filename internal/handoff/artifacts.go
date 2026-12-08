package handoff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Peers can use different operating systems. Accept portable file names and
// keep repository and sync metadata out of artifact manifests on every OS.
func artifactPath(name string) bool {
	if name == "." || len(name) > 512 || !fs.ValidPath(name) || strings.ContainsAny(name, `\:<>"|?*`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		switch part {
		case ".git", ".stfolder", ".stversions", ".stignore", ".agents", ".codex", ".claude", ".claude.json",
			".aws", ".ssh", ".gnupg", "secrets", ".env", ".envrc", ".netrc", "_netrc", ".git-credentials",
			"credentials.json", "export_credentials.cfg", "agent-api-token", "agent-api-management-token",
			"control-key", "nearby-key", "receiver-secret", "task-hooks", "task-writer.json", "agent-connections", "agent-api-port",
			"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", ".htpasswd":
			return false
		}
		for _, pattern := range privateArtifactPatterns {
			if matches, _ := path.Match(pattern, part); matches {
				return false
			}
		}
		base, _, _ := strings.Cut(part, ".")
		switch base {
		case "aux", "con", "nul", "prn", "conin$", "conout$":
			return false
		}
		if len(base) == 4 && (strings.HasPrefix(base, "com") || strings.HasPrefix(base, "lpt")) && base[3] >= '1' && base[3] <= '9' {
			return false
		}
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	return true
}

var privateArtifactPatterns = []string{
	".env.*", "*.env", "*.key", "*.pem", "*.p12", "*.pfx", "*.jks", "*.keystore", "*.kdbx",
	"*.htpasswd", "*.local", "*.local.*", "client_secret*.json", "*service-account*.json", ".claude.json.*",
}

func (s *Session) artifactPaths(inputs, outputs []string) ([]string, []string, error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	seen := map[string]bool{}
	normalize := func(paths []string) ([]string, error) {
		result := make([]string, 0, len(paths))
		for _, name := range paths {
			if !artifactPath(name) {
				return nil, invalid("use portable relative artifact paths inside the shared folder")
			}
			path := filepath.Join(s.relative, filepath.FromSlash(name))
			name = filepath.ToSlash(path)
			if !artifactPath(name) || seen[strings.ToLower(name)] || !projects.ValidPlannedPath(root, path) {
				return nil, invalid("artifact paths must be distinct files within the shared folder")
			}
			seen[strings.ToLower(name)] = true
			result = append(result, name)
		}
		slices.Sort(result)
		return result, nil
	}
	in, err := normalize(inputs)
	if err != nil {
		return nil, nil, err
	}
	out, err := normalize(outputs)
	return in, out, err
}

// Hash only ordinary files in the opened share. The descriptor and path must
// still identify the same version when the read finishes.
func fingerprint(ctx context.Context, root *os.Root, name string, buffer []byte) (File, error) {
	return readFingerprint(ctx, root, name, buffer, nil, nil)
}

// Pin each directory before descending. A sync rename must never redirect an
// approved filename into a different directory between inspection and open.
func openArtifact(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	if !artifactPath(name) {
		return nil, nil, fs.ErrInvalid
	}
	parent := root
	defer func() {
		if parent != root {
			parent.Close()
		}
	}()
	for {
		part, tail, nested := strings.Cut(name, "/")
		entry, err := parent.Lstat(part)
		if err != nil {
			return nil, nil, err
		}
		if !nested {
			if !entry.Mode().IsRegular() {
				return nil, nil, fs.ErrInvalid
			}
			file, err := parent.Open(part)
			return file, entry, err
		}
		if !entry.IsDir() || entry.Mode()&os.ModeSymlink != 0 {
			return nil, nil, fs.ErrInvalid
		}
		child, err := parent.OpenRoot(part)
		if err != nil {
			return nil, nil, err
		}
		if parent != root {
			parent.Close()
		}
		parent = child
		opened, err := parent.Stat(".")
		if err != nil || !os.SameFile(entry, opened) {
			return nil, nil, fs.ErrInvalid
		}
		name = tail
	}
}

func readFingerprint(ctx context.Context, root *os.Root, name string, buffer []byte, copyTo io.Writer, expected *File) (File, error) {
	f, entry, err := openArtifact(root, name)
	if err != nil {
		return File{}, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !os.SameFile(entry, before) || (expected != nil && before.Size() != expected.Bytes) {
		return File{}, fs.ErrInvalid
	}
	source := io.LimitReader(f, before.Size())
	hash := sha256.New()
	var size int64
	for {
		if err := ctx.Err(); err != nil {
			return File{}, err
		}
		n, err := source.Read(buffer)
		hash.Write(buffer[:n])
		if copyTo != nil && n != 0 {
			if _, copyErr := copyTo.Write(buffer[:n]); copyErr != nil {
				return File{}, copyErr
			}
		}
		size += int64(n)
		if err == io.EOF {
			break
		}
		if err != nil {
			return File{}, err
		}
	}
	after, err := root.Lstat(filepath.FromSlash(name))
	if err != nil || !os.SameFile(before, after) || before.Size() != size || after.Size() != size || !after.ModTime().Equal(before.ModTime()) {
		return File{}, fs.ErrInvalid
	}
	return File{Path: name, Bytes: size, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func (s *Session) snapshotFiles(ctx context.Context, names []string) ([]File, error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := make([]File, 0, len(names))
	buf := make([]byte, 256<<10)
	for _, name := range names {
		file, err := fingerprint(ctx, root, name, buf)
		if err != nil {
			return nil, invalid("a stable, readable regular file is required at " + name)
		}
		files = append(files, file)
	}
	return files, nil
}

func (s *Session) verifyFiles(ctx context.Context, expected []File) (*Verification, error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	check := &Verification{AllReady: true, Files: make([]FileState, 0, len(expected))}
	buf := make([]byte, 256<<10)
	for _, file := range expected {
		local, err := fingerprint(ctx, root, file.Path, buf)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		state := "ready"
		switch {
		case errors.Is(err, fs.ErrNotExist):
			state = "pending"
		case err != nil:
			state = "unreadable"
		case local != file:
			state = "different"
		}
		check.Files = append(check.Files, FileState{Path: file.Path, State: state})
		check.AllReady = check.AllReady && state == "ready"
	}
	return check, nil
}

func validArtifactManifest(files []File) bool {
	for _, file := range files {
		digest, err := hex.DecodeString(file.SHA256)
		if !artifactPath(file.Path) || file.Bytes < 0 || err != nil || len(digest) != 32 {
			return false
		}
	}
	return true
}

func fileNames(files []File) []string {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Path
	}
	return names
}

func (s *Session) Lookup(ctx context.Context, in Lookup) (Detail, error) {
	detail, err := s.detail(in.ID)
	if err != nil {
		return detail, err
	}
	switch in.Verify {
	case "":
	case "inputs":
		detail.Verification, err = s.verifyFiles(ctx, detail.Request.Inputs)
	case "outputs":
		if len(detail.Request.OutputPaths) == 0 {
			return detail, invalid("this service publishes evidence in its report. Use verify=inputs to check the examined files locally")
		}
		if detail.Report.Status == "completed" {
			detail.Verification, err = s.verifyFiles(ctx, detail.Report.Outputs)
		} else {
			check := &Verification{Files: []FileState{}}
			for _, path := range detail.Request.OutputPaths {
				check.Files = append(check.Files, FileState{Path: path, State: "unpublished"})
			}
			detail.Verification = check
		}
	default:
		return detail, invalid("verify must be inputs or outputs")
	}
	return detail, err
}
