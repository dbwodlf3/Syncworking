package handoff

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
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

var errProgramWithdrawn = errors.New("The receiving PC removed or changed the registered program or its private location.")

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

// A folder's private configuration replaces automatic app discovery. A new
// command or file contract receives a new worker ID, including after restart.
func LoadPrograms(state, folderID string, shares []string) ([]LocalService, error) {
	projectID, _, ok := strings.Cut(folderID, "-")
	if state == "" || !ok || !projects.ValidID(projectID) || !projects.ValidFolderID(projectID, folderID) {
		return nil, nil
	}
	dir := filepath.Join(state, "compute")
	config := filepath.Join(dir, folderID+".local.json")
	info, err := os.Lstat(config)
	automatic := errors.Is(err, fs.ErrNotExist)
	var programs []Program
	if automatic {
		programs = []Program{portableProgram()}
		if exe := installedBlender(shares); exe != "" {
			programs = append(programs, Program{Name: "blender-session", Adapter: "blender", Device: "CPU", Executable: exe,
				Description: "Inspect, edit and render a packed Blender scene with Cycles", Tags: []string{"blender", "cpu"}, TimeoutSeconds: 1800})
		}
	} else if err != nil {
		return nil, err
	}
	privateDir, err := projects.ResolveFolderPath(dir)
	if err != nil {
		return nil, err
	}
	for _, share := range shares {
		if share == "" {
			continue
		}
		resolved, err := projects.ResolveFolderPath(share)
		if err != nil {
			return nil, err
		}
		if projects.FoldersOverlap(dir, share) || projects.FoldersOverlap(privateDir, resolved) {
			return nil, errors.New("compute staging must be outside synchronized folders")
		}
	}
	if automatic {
		err = os.MkdirAll(privateDir, 0700)
	} else {
		programs, err = readProgramConfig(privateDir, filepath.Base(config), info)
	}
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var services []LocalService
	for i := range programs {
		p := &programs[i]
		if !tagPattern.MatchString(p.Name) || seen[p.Name] || !textWithin(p.Description, 1024) || !p.validContract() {
			return nil, fmt.Errorf("invalid name, description or file contract in compute profile %d", i+1)
		}
		seen[p.Name] = true
		if p.TimeoutSeconds == 0 {
			p.TimeoutSeconds = 3600
		}
		if p.TimeoutSeconds < 1 || int64(p.TimeoutSeconds) > (1<<63-1)/int64(time.Second) {
			return nil, fmt.Errorf("invalid timeout in compute profile %q", p.Name)
		}
		if !p.portable {
			exe, ok := process.LocalFile(p.Executable, shares)
			if !ok {
				return nil, fmt.Errorf("compute profile %q requires an installed executable outside synchronized folders", p.Name)
			}
			p.Executable = exe
		}
		p.directory = privateDir
		p.state, p.shares = state, shares
		if p.Tags, err = sortedTags(p.Tags); err != nil {
			return nil, err
		}
		slices.Sort(p.Inputs)
		slices.Sort(p.Outputs)
		spec, err := json.Marshal(p)
		if err != nil {
			return nil, err
		}
		if automatic {
			spec = append([]byte("installed app\x00"), spec...)
		}
		digest := sha256.Sum256(spec)
		p.identity = hex.EncodeToString(digest[:])
		prefix := "compute."
		if p.Adapter != "" {
			prefix = "app."
		}
		services = append(services, LocalService{Name: p.Name, Kind: prefix + p.Name, Capabilities: p.Description, Tags: p.Tags, Program: p})
	}
	return services, nil
}

func readProgramConfig(dir, name string, info fs.FileInfo) ([]Program, error) {
	const maxConfigBytes = 64 << 10
	if !info.Mode().IsRegular() || info.Size() > maxConfigBytes {
		return nil, errors.New("compute profile must be a local JSON file up to 64 KiB")
	}
	file, err := os.OpenInRoot(dir, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return nil, errors.New("compute profile changed while opening it")
	}
	var programs []Program
	source := &io.LimitedReader{R: file, N: maxConfigBytes + 1}
	decoder := json.NewDecoder(source)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&programs); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || source.N == 0 {
		return nil, errors.New("invalid compute profile JSON")
	}
	return programs, nil
}

// Recheck the receiver's settings and shared paths at the point of use. Work
// can sit in the queue or spend time staging inputs after it was advertised.
func (s *Session) programOffered(p *Program) bool {
	if !s.stillBound() {
		return false
	}
	shares := p.shares
	if s.SharedPaths != nil {
		var err error
		shares, err = s.SharedPaths()
		if err != nil {
			return false
		}
	}
	offers, err := LoadPrograms(p.state, s.folderID, shares)
	return err == nil && slices.ContainsFunc(offers, func(o LocalService) bool {
		return o.Program.identity == p.identity && o.Program.directory == p.directory
	})
}
