package taskmcp

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// onlyReads recognizes shell commands that certainly leave every file alone, so
// that answering a question does not appear as work on the shared folder. The
// text has to be harmless in Bash and in PowerShell, because a client does not
// always tell which of them runs it. Everything else can be a change.
func onlyReads(line string) bool {
	commands, ok := simpleCommands(line)
	return ok && len(commands) > 0 && !slices.ContainsFunc(commands, func(words []string) bool {
		if !leavesFiles(words) {
			return true
		}
		// Bash drops the backslashes that PowerShell keeps.
		bare := make([]string, len(words))
		for i, word := range words {
			bare[i] = strings.ReplaceAll(word, `\`, "")
		}
		return !leavesFiles(bare)
	})
}

// Output that is thrown away, or joined with the other output.
var silenced = regexp.MustCompile(`^(>>?(?:&[12]|[ \t]*(?:/dev/null|\$null)))(?:$|[\s;|&])`)

// simpleCommands splits a command line into the words of its commands. It gives
// up where a shell could write a file or run something nested, and where the
// two shells would divide the text differently.
func simpleCommands(line string) (commands [][]string, ok bool) {
	// PowerShell also accepts typographic quotes, dashes and spaces.
	if strings.ContainsFunc(line, func(r rune) bool { return r > unicode.MaxASCII && (unicode.IsPunct(r) || unicode.IsSpace(r)) }) {
		return nil, false
	}
	var words []string
	var word []byte
	started := false
	endWord := func() {
		if started {
			words = append(words, string(word))
		}
		word, started = nil, false
	}
	endCommand := func() {
		endWord()
		if len(words) > 0 {
			commands = append(commands, words)
		}
		words = nil
	}
	for i := 0; i < len(line); i++ {
		switch ch := line[i]; ch {
		case ' ', '\t':
			endWord()
		case '\r', '\n', ';':
			endCommand()
		case '|':
			endCommand()
			if strings.HasPrefix(line[i:], "||") {
				i++
			}
		case '&':
			if !strings.HasPrefix(line[i:], "&&") {
				return nil, false
			}
			endCommand()
			i++
		case '#': // A comment can contain a single quote.
			if started {
				return nil, false
			}
			if end := strings.IndexAny(line[i:], "\r\n"); end >= 0 {
				i += end - 1
			} else {
				i = len(line)
			}
		case '>':
			match := silenced.FindStringSubmatch(line[i:])
			if match == nil {
				return nil, false
			}
			if stream := string(word); stream == "1" || stream == "2" || stream == "*" {
				word, started = nil, false
			}
			endWord()
			i += len(match[1]) - 1
		case '\'', '"':
			text, _, closed := strings.Cut(line[i+1:], string(ch))
			if !closed || strings.HasSuffix(text, `\`) || (i > 0 && strings.IndexByte("$@", line[i-1]) >= 0) ||
				(ch == '"' && (strings.Contains(text, "`") || strings.Contains(text, "$(") || strings.Contains(text, "${"))) {
				return nil, false
			}
			word, started = append(word, text...), true
			i += len(text) + 1
		case '\\':
			// It separates directories in one shell and escapes in the other.
			if i+1 == len(line) || strings.IndexByte(" \t\r\n;|&<>(){}'\"`$#\\", line[i+1]) >= 0 {
				return nil, false
			}
			word, started = append(word, ch), true
		case '`', '(', ')', '{', '}', '<':
			return nil, false
		default:
			word, started = append(word, ch), true
		}
	}
	endCommand()
	return commands, true
}

// These have no option that writes a file or runs another program.
var readers = strings.Fields(`
	[ basename cat cd cmp comm cut date df diff dir dirname du echo egrep fgrep grep head jq ls nl
	printf pwd readlink realpath sleep stat tail test tr true type wc whoami which
	compare-object fl format-list format-table ft gc gci gcm gi join-path measure measure-object
	get-childitem get-command get-content get-date get-filehash get-item get-itemproperty get-location
	get-process out-null out-string resolve-path select select-object select-string set-location sls
	sort-object split-path test-path where where-object write-host write-output`)

var printedLines = regexp.MustCompile(`^\d+(?:,(?:\d+|\$))?p$`)

// leavesFiles judges one command. An option it does not know for certain counts
// as a change where the command has options that write.
func leavesFiles(words []string) bool {
	name, args := strings.TrimSuffix(strings.ToLower(words[0]), ".exe"), words[1:]
	switch name {
	case "find":
		return !hasOption(args, "-delete", "-exec", "-ok", "-fprint", "-fls")
	case "git":
		return gitLeavesFiles(args)
	case "rg":
		return !hasOption(args, "--pre", "--hostname-bin")
	case "sed":
		return len(args) > 1 && args[0] == "-n" && printedLines.MatchString(args[1]) && !hasOption(args[2:], "-")
	case "sort", "tree": // -o FILE, also inside a group such as -uo, and /O on Windows.
		return !slices.ContainsFunc(args, func(arg string) bool {
			return strings.IndexAny(arg, "-/") == 0 && strings.ContainsAny(arg, "oO")
		})
	case "uniq": // A second name receives the result.
		return !slices.ContainsFunc(args, func(arg string) bool { return len(arg) < 2 || arg[0] != '-' || arg == "--" })
	}
	return slices.Contains(readers, name)
}

func hasOption(args []string, prefixes ...string) bool {
	return slices.ContainsFunc(args, func(arg string) bool {
		return slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(arg, prefix) })
	})
}

func gitLeavesFiles(args []string) bool {
	for len(args) > 0 && args[0] == "--no-pager" {
		args = args[1:]
	}
	if len(args) > 1 && args[0] == "-C" {
		args = args[2:]
	}
	if len(args) == 0 || hasOption(args, "--ou") { // --output=FILE
		return false
	}
	switch args[0] {
	case "blame", "cat-file", "describe", "diff", "log", "ls-files", "ls-tree", "merge-base", "rev-list", "rev-parse", "shortlog", "show", "status":
		return true
	case "branch", "remote", "tag":
		return !slices.ContainsFunc(args[1:], func(arg string) bool {
			return !slices.Contains([]string{"-a", "-l", "-r", "-v", "-vv", "--all", "--list", "--remotes", "--show-current"}, arg)
		})
	case "stash", "worktree":
		return len(args) > 1 && args[1] == "list"
	}
	return false
}
