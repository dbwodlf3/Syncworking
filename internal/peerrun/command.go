// Package peerrun runs a command for another PC of a project and carries its
// output back.
package peerrun

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	PowerShell = "powershell"
	Cmd        = "cmd"
	Bash       = "bash"
)

var Shells = []string{PowerShell, Cmd, Bash}

// Command is a command line in the language of its shell.
type Command struct {
	Shell string
	Line  string
	Dir   string // Absolute.
}

// Validate explains to an agent what is wrong with a command.
func (c Command) Validate() error {
	if !slices.Contains(Shells, c.Shell) {
		return errors.New("shell must be powershell, cmd or bash")
	}
	if strings.TrimSpace(c.Line) == "" || !utf8.ValidString(c.Line) || strings.ContainsRune(c.Line, 0) {
		return errors.New("command must contain text")
	}
	// Windows accepts 32767 characters for a whole command line and cmd.exe 8191.
	limit := 16000
	if c.Shell == Cmd {
		limit = 8000
		if strings.ContainsAny(strings.TrimSpace(c.Line), "\r\n") {
			return errors.New("cmd runs a single line; join commands with && or use powershell or bash")
		}
	}
	if len(utf16.Encode([]rune(c.Line))) > limit {
		return errors.New("command is too long; put it in a script file in the shared folder and run that")
	}
	return nil
}

// Exit is how a command ended.
type Exit struct {
	Code          int
	CPUSeconds    float64 // Of all its processes.
	PeakMemory    uint64  // Bytes committed by all its processes at once.
	MemoryLimited bool    // It has been refused memory.
	// Left are the programs that still ran when the shell was done.
	Left []string
}
