package desktop

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// Agents can work on a branch in a linked Git worktree. Claude Code creates it
// in .claude/worktrees, which sync leaves out on every PC. The work reaches the
// others through the main checkout, so it counts for the files there.

// inMainCheckout translates a path below the shared folder that lies in such a
// worktree. It reports false for every other path.
func inMainCheckout(root *os.Root, path string) (string, bool) {
	for dir := path; dir != "." && neverShared(dir); dir = filepath.Dir(dir) {
		if _, err := root.Lstat(filepath.Join(dir, ".git")); err != nil {
			continue
		}
		if checkout, ok := mainCheckout(root, dir); ok {
			inside, err := filepath.Rel(dir, path)
			return filepath.Join(checkout, inside), err == nil
		}
		break // Another repository.
	}
	return path, false
}

func neverShared(path string) bool {
	return slices.ContainsFunc(strings.Split(filepath.ToSlash(path), "/"), projects.IsPrivateName)
}

// mainCheckout finds the directory above a worktree whose repository really
// keeps that worktree. Its .git file names the place.
func mainCheckout(root *os.Root, worktree string) (string, bool) {
	data, _, err := atomicfile.ReadRegularAt(root, filepath.ToSlash(filepath.Join(worktree, ".git")), 4096)
	if err != nil {
		return "", false
	}
	place, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok {
		return "", false
	}
	if place = filepath.FromSlash(place); !filepath.IsAbs(place) {
		place = filepath.Join(root.Name(), worktree, place)
	}
	if !realpath.OnDrive(place) {
		// Only the server of the folder itself is safe to look at. Git names it even
		// if the folder is on a mapped drive.
		folder, err := realpath.Resolve(root.Name())
		if err != nil || !strings.EqualFold(filepath.VolumeName(place), filepath.VolumeName(folder)) {
			return "", false
		}
	}
	kept, err := os.Stat(place)
	if err != nil {
		return "", false
	}
	for dir := filepath.Dir(worktree); ; dir = filepath.Dir(dir) {
		info, err := root.Stat(filepath.Join(dir, ".git", "worktrees", filepath.Base(place)))
		if err == nil && os.SameFile(info, kept) {
			return dir, true
		}
		if dir == "." {
			return "", false
		}
	}
}
