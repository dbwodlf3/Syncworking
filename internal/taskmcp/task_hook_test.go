package taskmcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
)

func TestReadOnlyToolInputs(t *testing.T) {
	for _, tc := range []struct {
		tool, input string
		edit        bool
	}{
		{"exec_command", `{"cmd":"git status --short"}`, false},
		{"exec_command", `{"command":"rg --files"}`, false},
		{"PowerShell", `{"command":"Get-Content notes.txt"}`, false},
		{"exec_command", `{"cmd":"npm run build"}`, true},
		{"exec_command", `{"cmd":"npm test","command":"pwd"}`, true},
		{"Edit", `{"command":"pwd","file_path":"notes.txt"}`, true},
	} {
		event := hookEvent{Name: "PreToolUse", Tool: tc.tool, Input: json.RawMessage(tc.input)}
		if event.applies() != tc.edit {
			t.Errorf("%s %s: expected edit = %v", tc.tool, tc.input, tc.edit)
		}
	}
}

// The hint leads to a tool that only a connection with a fixed folder offers.
func TestPromptHookNamesAShortage(t *testing.T) {
	const hint = "This PC is short of memory now."
	state, routes := t.TempDir(), http.NewServeMux()
	routes.HandleFunc("GET "+testFolder+"/inbox", func(w http.ResponseWriter, r *http.Request) {
		inbox := agentapi.WorkInbox{}
		if r.URL.Query().Get("resources") == "true" {
			inbox.ResourceHint = hint
		}
		json.NewEncoder(w).Encode(inbox)
	})
	startApp(t, state, routes)
	for _, fixed := range []string{testProject + "-01", ""} {
		c := testConnection(t, state, agentapi.TaskTokenFile)
		c.expectedFolder, c.clientName = fixed, "claude"
		event, err := json.Marshal(map[string]string{"hook_event_name": "UserPromptSubmit", "session_id": "session", "cwd": t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = c.taskHook(t.Context(), bytes.NewReader(event), &out)
		if err != nil || !strings.Contains(out.String(), "start_task") || strings.Contains(out.String(), hint) != (fixed != "") {
			t.Errorf("fixed folder %q: %v, %s", fixed, err, &out)
		}
	}
}
