package desktop

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

//go:embed agent-instructions.md
var agentInstructions string

func missingAgentGuidance(installed map[string]bool) string {
	var result strings.Builder
	include := false
	for line := range strings.SplitAfterSeq(agentInstructions, "\n") {
		if marker := strings.TrimSpace(line); strings.HasPrefix(marker, "<!-- syncworking:") {
			include = !installed[marker]
		}
		if include {
			result.WriteString(line)
		}
	}
	return result.String()
}

func missingClaudeImport(installed map[string]bool) string {
	if installed["@AGENTS.md"] || installed["@./AGENTS.md"] {
		return ""
	}
	return "@AGENTS.md"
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
		return appendInstructions(root, "CLAUDE.md", missingAgentGuidance)
	}
	added, err := appendInstructions(root, "AGENTS.md", missingAgentGuidance)
	if err != nil {
		return false, err
	}
	agents, aerr := root.Stat("AGENTS.md")
	claude, cerr := root.Stat("CLAUDE.md")
	if aerr == nil && cerr == nil && os.SameFile(agents, claude) {
		return added, nil
	}
	linked, err := appendInstructions(root, "CLAUDE.md", missingClaudeImport)
	return added || linked, err
}

// Only count instructions in Markdown prose. An import inside a fenced or
// indented example is not an active Claude Code import.
func installedInstructions(text string) map[string]bool {
	markers := make(map[string]bool)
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
		} else if strings.HasPrefix(line, "<!-- syncworking:") || line == "@AGENTS.md" || line == "@./AGENTS.md" {
			markers[line] = true
		}
	}
	return markers
}

func appendInstructions(root *os.Root, name string, missing func(map[string]bool) string) (bool, error) {
	data, info, err := atomicfile.ReadRegularAt(root, name, 4<<20)
	flags := os.O_WRONLY | os.O_APPEND
	if errors.Is(err, os.ErrNotExist) {
		flags |= os.O_CREATE | os.O_EXCL
	} else if err != nil {
		return false, fmt.Errorf("%s: %w", name, err)
	}
	original := strings.TrimPrefix(string(data), "\uFEFF")
	if !utf8.ValidString(original) || strings.IndexByte(original, 0) >= 0 {
		return false, fmt.Errorf("%s: UTF-8로 저장한 뒤 다시 시도하세요", name)
	}
	block := missing(installedInstructions(original))
	if block == "" {
		return false, nil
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
