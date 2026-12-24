package handoff

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	OpenAppTool = "open_app_session"
	RunAppTool  = "run_app_script"
	GetAppTool  = "get_app_session"
	StopAppTool = "stop_app_session"
)

var verbName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
var blenderCommands = []string{"inspect()", "samples(count)", "resolution(width, height)", "frame(number)", "camera(name)", "move(name, x, y, z)", "render()", "export_scene()"}

// AppAction is defined on the receiving PC. The sender supplies only its name.
type AppAction struct {
	Args    []string `json:"args"`
	Outputs []string `json:"outputs,omitempty"`
}

type AppOffer struct {
	Adapter   string   `json:"adapter"`
	Device    string   `json:"device,omitempty"`
	Inputs    []string `json:"inputs,omitempty"`
	Commands  []string `json:"commands"`
	PublicKey string   `json:"public_key"`
}

func isAppService(service string) bool {
	name, ok := strings.CutPrefix(service, "app.")
	return ok && tagPattern.MatchString(name)
}

// invalidField names the first setting that does not fit the kind of program.
func (p *Program) invalidField() string {
	if p.Adapter == "" {
		switch {
		case p.Device != "":
			return "device"
		case p.Actions != nil:
			return "actions"
		case !p.ProgramFiles.valid():
			return "inputs/outputs"
		}
		return ""
	}
	if len(p.Args) != 0 {
		return "args"
	}
	if len(p.Outputs) != 0 {
		return "outputs"
	}
	switch p.Adapter {
	case "blender":
		if p.Device == "" {
			p.Device = "CPU"
		}
		switch {
		case !slices.Contains([]string{"CPU", "CUDA", "OPTIX", "HIP", "ONEAPI", "METAL"}, p.Device):
			return "device"
		case len(p.Inputs) != 0:
			return "inputs"
		case p.Actions != nil:
			return "actions"
		}
		return ""
	case "actions":
		if p.Device != "" {
			return "device"
		}
		return p.invalidAction()
	}
	return "adapter"
}

func (p *Program) invalidAction() string {
	if len(p.Actions) < 1 || len(p.Actions) > 32 {
		return "actions"
	}
	outputs := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(p.Actions)) {
		action := p.Actions[name]
		files := ProgramFiles{Inputs: p.Inputs, Outputs: action.Outputs}
		if !verbName.MatchString(name) || len(action.Args) > 64 || !files.validNames() {
			return "actions." + name
		}
		for _, output := range action.Outputs {
			lower := strings.ToLower(output)
			if previous, ok := outputs[lower]; ok && previous != output {
				return "actions." + name
			}
			outputs[lower] = output
		}
	}
	if len(outputs) > 16 {
		return "actions"
	}
	return ""
}

func (p *Program) appOffer(public string) *AppOffer {
	o := &AppOffer{Adapter: p.Adapter, Device: p.Device, Inputs: p.Inputs, PublicKey: public}
	if p.Adapter == "blender" {
		o.Inputs = []string{"*.blend"}
		o.Commands = blenderCommands
	} else {
		for _, name := range slices.Sorted(maps.Keys(p.Actions)) {
			o.Commands = append(o.Commands, name+"()")
		}
	}
	return o
}

func (o *AppOffer) accepts(inputs []string) bool {
	if o == nil || len(o.PublicKey) != ed25519.PublicKeySize*2 {
		return false
	}
	if o.Adapter == "blender" {
		return len(inputs) == 1 && strings.EqualFold(path.Ext(inputs[0]), ".blend")
	}
	return o.Adapter == "actions" && (ProgramFiles{Inputs: o.Inputs}).matchInputs(inputs)
}

func appPrivate(folder, secret string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("Syncworking app session v1\x00" + folder + "\x00" + secret))
	return ed25519.NewKeyFromSeed(seed[:])
}

func appPublic(folder, secret string) string {
	return hex.EncodeToString(appPrivate(folder, secret).Public().(ed25519.PublicKey))
}
