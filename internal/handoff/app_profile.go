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

func (p *Program) validContract() bool {
	if p.Adapter == "" {
		return p.Device == "" && p.Actions == nil && p.ProgramFiles.valid()
	}
	if len(p.Args) != 0 || len(p.Outputs) != 0 {
		return false
	}
	switch p.Adapter {
	case "blender":
		if p.Device == "" {
			p.Device = "CPU"
		}
		return len(p.Inputs) == 0 && p.Actions == nil && slices.Contains([]string{"CPU", "CUDA", "OPTIX", "HIP", "ONEAPI", "METAL"}, p.Device)
	case "actions":
		if p.Device != "" || len(p.Actions) < 1 || len(p.Actions) > 32 {
			return false
		}
		outputs := map[string]string{}
		for name, action := range p.Actions {
			if !verbName.MatchString(name) || len(action.Args) > 64 || len(action.Outputs) > 16 {
				return false
			}
			files := ProgramFiles{Inputs: p.Inputs, Outputs: action.Outputs}
			if !files.validNames() {
				return false
			}
			for _, output := range action.Outputs {
				lower := strings.ToLower(output)
				if previous, ok := outputs[lower]; ok && previous != output {
					return false
				}
				outputs[lower] = output
			}
		}
		return len(outputs) <= 16
	}
	return false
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
