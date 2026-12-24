package handoff

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// ProgramFiles is the public contract. The command and its arguments stay on
// the computer offering the program.
type ProgramFiles struct {
	Inputs  []string `json:"inputs"`
	Outputs []string `json:"outputs"`
}

type Program struct {
	ProgramFiles
	Name           string               `json:"name"`
	Description    string               `json:"description"`
	Executable     string               `json:"executable"`
	Args           []string             `json:"args"`
	Tags           []string             `json:"tags,omitempty"`
	TimeoutSeconds int                  `json:"timeout_seconds,omitempty"`
	Adapter        string               `json:"adapter,omitempty"`
	Device         string               `json:"device,omitempty"`
	Actions        map[string]AppAction `json:"actions,omitempty"`
	directory      string
	identity       string
	state          string
	shares         []string
	portable       bool
}

func isProgramService(service string) bool {
	name, ok := strings.CutPrefix(service, "compute.")
	return ok && tagPattern.MatchString(name)
}

func (files *ProgramFiles) valid() bool {
	return files != nil && len(files.Outputs) > 0 && files.validNames()
}

func (files ProgramFiles) validNames() bool {
	if len(files.Inputs) > 16 || len(files.Outputs) > 16 {
		return false
	}
	seen := map[string]bool{}
	for _, names := range [][]string{files.Inputs, files.Outputs} {
		for _, name := range names {
			key := strings.ToLower(name)
			if seen[key] || len(name) > 200 || path.Base(name) != name || strings.HasPrefix(name, ".") || !artifactPath(name) {
				return false
			}
			seen[key] = true
		}
	}
	return true
}

func (files ProgramFiles) matchInputs(paths []string) bool {
	names := make([]string, len(paths))
	for i, name := range paths {
		names[i] = path.Base(name)
	}
	slices.Sort(names)
	return slices.Equal(files.Inputs, names)
}

func (files ProgramFiles) outputPaths(id string) []string {
	result := make([]string, len(files.Outputs))
	for i, name := range files.Outputs {
		result[i] = path.Join("handoffs", id, name)
	}
	return result
}

// ProgramLoader reads the private compute profiles of several folders. The
// staging directory, the shares and the installed programs are the same for all
// of them and are looked up once.
type ProgramLoader struct {
	state, directory string
	shares, resolved []string
	shared           bool // The staging directory overlaps a share.
	err              error
	blender          func() string
	executables      map[string]string
}

func NewProgramLoader(state string, shares []string) *ProgramLoader {
	l := &ProgramLoader{state: state, shares: shares, executables: map[string]string{}}
	l.blender = sync.OnceValue(func() string { return installedBlender(shares) })
	if state != "" {
		l.err = l.locateStaging()
	}
	return l
}

// programDirectory holds the private settings of the programs and their runs.
func programDirectory(state string) string { return filepath.Join(state, "compute") }

func (l *ProgramLoader) locateStaging() (err error) {
	dir := programDirectory(l.state)
	if l.directory, err = projects.ResolveFolderPath(dir); err != nil {
		return err
	}
	for _, share := range l.shares {
		// A share on a disconnected drive is known by its registered path only.
		resolved, err := projects.ResolveFolderPath(share)
		if err != nil {
			resolved = share
		}
		l.shared = l.shared || share != "" && (projects.FoldersOverlap(dir, share) || projects.FoldersOverlap(l.directory, resolved))
		l.resolved = append(l.resolved, resolved)
	}
	if l.shared {
		return nil
	}
	return os.MkdirAll(l.directory, 0700)
}

func LoadPrograms(state, folderID string, shares []string) ([]LocalService, []ProfileProblem, error) {
	return NewProgramLoader(state, shares).Load(folderID)
}

// Load returns the folder's valid programs and a problem for each rejected
// profile. A folder's private configuration replaces automatic app discovery. A
// new command or file contract receives a new worker ID, including after
// restart. An error means that the current settings are unknown, for example
// while the file is being saved.
func (l *ProgramLoader) Load(folderID string) ([]LocalService, []ProfileProblem, error) {
	services, problems, _, err := l.load(folderID)
	return services, problems, err
}

// load also names the services whose program has no file at the moment.
func (l *ProgramLoader) load(folderID string) (services []LocalService, problems []ProfileProblem, missing []string, err error) {
	projectID, _, ok := strings.Cut(folderID, "-")
	if l.state == "" || !ok || !projects.ValidID(projectID) || !projects.ValidFolderID(projectID, folderID) {
		return nil, nil, nil, nil
	}
	name := folderID + ".local.json"
	unreadable := ProfileProblem{File: name, Code: "profile.unreadable", Message: "cannot read the private compute settings"}
	if l.err != nil {
		return nil, []ProfileProblem{unreadable}, nil, unreadable
	}
	if l.shared {
		return nil, []ProfileProblem{{File: name, Code: "profile.staging", Message: "compute staging must be outside synchronized folders"}}, nil, nil
	}
	programs, err := readProgramConfig(l.directory, name)
	automatic := errors.Is(err, fs.ErrNotExist)
	if automatic {
		programs = []Program{portableProgram()}
		blender := Program{Name: "blender-session", Adapter: "blender", Device: "CPU", Executable: l.blender(),
			Description: "Inspect, edit and render a packed Blender scene with Cycles", Tags: []string{"blender", "cpu"}, TimeoutSeconds: 1800}
		if blender.Executable != "" {
			programs = append(programs, blender)
		} else {
			missing = append(missing, blender.service())
		}
	} else if err != nil {
		problem, ok := errors.AsType[ProfileProblem](err)
		if !ok {
			problem = unreadable
		}
		problem.File = name
		return nil, []ProfileProblem{problem}, nil, problem
	}
	seen := map[string]bool{}
	for i := range programs {
		p := &programs[i]
		problem := l.check(p)
		if problem.Code == "" && seen[p.Name] {
			problem = ProfileProblem{Code: "profile.duplicate", Message: "another profile in this file has the same name"}
		}
		if problem.Code != "" {
			problem.File, problem.Profile = name, p.Name
			if !tagPattern.MatchString(p.Name) {
				problem.Profile = "#" + strconv.Itoa(i+1)
			}
			problems = append(problems, problem)
			if problem.Code == executableMissing {
				missing = append(missing, p.service())
			}
			continue
		}
		seen[p.Name] = true
		p.directory, p.state, p.shares = l.directory, l.state, l.shares
		if p.identity, err = p.digest(automatic); err != nil {
			return nil, nil, nil, err
		}
		services = append(services, LocalService{Name: p.Name, Kind: p.service(), Capabilities: p.Description, Tags: p.Tags, Program: p})
	}
	return services, problems, missing, nil
}

// service is the name under which other PCs request the program.
func (p Program) service() string {
	if p.Adapter != "" {
		return "app." + p.Name
	}
	return "compute." + p.Name
}

// errProgramAway means that an update replaces the program's file, or that its
// drive is away. The settings still offer the program, so its requests wait.
var errProgramAway = conflict("the registered program is missing at the moment")

// offers looks for a program in the folder's current settings. An error means
// that this cannot be told right now.
func (l *ProgramLoader) offers(folderID, service string, wanted func(LocalService) bool) (bool, error) {
	services, _, missing, err := l.load(folderID)
	switch {
	case err != nil:
		return false, err
	case slices.ContainsFunc(services, wanted):
		return true, nil
	case slices.Contains(missing, service):
		return false, errProgramAway
	}
	return false, nil
}

// The identity names the physical file, so a link that leads to another file
// makes another program. So does another name for the same file.
func (p Program) digest(automatic bool) (string, error) {
	chosen := p.Executable
	if !p.portable {
		var err error
		if p.Executable, err = realpath.ResolveKeepingDrive(chosen); err != nil {
			return "", err
		}
	}
	spec, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	if automatic {
		spec = append([]byte("installed app\x00"), spec...)
	}
	if !strings.EqualFold(chosen, p.Executable) {
		spec = append(append(spec, 0), chosen...)
	}
	digest := sha256.Sum256(spec)
	return hex.EncodeToString(digest[:]), nil
}

// ProfileProblem tells the owner of this PC why a compute profile, or the
// whole file, is not offered. The window shows the code in the user's language.
type ProfileProblem struct {
	File    string            `json:"file"`
	Profile string            `json:"profile,omitempty"`
	Code    string            `json:"code"`
	Params  map[string]string `json:"params,omitempty"`
	Message string            `json:"message"`
}

const executableMissing = "profile.executable-missing"

func (p ProfileProblem) Error() string {
	if p.Profile == "" {
		return p.File + ": " + p.Message
	}
	return p.File + ": profile " + p.Profile + ": " + p.Message
}

// check completes the profile's defaults and normalizes it.
func (l *ProgramLoader) check(p *Program) ProfileProblem {
	if p.TimeoutSeconds == 0 {
		p.TimeoutSeconds = 3600
	}
	tags, err := sortedTags(p.Tags)
	field := p.invalidField()
	switch {
	case !tagPattern.MatchString(p.Name):
		field = "name"
	case !textWithin(p.Description, 1024):
		field = "description"
	case p.TimeoutSeconds < 1 || int64(p.TimeoutSeconds) > (1<<63-1)/int64(time.Second):
		field = "timeout_seconds"
	case err != nil:
		field = "tags"
	}
	if field != "" {
		return ProfileProblem{Code: "profile.field", Params: map[string]string{"field": field}, Message: "invalid or missing " + field}
	}
	if !p.portable {
		exe, known := l.executables[p.Executable]
		if !known {
			exe, _ = process.LocalFile(p.Executable, l.shares)
			l.executables[p.Executable] = exe
		}
		if exe == "" {
			if info, err := os.Stat(p.Executable); err != nil || !filepath.IsAbs(p.Executable) || !info.Mode().IsRegular() {
				return ProfileProblem{Code: executableMissing, Message: "executable must be the absolute path of an installed program"}
			}
			return ProfileProblem{Code: "profile.executable-shared", Message: "the executable must be outside synchronized folders"}
		}
		p.Executable = exe
	}
	args := p.Args
	for _, name := range slices.Sorted(maps.Keys(p.Actions)) {
		args = slices.Concat(args, p.Actions[name].Args)
	}
	if i := slices.IndexFunc(args, l.sharedArgument); i >= 0 {
		return ProfileProblem{Code: "profile.argument-shared", Params: map[string]string{"argument": args[i]},
			Message: "the argument " + strconv.Quote(args[i]) + " names a file in a synchronized folder, where every participant can replace it"}
	}
	p.Tags = tags
	slices.Sort(p.Inputs)
	slices.Sort(p.Outputs)
	return ProfileProblem{}
}

// mentions reports whether a text has the path of a folder in it, for example
// behind an option or in a line of script. The path can go on behind a separator,
// but not with more characters of the same name.
func mentions(text, folder string) bool {
	plain := func(s string) string {
		if runtime.GOOS == "windows" {
			s = strings.ToLower(strings.ReplaceAll(s, `\`, "/"))
		}
		for strings.Contains(s, "//") { // Scripts double a backslash.
			s = strings.ReplaceAll(s, "//", "/")
		}
		return s
	}
	text, folder = plain(text), strings.TrimSuffix(plain(folder), "/")
	for start := 0; folder != ""; start++ {
		i := strings.Index(text[start:], folder)
		if i < 0 {
			break
		}
		start += i
		before, after := text[:start], text[start+len(folder):]
		// A name that leads into it makes it the end of another path, such as ./data
		// or cache:/data. An option does not: -oE:\data, /oE:\data.
		lead := strings.TrimRightFunc(before, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_.", r) })
		begins := lead == before || before[len(lead)] == '-' || strings.Contains(folder, ":") && strings.HasSuffix(lead, "/")
		// A blank ends it in a line of script, where a longer name needs quotation
		// marks. Anywhere else it can be part of one, such as the copy "data (2)".
		// An apostrophe ends it only if there is one before it.
		unquoted := strings.LastIndexAny(before, " \t\n") > strings.LastIndexAny(before, "\"'`")
		ends := after == "" || strings.IndexByte("/\"`;:,)]}&|<>\t\r\n", after[0]) >= 0 ||
			after[0] == ' ' && unquoted || after[0] == '\'' && strings.Contains(before, "'")
		if begins && ends {
			return true
		}
	}
	return false
}

// sharedArgument also looks at the value of an --option=value argument.
// Relative paths start in the run's private directory.
func (l *ProgramLoader) sharedArgument(arg string) bool {
	_, value, _ := strings.Cut(arg, "=")
	for _, name := range []string{arg, value} {
		if name == "" {
			continue
		}
		if !filepath.IsAbs(name) {
			name = filepath.Join(l.directory, "run", name)
		}
		resolved, err := projects.ResolveFolderPath(name)
		if err != nil {
			resolved = name // Not a usable path. It can still spell one.
		}
		for i, share := range l.shares {
			if share != "" && (mentions(arg, share) || mentions(arg, l.resolved[i]) ||
				projects.ContainsPath(share, name) || projects.ContainsPath(l.resolved[i], resolved)) {
				return true
			}
		}
	}
	return false
}

func readProgramConfig(dir, name string) ([]Program, error) {
	const maxConfigBytes = 64 << 10
	info, err := os.Lstat(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxConfigBytes {
		return nil, ProfileProblem{Code: "profile.file", Message: "the compute profile must be a local JSON file up to 64 KiB"}
	}
	data, err := atomicfile.ReadRegular(filepath.Join(dir, name), maxConfigBytes)
	if err != nil {
		return nil, err
	}
	// Windows editors and PowerShell can put a byte order mark first.
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	var programs []Program
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&programs); err == nil && decoder.Decode(new(json.RawMessage)) != io.EOF {
		err = errors.New("more than one JSON value")
	}
	if err == nil {
		return programs, nil
	}
	params := map[string]string{"detail": strings.TrimPrefix(err.Error(), "json: ")}
	message := "invalid JSON: " + params["detail"]
	if syntax, ok := errors.AsType[*json.SyntaxError](err); ok {
		params["line"] = strconv.Itoa(1 + bytes.Count(data[:min(int(syntax.Offset), len(data))], []byte("\n")))
		message = "invalid JSON in line " + params["line"] + ": " + params["detail"]
	}
	return nil, ProfileProblem{Code: "profile.json", Params: params, Message: message}
}

// programOffered rechecks the receiver's settings and shared paths at the point
// of use. Work can sit in the queue or spend time staging inputs after it was
// advertised. An error means that this cannot be told right now. See checkOffered.
func (s *Session) programOffered(p *Program) (bool, error) {
	if err := s.stillBound(); errors.Is(err, ErrUnbound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	shares := p.shares
	if s.SharedPaths != nil {
		var err error
		if shares, err = s.SharedPaths(); err != nil {
			return false, err
		}
	}
	return NewProgramLoader(p.state, shares).offers(s.folderID, p.service(), func(o LocalService) bool {
		return o.Program.identity == p.identity && o.Program.directory == p.directory
	})
}

// checkOffered returns programWithdrawn if this PC certainly stopped offering
// the program. A single negative answer can come from a settings file that is
// being replaced. New work also waits after any other error.
func (s *Session) checkOffered(p *Program) error {
	offered, err := s.programOffered(p)
	if err == nil && !offered {
		time.Sleep(250 * time.Millisecond)
		offered, err = s.programOffered(p)
	}
	if err == nil && !offered {
		return programWithdrawn
	}
	return err
}
