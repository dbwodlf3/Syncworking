package taskmcp

import "testing"

func TestContinuesQuietly(t *testing.T) {
	for agent, want := range map[string]bool{
		"claude-code_2-1-163_harness": true, "claude-code_2-1-354_agent": true, "claude-code_2-2-0": true, "claude-code_3-0-0_harness": true,
		"claude-code_2-1-162_harness": false, "claude-code_1-9-900": false, "claude-code_2-1": false, "claude-code": false, "codex_9-9-9": false, "": false,
	} {
		if continuesQuietly(agent) != want {
			t.Errorf("%q: %v", agent, !want)
		}
	}
}
