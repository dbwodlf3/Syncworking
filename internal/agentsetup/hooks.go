package agentsetup

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
)

type hookEvent struct{ name, matcher string }

var events = []hookEvent{
	{"UserPromptSubmit", ""},
	{"PreToolUse", toolMatcher(agentapi.EditTools)},
	{"PostToolUse", toolMatcher(agentapi.ReportTools)},
	{"Stop", ""},
}

// Earlier releases wrote this list, which lacks Claude Code's PowerShell tool.
const oldEditMatcher = "^(Bash|exec_command|apply_patch|Edit|Write|MultiEdit|NotebookEdit)$"

func toolMatcher(tools []string) string {
	return "^(" + strings.Join(tools, "|") + ")$"
}

const hookMessage = "Syncworking task reporting"

type hookHandler struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	Message string   `json:"statusMessage"`
}

type hookGroup struct {
	Matcher string        `json:"matcher,omitempty"`
	Hooks   []hookHandler `json:"hooks"`
}

func (ep Endpoint) hook(client string) (hookHandler, error) {
	h := hookHandler{Type: "command", Command: ep.Program, Args: ep.hookArgs(client), Message: hookMessage}
	if client == "claude" {
		return h, nil
	}
	var err error
	h.Command, err = hookCommand(append([]string{ep.Program}, h.Args...))
	h.Args = nil
	return h, err
}

func (ep Endpoint) hookArgs(client string) []string {
	return ep.args("-folder-id", ep.FolderID, "-task-hook", client)
}

// reportingHook is a hook in a settings file that runs this app's task reports.
type reportingHook struct {
	group, handler node
	command        string
	args           []string
	places         []place // From the handler outwards, for its removal.
}

func (h reportingHook) runs(want hookHandler) bool {
	return h.command == want.Command && slices.Equal(h.args, want.Args)
}

// wroteHook reports whether the setup itself wrote a hook, maybe in an earlier
// release.
func (ep Endpoint) wroteHook(h reportingHook, client string) bool {
	want, err := ep.hook(client)
	if err == nil && h.runs(want) {
		return true
	}
	return client == "codex" && h.args == nil && h.command == earlierHookCommand(append([]string{ep.Program}, ep.hookArgs(client)...))
}

func (h reportingHook) launch() (string, []string) {
	if h.args != nil {
		return h.command, h.args
	}
	words := commandWords(h.command)
	if len(words) == 0 {
		return "", nil
	}
	return words[0], words[1:]
}

// commandWords splits a hook command that a shell runs into its plain words.
func commandWords(command string) []string {
	var words []string
	var quote rune
	inWord := false
	for _, r := range command {
		switch {
		case quote != 0 && r == quote:
			quote = 0
			continue
		case quote == 0 && unicode.IsSpace(r):
			inWord = false
			continue
		}
		if !inWord {
			words = append(words, "")
			inWord = true
		}
		if quote == 0 && (r == '"' || r == '\'') {
			quote = r
			continue
		}
		words[len(words)-1] += string(r)
	}
	if len(words) > 0 && words[0] == "&" { // PowerShell's call operator.
		words = words[1:]
	}
	return words
}

func (f *jsonFile) reportingHooks(event string) ([]reportingHook, error) {
	h := f.root.index("hooks")
	if h < 0 {
		return nil, nil
	}
	hooks := f.root.entries[h]
	if hooks.kind != '{' {
		return nil, ErrConflict
	}
	e := hooks.index(event)
	if e < 0 {
		return nil, nil
	}
	rows := hooks.entries[e]
	if rows.kind != '[' {
		return nil, ErrConflict
	}
	var result []reportingHook
	for g, group := range rows.entries {
		i := group.index("hooks")
		if i < 0 || group.entries[i].kind != '[' {
			return nil, ErrConflict
		}
		handlers := group.entries[i]
		for j, handler := range handlers.entries {
			var fields map[string]any
			if err := f.decode(handler, &fields); err != nil {
				return nil, ErrConflict
			}
			hook := reportingHook{group: group, handler: handler, places: []place{{handlers, j}, {rows, g}, {hooks, e}, {f.root, h}}}
			hook.command, _ = fields["command"].(string)
			if args, ok := fields["args"].([]any); ok {
				hook.args = []string{}
				for _, arg := range args {
					text, _ := arg.(string)
					hook.args = append(hook.args, text)
				}
			}
			line := strings.Join(append([]string{hook.command}, hook.args...), " ")
			if fields["statusMessage"] == hookMessage || strings.Contains(line, "-task-hook") {
				result = append(result, hook)
			}
		}
	}
	return result, nil
}

func (f *jsonFile) disabled(client string) bool {
	var doc map[string]any
	_ = f.decode(f.root, &doc)
	if off, _ := doc["disableAllHooks"].(bool); off {
		return true
	}
	servers, _ := doc["disabledMcpServers"].([]any)
	return client == "claude" && slices.Contains(servers, any("syncworking"))
}

// hooksFile gives hooks from another settings source the form of a file.
func hooksFile(hooks map[string]any) (*jsonFile, error) {
	if hooks == nil {
		hooks = map[string]any{}
	}
	data, err := json.Marshal(map[string]any{"hooks": hooks})
	if err != nil {
		return nil, ErrConflict
	}
	return openJSON(data)
}

// reportsTasks tells whether hooks that a person wrote elsewhere run this app.
func reportsTasks(hooks map[string]any) bool {
	file, err := hooksFile(hooks)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(events, func(event hookEvent) bool {
		found, err := file.reportingHooks(event.name)
		return err != nil || len(found) > 0
	})
}

// mergedHooks adds the hooks that are missing and renews those of an earlier
// setup. Hooks from the client's other settings source count as present.
func mergedHooks(data []byte, other map[string]any, ep, previous Endpoint, client string) ([]byte, error) {
	file, err := openJSON(data)
	if err != nil {
		return nil, err
	}
	if file.disabled(client) {
		return nil, errDisabled
	}
	want, err := ep.hook(client)
	if err != nil {
		return nil, err
	}
	shared, err := hooksFile(other)
	if err != nil {
		return nil, err
	}
	changed := false
	for _, event := range events {
		found, err := file.reportingHooks(event.name)
		if err != nil {
			return nil, err
		}
		elsewhere, err := shared.reportingHooks(event.name)
		all := append(found, elsewhere...)
		if err != nil || len(all) > 1 {
			return nil, ErrConflict
		}
		if len(all) == 0 {
			if err := file.addHook(event, want); err != nil {
				return nil, err
			}
			changed = true
			continue
		}
		var edits []edit
		command, args := all[0].launch()
		switch {
		case all[0].runs(want):
			edits = file.renewMatcher(event, found, client)
		case len(found) == 1 && (ep.wroteHook(found[0], client) || previous.wroteHook(found[0], client)):
			edits = append(file.renewMatcher(event, found, client), file.renewCommand(found[0], want)...)
		case !ep.launches(command, args, client):
			return nil, ErrConflict
		}
		if len(edits) > 0 {
			if err := file.apply(edits...); err != nil {
				return nil, err
			}
			changed = true
		}
	}
	if !changed {
		return data, nil
	}
	return file.bytes(), nil
}

func (f *jsonFile) addHook(event hookEvent, handler hookHandler) error {
	if f.root.index("hooks") < 0 {
		if err := f.apply(f.insert(f.root, "hooks", struct{}{})); err != nil {
			return err
		}
	}
	hooks := f.root.entries[f.root.index("hooks")]
	group := hookGroup{event.matcher, []hookHandler{handler}}
	if e := hooks.index(event.name); e >= 0 {
		return f.apply(f.insert(hooks.entries[e], "", group))
	}
	return f.apply(f.insert(hooks, event.name, []hookGroup{group}))
}

func (f *jsonFile) renewCommand(hook reportingHook, want hookHandler) []edit {
	edits := []edit{f.replace(hook.handler.entries[hook.handler.index("command")], want.Command)}
	if i := hook.handler.index("args"); i >= 0 {
		edits = append(edits, f.replace(hook.handler.entries[i], want.Args))
	}
	return edits
}

// renewMatcher leaves a group with other hooks alone, because the matcher also
// decides when those run. Codex has none of the added tools and asks for a new
// review of every hook that changes.
func (f *jsonFile) renewMatcher(event hookEvent, found []reportingHook, client string) []edit {
	if client != "claude" || event.name != "PreToolUse" || len(found) != 1 || len(found[0].places[0].in.entries) != 1 {
		return nil
	}
	i := found[0].group.index("matcher")
	if i < 0 {
		return nil
	}
	var matcher string
	if f.decode(found[0].group.entries[i], &matcher) != nil || matcher != oldEditMatcher {
		return nil
	}
	return []edit{f.replace(found[0].group.entries[i], event.matcher)}
}

// withoutHooks removes the hooks that the setup wrote. It also reports whether
// hooks remain that a person wrote or changed.
func withoutHooks(data []byte, ep Endpoint, client string) ([]byte, bool) {
	file, err := openJSON(data)
	if err != nil {
		return data, true
	}
	changed, kept := false, false
	for _, event := range events {
		for {
			found, err := file.reportingHooks(event.name)
			i := slices.IndexFunc(found, func(h reportingHook) bool { return ep.wroteHook(h, client) })
			if i < 0 {
				kept = kept || err != nil || len(found) > 0
				break
			}
			places := found[i].places
			if err := file.apply(file.remove(places[0], places[1:]...)); err != nil {
				return data, true
			}
			changed = true
		}
	}
	if !changed {
		return data, kept
	}
	if len(file.root.entries) == 0 {
		return nil, kept
	}
	return file.bytes(), kept
}
