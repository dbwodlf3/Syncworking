package handoff

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectedProfileNamesItsMistake(t *testing.T) {
	folder := strings.Repeat("a", 32) + "-01"
	share := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(share, "tool.exe")
	if err := os.WriteFile(shared, nil, 0700); err != nil {
		t.Fatal(err)
	}
	profile := func(name, executable string, args ...string) string {
		data, err := json.Marshal(map[string]any{"name": name, "description": "Convert", "executable": executable, "args": args, "inputs": []string{}, "outputs": []string{"result.txt"}})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	valid := profile("convert", exe)
	for name, tc := range map[string]struct {
		file, code, profile, key, value string
		offered                         int
		unknown                         bool // The settings as a whole cannot be read.
	}{
		"byte order mark":        {file: "\xef\xbb\xbf[" + valid + "]", offered: 1},
		"nothing to offer":       {file: "[]"},
		"missing comma":          {file: "[\n" + valid + "\n" + valid + "\n]", code: "profile.json", key: "line", value: "3", unknown: true},
		"single backslashes":     {file: "[\n{\"name\": \"convert\",\n\"executable\": \"C:\\Tools\\convert.exe\"}]", code: "profile.json", key: "line", value: "3", unknown: true},
		"unknown setting":        {file: `[{"name": "convert", "program": "tool"}]`, code: "profile.json", key: "detail", value: `unknown field "program"`, unknown: true},
		"half saved":             {file: "[" + valid, code: "profile.json", unknown: true},
		"one of two":             {file: "[" + valid + "," + profile("broken", filepath.Join(share, "missing.exe")) + "]", code: "profile.executable-missing", profile: "broken", offered: 1},
		"same name":              {file: "[" + valid + "," + valid + "]", code: "profile.duplicate", profile: "convert", offered: 1},
		"invalid name":           {file: "[" + profile("Not A Name", exe) + "]", code: "profile.field", profile: "#1", key: "field", value: "name"},
		"program in the share":   {file: "[" + profile("convert", shared) + "]", code: "profile.executable-shared", profile: "convert"},
		"script in the share":    {file: "[" + profile("convert", exe, "-u", filepath.Join(share, "convert.py")) + "]", code: "profile.argument-shared", profile: "convert", key: "argument", value: filepath.Join(share, "convert.py")},
		"option with that value": {file: "[" + profile("convert", exe, "--config="+filepath.Join(share, "new", "settings.ini")) + "]", code: "profile.argument-shared", profile: "convert"},
		"option joined to it":    {file: "[" + profile("convert", exe, "-file:"+filepath.Join(share, "convert.ps1")) + "]", code: "profile.argument-shared", profile: "convert"},
		"option of one letter":   {file: "[" + profile("convert", exe, "-o"+share) + "]", code: "profile.argument-shared", profile: "convert"},
		"line of script":         {file: "[" + profile("convert", exe, "-Command", "& '"+filepath.Join(share, "convert.ps1")+"' -Fast") + "]", code: "profile.argument-shared", profile: "convert"},
		"folder of a script":     {file: "[" + profile("convert", exe, "-Command", "cd "+share+"; ./convert.ps1") + "]", code: "profile.argument-shared", profile: "convert"},
		"folder of a command":    {file: "[" + profile("convert", exe, "/c", "cd "+share+" && convert.bat") + "]", code: "profile.argument-shared", profile: "convert"},
		"folder of a batch line": {file: "[" + profile("convert", exe, "/c", "cd", "/d", share+"&&convert.bat") + "]", code: "profile.argument-shared", profile: "convert"},
		"folder of a container":  {file: "[" + profile("convert", exe, "-v", share+":/work") + "]", code: "profile.argument-shared", profile: "convert"},
		"end of another name":    {file: "[" + profile("convert", exe, "-v", "cache"+filepath.ToSlash(share)) + "]", offered: 1},
		"similar name":           {file: "[" + profile("convert", exe, "-file:"+filepath.Join(share+"-tools", "convert.ps1"), "-in:"+share+" archive", "& '"+share+" (2)/convert.ps1' -Fast", share+"'s tools/convert.ps1") + "]", offered: 1},
		"path outside the share": {file: "[" + profile("convert", exe, "--config="+filepath.Join(t.TempDir(), "settings.ini"), "input.txt", "-v") + "]", offered: 1},
	} {
		t.Run(name, func(t *testing.T) {
			state := t.TempDir()
			file := writeProgramConfig(t, state, folder, nil)
			if err := os.WriteFile(file, []byte(tc.file), 0600); err != nil {
				t.Fatal(err)
			}
			services, problems, err := LoadPrograms(state, folder, []string{share})
			if len(services) != tc.offered || (err != nil) != tc.unknown || (len(problems) == 0) != (tc.code == "") {
				t.Fatal(services, problems, err)
			}
			if tc.code == "" {
				return
			}
			p := problems[0]
			if len(problems) != 1 || p.Code != tc.code || p.File != folder+".local.json" || p.Profile != tc.profile || p.Message == "" || (tc.key != "" && p.Params[tc.key] != tc.value) {
				t.Fatalf("%+v", problems)
			}
		})
	}
}

// The identity of a profile names the worker that queued requests were sent
// to, also across updates of Syncworking.
func TestProfileIdentityStaysTheSameAcrossVersions(t *testing.T) {
	for want, p := range map[string]Program{
		`{"inputs":["input.txt"],"outputs":["result.txt"],"name":"convert","description":"Convert","executable":"tool","args":["-x"],"timeout_seconds":3600}`: {
			Name: "convert", Description: "Convert", Executable: "tool", Args: []string{"-x"}, TimeoutSeconds: 3600,
			ProgramFiles: ProgramFiles{Inputs: []string{"input.txt"}, Outputs: []string{"result.txt"}}},
		`{"inputs":null,"outputs":null,"name":"scene","description":"Edit","executable":"tool","args":null,"tags":["gpu"],"timeout_seconds":60,"adapter":"blender","device":"CPU"}`: {
			Name: "scene", Description: "Edit", Executable: "tool", Tags: []string{"gpu"}, TimeoutSeconds: 60, Adapter: "blender", Device: "CPU"},
	} {
		if got, err := json.Marshal(p); err != nil || string(got) != want {
			t.Errorf("the settings are identified by %s: %v", got, err)
		}
	}
}

func TestStagingInsideAShareIsNamed(t *testing.T) {
	state, folder := t.TempDir(), strings.Repeat("a", 32)+"-01"
	services, problems, err := LoadPrograms(state, folder, []string{state})
	if err != nil || len(services) != 0 || len(problems) != 1 || problems[0].Code != "profile.staging" {
		t.Fatal(services, problems, err)
	}
	if _, err := os.Stat(filepath.Join(state, "compute")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created a private directory in a shared folder", err)
	}
}
