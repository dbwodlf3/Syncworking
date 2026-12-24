package handoff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Peers can use different operating systems. Accept portable file names and
// keep repository and sync metadata out of artifact manifests on every OS.
func artifactPath(name string) bool {
	if name == "." || len(name) > 512 || !fs.ValidPath(name) || strings.ContainsAny(name, `\:<>"|?*`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		if projects.IsPrivateName(part) {
			return false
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

func hasPrivatePart(name string) bool {
	return slices.ContainsFunc(strings.Split(name, "/"), projects.IsPrivateName)
}

// artifactPaths refuses files that would never arrive. The other PC would wait
// for them without an end.
func (s *Session) artifactPaths(inputs, outputs []string) ([]string, []string, error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	rules, _, err := atomicfile.ReadRegularAt(root, ".stignore", 4<<20)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	normalize := func(paths []string) ([]string, error) {
		result := make([]string, 0, len(paths))
		seen := map[string]bool{}
		for _, given := range paths {
			path := filepath.Join(s.relative, filepath.FromSlash(given))
			name := filepath.ToSlash(path)
			switch rule := projects.ExcludingRule(string(rules), name); {
			case !fs.ValidPath(given):
			case hasPrivatePart(filepath.ToSlash(s.relative)):
				return nil, invalid("the files of this working directory stay on this PC; merge or copy your changes into the shared folder and send the request from there")
			case hasPrivatePart(given):
				return nil, invalid(given + " stays on this PC, because its name is reserved for credentials or local state")
			case rule != "":
				return nil, invalid(fmt.Sprintf("%s stays on this PC, because the rule %s in the .stignore of the shared folder excludes it; use a path that is shared", given, rule))
			}
			if !artifactPath(given) || !artifactPath(name) || !projects.ValidPlannedPath(root, path) {
				return nil, invalid("use portable relative artifact paths inside the shared folder")
			}
			if seen[strings.ToLower(name)] {
				return nil, invalid(given + " is listed twice")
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

var errDifferentSize = fmt.Errorf("%w: the file has another size", fs.ErrInvalid)

// Hash only ordinary files in the opened share. The descriptor and path must
// still identify the same version when the read finishes.
func readFingerprint(ctx context.Context, root *os.Root, name string, buffer []byte, copyTo io.Writer, expected *File) (File, error) {
	if !artifactPath(name) {
		return File{}, fs.ErrInvalid
	}
	f, before, err := atomicfile.OpenRegular(root, name)
	if err != nil {
		return File{}, err
	}
	defer f.Close()
	if expected != nil && before.Size() != expected.Bytes {
		return File{}, errDifferentSize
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
		file, err := readFingerprint(ctx, root, name, buf, nil, nil)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, invalid("a stable, readable regular file is required at " + name)
		}
		files = append(files, file)
	}
	return files, nil
}

// stillPublished compares the published files with a program's own result.
// Another program can hold a file for a moment.
func (s *Session) stillPublished(ctx context.Context, result []File) error {
	check, err := s.verifyFiles(ctx, result)
	if err != nil {
		return err
	}
	for _, file := range check.Files {
		switch file.State {
		case "pending", "different":
			return errPublishedResult
		case "unreadable":
			err = errResultUnreadable
		}
	}
	return err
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
		local, err := readFingerprint(ctx, root, file.Path, buf, nil, &file)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		state := "ready"
		switch {
		case errors.Is(err, fs.ErrNotExist):
			state = "pending"
		case errors.Is(err, errDifferentSize), err == nil && local != file:
			state = "different"
		case err != nil:
			state = "unreadable"
		}
		check.Files = append(check.Files, FileState{Path: file.Path, State: state})
		check.AllReady = check.AllReady && state == "ready"
	}
	return check, nil
}

// arrived tells whether this PC has exactly the expected files of a handoff.
// The receiver asks on every pass, so it looks at the sizes first and reads
// the same versions of the files only once.
func (s *Session) arrived(ctx context.Context, id string, expected []File) (bool, error) {
	versions := make([]fileVersion, 0, len(expected))
	for _, file := range expected {
		info, err := os.Lstat(filepath.Join(s.root, filepath.FromSlash(file.Path)))
		if err != nil || info.Size() != file.Bytes {
			return false, nil
		}
		versions = append(versions, versionOf(info))
	}
	if same, known := s.cache().knownComparison(id, expected, versions); known {
		return same, nil
	}
	check, err := s.verifyFiles(ctx, expected)
	if err != nil {
		return false, err
	}
	if check.AllReady || slices.ContainsFunc(check.Files, func(f FileState) bool { return f.State == "different" }) {
		s.cache().rememberComparison(id, comparison{expected, versions, check.AllReady})
	}
	return check.AllReady, nil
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
	detail.State = detail.summary().State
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
