package agentsetup

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
)

type hookEvent struct{ name, matcher string }

var events = []hookEvent{
	{"UserPromptSubmit", ""},
	{"PreToolUse", "^(Bash|exec_command|apply_patch|Edit|Write|MultiEdit|NotebookEdit)$"},
	{"PostToolUse", "^mcp__syncworking__(start_task|update_task|complete_task)$"},
	{"Stop", ""},
}

func (ep Endpoint) handler(client string) (map[string]any, error) {
	args := append(ep.args(), "-folder-id", ep.FolderID, "-task-hook", client)
	h := map[string]any{"type": "command", "command": ep.Program, "statusMessage": "Syncworking task reporting"}
	if client == "claude" {
		h["args"] = args
		return h, nil
	}
	cmd, err := hookCommand(append([]string{ep.Program}, args...))
	h["command"] = cmd
	return h, err
}

func asJSON(v any) any {
	var out any
	b, _ := json.Marshal(v)
	_ = json.Unmarshal(b, &out)
	return out
}

func mergedHooks(data []byte, inline map[string]any, want, old map[string]any, client string) ([]byte, error) {
	want = asJSON(want).(map[string]any)
	if old != nil {
		old = asJSON(old).(map[string]any)
	}
	doc := map[string]any{}
	if len(data) > 0 {
		if !json.Valid(data) {
			return nil, ErrConflict
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&doc); err != nil || doc == nil {
			return nil, ErrConflict
		}
	}
	if disabled, _ := doc["disableAllHooks"].(bool); disabled {
		return nil, errDisabled
	}
	if disabled, _ := doc["disabledMcpServers"].([]any); client == "claude" {
		for _, name := range disabled {
			if name == "syncworking" {
				return nil, errDisabled
			}
		}
	}
	hooks, ok := doc["hooks"].(map[string]any)
	if !ok {
		if _, has := doc["hooks"]; has {
			return nil, ErrConflict
		}
		hooks = map[string]any{}
		doc["hooks"] = hooks
	}
	changed := false
	for _, event := range events {
		matches, err := mergeEvent(hooks, event, want, old, client, true)
		if err != nil {
			return nil, err
		}
		other, err := mergeEvent(inline, event, want, nil, client, false)
		if err != nil || (matches.found && other.found) {
			return nil, ErrConflict
		}
		if matches.found || other.found {
			changed = changed || matches.changed
			continue
		}
		row := map[string]any{"hooks": []any{want}}
		if event.matcher != "" {
			row["matcher"] = event.matcher
		}
		rows, _ := hooks[event.name].([]any)
		hooks[event.name] = append(rows, row)
		changed = true
	}
	if !changed {
		return data, nil
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	return append(out, '\n'), err
}

type match struct{ found, changed bool }

func mergeEvent(doc map[string]any, event hookEvent, want, old map[string]any, client string, editable bool) (match, error) {
	var result match
	value, ok := doc[event.name]
	if !ok {
		return result, nil
	}
	rows, ok := value.([]any)
	if !ok {
		return result, ErrConflict
	}
	for _, row := range rows {
		group, ok := row.(map[string]any)
		if !ok {
			return result, ErrConflict
		}
		handlers, ok := group["hooks"].([]any)
		if !ok {
			return result, ErrConflict
		}
		for i, raw := range handlers {
			h, ok := raw.(map[string]any)
			if !ok {
				return result, ErrConflict
			}
			cmd, _ := h["command"].(string)
			ours := reflect.DeepEqual(h, want)
			prior := old != nil && reflect.DeepEqual(h, old)
			manual := strings.EqualFold(strings.TrimSpace(cmd), "Syncworking mcp -task-hook "+client) && h["type"] == "command"
			if !ours && !prior && !manual {
				if h["statusMessage"] == "Syncworking task reporting" || strings.Contains(cmd, "-task-hook "+client) {
					return result, ErrConflict
				}
				continue
			}
			matcher, _ := group["matcher"].(string)
			if result.found || matcher != event.matcher {
				return result, ErrConflict
			}
			result.found = true
			if !ours && prior {
				if !editable {
					return result, ErrConflict
				}
				handlers[i] = want
				result.changed = true
			}
		}
	}
	return result, nil
}
