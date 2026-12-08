package desktop

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

//go:embed agent-instructions.md
var agentInstructions string

const taskReportingMarker = "<!-- syncworking:task-reporting -->"
const folderMCPMarker = "<!-- syncworking:folder-mcp -->"
const taskLifecycleMarker = "<!-- syncworking:task-lifecycle -->"
const receiverMarker = "<!-- syncworking:receiver -->"
const completionCheckMarker = "<!-- syncworking:completion-check -->"
const gitCheckoutMarker = "<!-- syncworking:git-checkout -->"
const remoteCapacityMarker = "<!-- syncworking:remote-capacity -->"
const trustedPeersMarker = "<!-- syncworking:trusted-peers -->"

func appendAgentGuidance(root *os.Root, name string) (bool, error) {
	for _, marker := range []string{taskReportingMarker, folderMCPMarker, taskLifecycleMarker, receiverMarker, completionCheckMarker, gitCheckoutMarker, remoteCapacityMarker, trustedPeersMarker} {
		_, section, _ := strings.Cut(agentInstructions, marker)
		added, err := appendInstructions(root, name, marker+section, marker)
		if added || err != nil {
			return added, err
		}
	}
	return false, nil
}

// AddAgentInstructions installs the editable guidance in one registered folder.
func (d *Desktop) AddAgentInstructions(projectID, folderID string) (bool, error) {
	release, err := d.registry().LockFolderChanges()
	if err != nil {
		return false, err
	}
	defer release()
	entry, err := d.registry().Read(projectID)
	if err != nil {
		return false, err
	}
	folder, exists := entry.Project.FolderByID(folderID)
	if !exists || !filepath.IsAbs(folder.Path) {
		return false, errors.New("프로젝트 폴더를 찾을 수 없습니다")
	}
	if err := d.registry().CheckFolderOwnership(entry.ID, []projects.Folder{folder}); err != nil {
		return false, err
	}
	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	root, err := os.OpenRoot(folder.Path)
	if err != nil {
		return false, err
	}
	defer root.Close()
	// If AGENTS.md points to CLAUDE.md, update their one source of truth.
	if target, err := root.Readlink("AGENTS.md"); err == nil && filepath.Clean(target) == "CLAUDE.md" {
		return appendAgentGuidance(root, "CLAUDE.md")
	}
	added, err := appendAgentGuidance(root, "AGENTS.md")
	if err != nil {
		return false, err
	}
	agents, aerr := root.Stat("AGENTS.md")
	claude, cerr := root.Stat("CLAUDE.md")
	if aerr == nil && cerr == nil && os.SameFile(agents, claude) {
		return added, nil
	}
	linked, err := appendInstructions(root, "CLAUDE.md", "@AGENTS.md", "@AGENTS.md", "@./AGENTS.md")
	return added || linked, err
}

// Only count instructions in Markdown prose. An import inside a fenced or
// indented example is not an active Claude Code import.
func hasInstruction(text string, markers []string) bool {
	var fence string
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			continue
		}
		line = strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			width := len(line) - len(strings.TrimLeft(line, line[:1]))
			fence = line[:width]
		} else if slices.Contains(markers, line) {
			return true
		}
	}
	return false
}

func appendInstructions(root *os.Root, name, block string, markers ...string) (bool, error) {
	info, err := root.Lstat(name)
	var original string
	flags := os.O_WRONLY | os.O_APPEND
	switch {
	case errors.Is(err, os.ErrNotExist):
		flags |= os.O_CREATE | os.O_EXCL
	case err != nil:
		return false, err
	case !info.Mode().IsRegular():
		return false, fmt.Errorf("%s: 일반 파일을 선택하세요", name)
	default:
		data, err := root.ReadFile(name)
		if err != nil {
			return false, err
		}
		original = strings.TrimPrefix(string(data), "\uFEFF")
		if !utf8.ValidString(original) || strings.IndexByte(original, 0) >= 0 {
			return false, fmt.Errorf("%s: UTF-8로 저장한 뒤 다시 시도하세요", name)
		}
		if hasInstruction(original, markers) {
			return false, nil
		}
	}
	newline := "\n"
	if strings.Contains(original, "\r\n") {
		newline = "\r\n"
	}
	prefix := ""
	if original != "" && !strings.HasSuffix(original, newline+newline) {
		prefix = newline
		if !strings.HasSuffix(original, "\n") {
			prefix += newline
		}
	}
	block = strings.ReplaceAll(block, "\r\n", "\n")
	addition := prefix + strings.ReplaceAll(strings.TrimRight(block, "\n"), "\n", newline) + newline
	file, err := root.OpenFile(name, flags, 0644)
	if err != nil {
		return false, err
	}
	if info != nil {
		current, err := file.Stat()
		if err != nil {
			_ = file.Close()
			return false, err
		}
		if !os.SameFile(info, current) || info.Size() != current.Size() || !info.ModTime().Equal(current.ModTime()) {
			_ = file.Close()
			return false, fmt.Errorf("%s: 파일이 변경되었습니다. 다시 시도하세요", name)
		}
	}
	_, err = file.WriteString(addition)
	err = errors.Join(err, file.Close())
	return err == nil, err
}
