package agentworker

import (
	"bufio"
	"context"
	"encoding/json"
	"os/exec"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/process"
)

// Ask the installed Codex client over its local stdio transport. No model turn,
// conversation, user text, account IDs, prices or reset-credit details are
// needed. Older clients and unsupported login types give an unknown reading.
func (c SessionClient) Headroom(ctx context.Context, dir string) handoff.ProviderHeadroom {
	if c.Name != "codex" {
		return handoff.ProviderHeadroom{}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Path, "app-server", "--listen", "stdio://", "-c", "mcp_servers={}", "--disable", "apps", "--disable", "plugins")
	cmd.Dir, cmd.Env = dir, c.environment()
	process.HideWindow(cmd)
	input, err := cmd.StdinPipe()
	if err != nil {
		return handoff.ProviderHeadroom{}
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return handoff.ProviderHeadroom{}
	}
	defer output.Close()
	wait, err := process.StartOwned(cmd)
	if err != nil {
		return handoff.ProviderHeadroom{}
	}
	defer func() { input.Close(); cancel(); _ = wait() }()
	scanner := bufio.NewScanner(output)
	scanner.Buffer(make([]byte, 8192), 512<<10)
	read := func(id int) json.RawMessage {
		for scanner.Scan() {
			var response struct {
				ID     int             `json:"id"`
				Result json.RawMessage `json:"result"`
			}
			if json.Unmarshal(scanner.Bytes(), &response) == nil && response.ID == id {
				return response.Result
			}
		}
		return nil
	}
	enc := json.NewEncoder(input)
	if enc.Encode(map[string]any{"method": "initialize", "id": 1, "params": map[string]any{"clientInfo": map[string]string{"name": "syncworking", "title": "Syncworking", "version": "1"}}}) != nil || len(read(1)) == 0 {
		return handoff.ProviderHeadroom{}
	}
	if enc.Encode(map[string]string{"method": "initialized"}) != nil || enc.Encode(map[string]any{"method": "account/rateLimits/read", "id": 2, "params": map[string]bool{"excludeResetCreditDetails": true}}) != nil {
		return handoff.ProviderHeadroom{}
	}
	return codexHeadroom(read(2))
}

func codexHeadroom(raw []byte) handoff.ProviderHeadroom {
	type window struct {
		Used *int `json:"usedPercent"`
	}
	var response struct {
		Allowed *bool `json:"ordinaryUsageAllowed"`
		Limits  struct {
			Primary   *window `json:"primary"`
			Secondary *window `json:"secondary"`
			Reached   string  `json:"rateLimitReachedType"`
			Stopped   bool    `json:"spendControlReached"`
		} `json:"rateLimits"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return handoff.ProviderHeadroom{}
	}
	r := handoff.ProviderHeadroom{Blocked: response.Allowed != nil && !*response.Allowed || response.Limits.Reached != "" || response.Limits.Stopped}
	for _, w := range []*window{response.Limits.Primary, response.Limits.Secondary} {
		if w == nil || w.Used == nil || *w.Used < 0 || *w.Used > 100 {
			continue
		}
		left := 100 - *w.Used
		if !r.Known || left < r.RemainingPercent {
			r.RemainingPercent = left
		}
		r.Known = true
	}
	// Never automatically spend extra credits once an included window is full.
	if r.Known && r.RemainingPercent == 0 {
		r.Blocked = true
	}
	if r.Known || r.Blocked {
		r.CheckedAt = time.Now().UTC()
	}
	return r
}
