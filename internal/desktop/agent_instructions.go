package desktop

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

//go:embed agent-instructions.md
var agentInstructions string

// Digests tell a section that a release wrote from one that the team edited.
//
//go:embed released-instructions.txt
var releasedInstructions string

func (d *Desktop) registeredFolder(projectID, folderID string) (projects.Folder, error) {
	entry, err := d.registry().Read(projectID)
	if err != nil {
		return projects.Folder{}, err
	}
	folder, exists := entry.Project.FolderByID(folderID)
	if !exists || !filepath.IsAbs(folder.Path) {
		return projects.Folder{}, errors.New("프로젝트 폴더를 찾을 수 없습니다")
	}
	return folder, nil
}

// AddAgentInstructions writes the editable guidance into one registered folder
// and renews what earlier releases wrote there.
func (d *Desktop) AddAgentInstructions(projectID, folderID string) (bool, error) {
	if err := d.checkInstructionsArrived(projectID, folderID); err != nil {
		return false, err
	}
	release, err := d.registry().LockFolderChanges()
	if err != nil {
		return false, err
	}
	defer release()
	folder, err := d.registeredFolder(projectID, folderID)
	if err != nil {
		return false, err
	}
	if err := d.registry().CheckFolderOwnership(projectID, []projects.Folder{folder}); err != nil {
		return false, err
	}
	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	changes, _, err := instructionChanges(folder.Path)
	if err != nil {
		return false, err
	}
	for _, file := range changes {
		if err := file.save(folder.Path); err != nil {
			return false, err
		}
	}
	return len(changes) > 0, nil
}

// checkInstructionsArrived refuses while the files of the team are still on their
// way, for example to a PC that has just joined. New ones would take their place
// on every PC. Nobody knows that while sync is stopped.
func (d *Desktop) checkInstructionsArrived(projectID, folderID string) error {
	entry, err := d.registry().Read(projectID)
	if err != nil {
		return err
	}
	folder, _ := entry.Project.FolderByID(folderID)
	names := []string{"AGENTS.md", "CLAUDE.md"}
	state, err := d.folderSync(&taskWorkspace{entry: entry, folder: folder}, names)
	var unanswered engineError
	if errors.As(err, &unanswered) {
		return err // The engine is often busy right after a PC has joined.
	}
	if err != nil {
		return nil // The folder itself tells more when it is opened.
	}
	for i, file := range state.Files {
		if file.State == "arriving" {
			return fmt.Errorf("%s 파일을 아직 받는 중입니다. 동기화가 끝난 뒤 다시 시도하세요", names[i])
		}
	}
	return nil
}

// AgentInstructionState tells what AddAgentInstructions finds in a folder. It
// writes instructions that are "missing" or "outdated". Sections that the team
// "edited" stay as they are, and "current" instructions need nothing.
func (d *Desktop) AgentInstructionState(projectID, folderID string) (string, error) {
	folder, err := d.registeredFolder(projectID, folderID)
	if err != nil {
		return "", err
	}
	_, state, err := instructionChanges(folder.Path)
	return state, err
}

type instructionFile struct {
	name, before, text string
	alias              string // A hard link to the file, which replacing it separates.
}

func (file instructionFile) save(folder string) error {
	err := file.write(folder)
	if errors.Is(err, atomicfile.ErrChanged) || errors.Is(err, os.ErrExist) || errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s: 파일이 변경되었습니다. 다시 시도하세요", file.name)
	}
	return err
}

// write keeps the permissions of the file, which belongs to the team, and what
// an editor or sync has put there since it was read.
func (file instructionFile) write(folder string) error {
	path := filepath.Join(folder, file.name)
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) && file.before == "" {
		created, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		_, err = created.WriteString(file.text)
		return errors.Join(err, created.Close())
	}
	if err != nil {
		return err
	}
	if err := atomicfile.Exchange(path, folder, []byte(file.before), []byte(file.text)); err != nil {
		return err
	}
	if err := os.Chmod(path, info.Mode().Perm()); err != nil {
		return err
	}
	if file.alias == "" {
		return nil
	}
	return atomicfile.Link(path, filepath.Join(folder, file.alias), []byte(file.before))
}

func instructionChanges(folder string) (changes []instructionFile, state string, err error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	linked := func(name, target string) bool {
		link, err := root.Readlink(name)
		return err == nil && filepath.Clean(link) == target
	}
	guide := "AGENTS.md"
	// If AGENTS.md points to CLAUDE.md, update their one source of truth.
	if linked(guide, "CLAUDE.md") {
		guide = "CLAUDE.md"
	}
	text, err := readInstructions(root, guide)
	if err != nil {
		return nil, "", err
	}
	alias := ""
	if guide == "AGENTS.md" && sameFile(root, guide, "CLAUDE.md") {
		alias = "CLAUDE.md"
	}
	renewed, state := renewGuidance(text)
	if renewed != text {
		changes = append(changes, instructionFile{name: guide, before: text, text: renewed, alias: alias})
	}
	if guide == "CLAUDE.md" || alias != "" || linked("CLAUDE.md", guide) {
		return changes, state, nil
	}
	text, err = readInstructions(root, "CLAUDE.md")
	if err != nil {
		return nil, "", err
	}
	for _, line := range proseLines(strings.TrimPrefix(text, "\uFEFF")) {
		if line == "@AGENTS.md" || line == "@./AGENTS.md" {
			return changes, state, nil
		}
	}
	return append(changes, instructionFile{name: "CLAUDE.md", before: text, text: appendBlock(text, "@AGENTS.md")}), "missing", nil
}

// sameFile reports whether two names are hard links to one file.
func sameFile(root *os.Root, name, other string) bool {
	a, err := root.Lstat(name)
	if err != nil {
		return false
	}
	b, err := root.Lstat(other)
	return err == nil && os.SameFile(a, b)
}

func readInstructions(root *os.Root, name string) (string, error) {
	data, _, err := atomicfile.ReadRegularAt(root, name, 4<<20)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	if text := string(data); utf8.ValidString(text) && !strings.Contains(text, "\x00") {
		return text, nil
	}
	return "", fmt.Errorf("%s: UTF-8로 저장한 뒤 다시 시도하세요", name)
}

// renewGuidance adds missing sections and replaces those of earlier releases.
func renewGuidance(text string) (renewed, state string) {
	body := strings.TrimPrefix(text, "\uFEFF")
	bom := text[:len(text)-len(body)]
	missing := guidanceSections(strings.ReplaceAll(agentInstructions, "\r\n", "\n"))[1:]
	parts := guidanceSections(body)
	state = "current"
	for i, part := range parts[1:] {
		marker, _, _ := strings.Cut(part, "\n")
		at := slices.IndexFunc(missing, func(section string) bool {
			return strings.HasPrefix(section, strings.TrimSpace(marker)+"\n")
		})
		if at < 0 {
			continue // A duplicate, or a section of a newer release.
		}
		current, _ := releasedText(missing[at])
		if digest, length := releasedText(part); length == 0 {
			if state == "current" {
				state = "edited"
			}
		} else if digest != current {
			parts[i+1] = block(missing[at], body) + part[length:]
			state = "outdated"
		}
		missing = slices.Delete(missing, at, at+1)
	}
	body = strings.Join(parts, "")
	if len(missing) > 0 {
		body, state = appendBlock(body, strings.Join(missing, "")), "outdated"
	}
	if len(parts) == 1 {
		state = "missing"
	}
	return bom + body, state
}

// guidanceSections cuts a text before each marker. The first part has none.
func guidanceSections(text string) []string {
	var parts []string
	start := 0
	for at, line := range proseLines(text) {
		if strings.HasPrefix(line, "<!-- syncworking:") {
			parts = append(parts, text[start:at])
			start = at
		}
	}
	return append(parts, text[start:])
}

// releasedText returns the digest and the length of the text that a release
// wrote at the start of a section. A person's own text can follow a blank line.
// Formatters add and remove blank lines, so the digest leaves them out.
func releasedText(section string) (digest string, length int) {
	hash, at := sha256.New(), 0
	for line := range strings.Lines(section) {
		at += len(line)
		if strings.TrimSpace(line) == "" {
			continue
		}
		fmt.Fprintln(hash, strings.TrimRight(line, "\r\n"))
		next, _, _ := strings.Cut(section[at:], "\n")
		if sum := hex.EncodeToString(hash.Sum(nil)); strings.TrimSpace(next) == "" && strings.Contains(releasedInstructions, sum) {
			digest, length = sum, at
		}
	}
	return digest, length
}

// proseLines returns the lines outside code blocks with their positions. An
// import or a marker inside a fenced or indented example is not active.
func proseLines(text string) iter.Seq2[int, string] {
	return func(yield func(int, string) bool) {
		var fence string
		end := 0
		for raw := range strings.Lines(text) {
			end += len(raw)
			line := strings.TrimSpace(raw)
			switch {
			case strings.HasPrefix(raw, "    ") || strings.HasPrefix(raw, "\t"):
			case fence != "":
				if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
					fence = ""
				}
			case strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~"):
				fence = line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
			case !yield(end-len(raw), line):
				return
			}
		}
	}
}

// block ends a text with one line break and uses the line breaks of the file.
func block(text, file string) string {
	text = strings.TrimRight(text, "\n") + "\n"
	if strings.Contains(file, "\r\n") {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return text
}

func appendBlock(file, text string) string {
	newline := block("", file)
	if file != "" && !strings.HasSuffix(file, "\n") {
		file += newline
	}
	if file != "" && !strings.HasSuffix(file, newline+newline) {
		file += newline
	}
	return file + block(text, file)
}
