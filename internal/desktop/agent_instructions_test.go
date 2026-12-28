package desktop

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func readTemplate(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func TestAgentInstructions(t *testing.T) {
	latest := readTemplate(t, "agent-instructions.md")
	earlier := readTemplate(t, filepath.Join("testdata", "agent-instructions-v1.0.13.md"))
	edited := strings.Replace(earlier, "### Work with Git on this PC", "### Git at our studio", 1)
	mine := strings.Replace(latest, "### Git\n", "### Git at our studio\n", 1)
	cut := func(text, name string) (before, rest string) {
		at := strings.Index(text, "<!-- syncworking:"+name+" -->")
		return text[:at], text[at:]
	}
	// Every section keeps its place in the file.
	renew := func(text string) string {
		parts := guidanceSections(text)
		for i, section := range parts[1:] {
			if name := strings.Fields(section)[1]; !strings.Contains(section, "at our studio") {
				_, rest := cut(latest, strings.TrimPrefix(name, "syncworking:"))
				parts[i+1] = strings.TrimSpace(guidanceSections(rest)[1]) + "\n\n"
			}
		}
		return strings.Join(parts, "")
	}
	begun, _ := cut(earlier, "receiver")
	_, others := cut(latest, "conflict-review")
	others = strings.Replace(others, "<!-- syncworking:task-lifecycle -->\n", "", 1)
	// Sections that are new since then follow the text of the team.
	_, added := cut(latest, "peer-runs")
	added, _ = cut(added, "task-lifecycle")
	added = "\n" + strings.TrimSpace(added) + "\n"
	const own, tail = "# Team notes\n\nOnly the maintainer commits.\n\n", "Ask before you change shared assets.\n"
	const korean = "\uFEFF# 팀 규칙\r\n\r\n한 사람만 커밋합니다."
	crlf := strings.NewReplacer("\n", "\r\n")
	for _, test := range []struct{ name, before, state, after string }{
		{"new file", "", "missing", latest},
		{"text of the team", korean, "missing", korean + "\r\n\r\n" + crlf.Replace(latest)},
		{"example", "```md\n" + latest + "```\n", "missing", "```md\n" + latest + "```\n\n" + latest},
		{"current", own + latest + "\n" + tail, "current", own + latest + "\n" + tail},
		{"edited", mine, "edited", mine},
		{"v1.0.13", own + earlier + "\n" + tail, "outdated", own + renew(earlier) + tail + added},
		{"v1.0.13 with CRLF", crlf.Replace(own + earlier + "\n" + tail), "outdated", crlf.Replace(own + renew(earlier) + tail + added)},
		{"v1.0.13 after a formatter", strings.ReplaceAll(earlier, "-->\n", "-->\n\n") + "\n" + tail, "outdated", renew(earlier) + tail + added},
		{"v1.0.13 with an edited section", edited + "\n" + tail, "outdated", renew(edited) + tail + added},
		{"part of v1.0.13", begun, "outdated", renew(begun) + others},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := &Desktop{library: t.TempDir()}
			entry := registerAgentProject(t, d, "Team")
			folder := entry.Project.Folders[0]
			agents := filepath.Join(folder.Path, "AGENTS.md")
			for name, text := range map[string]string{agents: test.before, filepath.Join(folder.Path, "CLAUDE.md"): "@AGENTS.md\n"} {
				if err := os.WriteFile(name, []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			check := func(state string, change bool) {
				t.Helper()
				if got, err := d.AgentInstructionState(entry.ID, folder.ID); err != nil || got != state {
					t.Fatalf("state = %q, want %q: %v", got, state, err)
				}
				if changed, err := d.AddAgentInstructions(entry.ID, folder.ID); err != nil || changed != change {
					t.Fatalf("changed = %t, want %t: %v", changed, change, err)
				}
				if data, err := os.ReadFile(agents); err != nil || string(data) != test.after {
					t.Fatalf("got %q\nwant %q: %v", data, test.after, err)
				}
			}
			check(test.state, test.before != test.after)
			if strings.Contains(test.after, "at our studio") {
				check("edited", false)
			} else {
				check("current", false)
			}
		})
	}
}

// On a PC that has just joined, instructions that the app writes would take the
// place of the files that the team already has.
func TestInstructionsWaitForThoseOfTheTeam(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	folder := t.TempDir()
	entry := saveTestProject(t, d, folder)
	id := entry.Project.Folders[0].ID
	openFakeSession(t, d, fake, entry)
	theirs := map[string]any{"name": "AGENTS.md", "version": []string{"AAAAAAA:1"}}
	fake.files = map[string]map[string]any{"AGENTS.md": {"global": theirs}, "CLAUDE.md": {"global": map[string]any{"name": "CLAUDE.md", "version": []string{"AAAAAAA:2"}, "deleted": true}}}
	if _, err := d.AddAgentInstructions(entry.ID, id); err == nil || !strings.Contains(err.Error(), "AGENTS.md") {
		t.Fatal("did not wait for a file that is on its way:", err)
	}
	// While the engine is busy with a large folder, it does not tell.
	fake.silent = "db/file"
	var unanswered engineError
	if _, err := d.AddAgentInstructions(entry.ID, id); !errors.As(err, &unanswered) {
		t.Fatal("did not wait for an answer:", err)
	}
	fake.silent = ""
	if files, err := os.ReadDir(folder); err != nil || len(files) != 0 {
		t.Fatal("wrote into the folder:", files, err)
	}
	const rules = "# Team notes\n"
	putFixture(t, filepath.Join(folder, "AGENTS.md"), rules)
	fake.files["AGENTS.md"]["local"] = theirs
	if changed, err := d.AddAgentInstructions(entry.ID, id); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if data, err := os.ReadFile(filepath.Join(folder, "AGENTS.md")); err != nil || !strings.HasPrefix(string(data), rules) {
		t.Fatalf("lost the text of the team: %q, %v", data, err)
	}
}

// An editor can save a file, or sync can bring or delete one, after the app has
// read it.
func TestInstructionsKeepALaterVersion(t *testing.T) {
	for name, tc := range map[string]struct{ before, after string }{
		"saved":   {"# Team notes\n", "# Team notes\n\nOnly the maintainer commits.\n"},
		"arrived": {"", "# Team notes\n"},
		"deleted": {"# Team notes\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			folder := t.TempDir()
			path := filepath.Join(folder, "AGENTS.md")
			if tc.before != "" {
				putFixture(t, path, tc.before)
			}
			changes, _, err := instructionChanges(folder)
			if err != nil || len(changes) != 2 {
				t.Fatal(changes, err)
			}
			if tc.after != "" {
				putFixture(t, path, tc.after)
			} else if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := changes[0].save(folder); err == nil || !strings.Contains(err.Error(), "AGENTS.md") {
				t.Error("does not say that the file has changed:", err)
			}
			if data, err := os.ReadFile(path); string(data) != tc.after || (tc.after == "") != errors.Is(err, os.ErrNotExist) {
				t.Errorf("has written over it: %q, %v", data, err)
			}
		})
	}
}

// A later release renews only sections whose digest is in the list, and v1.0.13
// adds each of its sections again whose marker is gone.
func TestReleasesRecogniseTheSections(t *testing.T) {
	latest := readTemplate(t, "agent-instructions.md")
	for _, section := range guidanceSections(latest)[1:] {
		marker, _, _ := strings.Cut(section, "\n")
		digest := sha256.Sum256([]byte(strings.ReplaceAll(section, "\n\n", "\n")))
		if !strings.Contains(releasedInstructions, fmt.Sprintf("%x", digest)) {
			t.Errorf("released-instructions.txt needs %x for %s", digest, marker)
		}
	}
	for _, section := range guidanceSections(readTemplate(t, filepath.Join("testdata", "agent-instructions-v1.0.13.md")))[1:] {
		if marker, _, _ := strings.Cut(section, "\n"); strings.Count(latest, marker+"\n") != 1 {
			t.Error("missing marker:", marker)
		}
	}
}

func TestClaudeImportsAgentInstructions(t *testing.T) {
	d := &Desktop{library: t.TempDir()}
	entry := registerAgentProject(t, d, "Team")
	folder := entry.Project.Folders[0]
	claude := filepath.Join(folder.Path, "CLAUDE.md")
	if _, err := d.AddAgentInstructions(entry.ID, "../another-folder"); err == nil {
		t.Fatal("accepted an unregistered folder")
	}
	if err := os.WriteFile(claude, []byte("\xff\xfe@"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AddAgentInstructions(entry.ID, folder.ID); err == nil {
		t.Fatal("changed a file that is not UTF-8")
	}
	if _, err := os.Stat(filepath.Join(folder.Path, "AGENTS.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote half of the instructions", err)
	}
	const example = "# Claude\n\n```md\n@AGENTS.md\n```"
	for before, after := range map[string]string{
		"":                             "@AGENTS.md\n",
		example:                        example + "\n\n@AGENTS.md\n",
		"\uFEFF@AGENTS.md":             "\uFEFF@AGENTS.md",
		"# Instructions\n@./AGENTS.md": "# Instructions\n@./AGENTS.md",
	} {
		if err := errors.Join(os.WriteFile(claude, []byte(before), 0600), os.Chmod(claude, 0640)); err != nil {
			t.Fatal(err)
		}
		if state, err := d.AgentInstructionState(entry.ID, folder.ID); err != nil || before != after && state != "missing" {
			t.Fatal(state, err)
		}
		if _, err := d.AddAgentInstructions(entry.ID, folder.ID); err != nil {
			t.Fatal(err)
		}
		if state, err := d.AgentInstructionState(entry.ID, folder.ID); err != nil || state != "current" {
			t.Fatal(state, err)
		}
		if data, err := os.ReadFile(claude); err != nil || string(data) != after {
			t.Fatalf("got %q, want %q: %v", data, after, err)
		}
		if info, err := os.Stat(claude); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0640 {
			t.Fatal("changed who can read the file", info.Mode(), err)
		}
	}
}

func TestAgentInstructionsRespectLinkedFiles(t *testing.T) {
	d := &Desktop{library: t.TempDir()}
	entry := registerAgentProject(t, d, "Team")
	folder := entry.Project.Folders[0]
	outside := filepath.Join(t.TempDir(), "unrelated.md")
	if err := os.WriteFile(outside, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	agents, claude := filepath.Join(folder.Path, "AGENTS.md"), filepath.Join(folder.Path, "CLAUDE.md")
	link := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, name); err != nil {
			t.Skipf("cannot create test symlink: %v", err)
		}
	}
	// Two names of one file stay together. This link needs no special rights.
	if err := errors.Join(os.WriteFile(agents, []byte("# Team rules\n"), 0600), os.Link(agents, claude)); err != nil {
		t.Fatal(err)
	}
	for _, change := range []bool{true, false} {
		if changed, err := d.AddAgentInstructions(entry.ID, folder.ID); err != nil || changed != change {
			t.Fatal(changed, err)
		}
		a, errA := os.ReadFile(agents)
		c, errC := os.ReadFile(claude)
		if errA != nil || errC != nil || !bytes.Equal(a, c) || bytes.Contains(a, []byte("@AGENTS.md")) || !bytes.HasPrefix(a, []byte("# Team rules\n\n<!-- syncworking:")) {
			t.Fatalf("AGENTS.md %q, %v\nCLAUDE.md %q, %v", a, errA, c, errC)
		}
	}
	if a, err := os.Stat(agents); err != nil {
		t.Fatal(err)
	} else if c, err := os.Stat(claude); err != nil || !os.SameFile(a, c) {
		t.Fatal("the two names lead to different files", err)
	}
	if err := errors.Join(os.Remove(agents), os.Remove(claude)); err != nil {
		t.Fatal(err)
	}
	link(outside, claude)
	if _, err := d.AddAgentInstructions(entry.ID, folder.ID); err == nil {
		t.Fatal("accepted an external instruction link")
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "original" {
		t.Fatal("changed external file", err)
	}
	// One file links to the other. It needs no import and stays a link.
	for name, target := range map[string]string{claude: agents, agents: claude} {
		for _, file := range []string{agents, claude} {
			if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		}
		link(filepath.Base(target), name)
		for _, change := range []bool{true, false} {
			if changed, err := d.AddAgentInstructions(entry.ID, folder.ID); err != nil || changed != change {
				t.Fatal(changed, err)
			}
		}
		if info, err := os.Lstat(name); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatal("replaced the link", err)
		}
		if data, err := os.ReadFile(target); err != nil || string(data) != readTemplate(t, "agent-instructions.md") {
			t.Fatal(string(data), err)
		}
	}
}
