package taskmcp

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
)

func TestPeerWaitBoundsBeforeDurationConversion(t *testing.T) {
	state, routes := t.TempDir(), http.NewServeMux()
	routes.HandleFunc("POST "+testFolder+"/run/get_peer_run", func(w http.ResponseWriter, r *http.Request) {
		var in agentapi.GetPeerRun
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.WaitSeconds == nil {
			t.Error("missing wait time", err)
			http.Error(w, "missing wait time", http.StatusBadRequest)
			return
		}
		// Echo the first wait. An approval question returns at once.
		json.NewEncoder(w).Encode(agentapi.PeerRun{Status: agentapi.RunNeedsApproval, Seconds: float64(*in.WaitSeconds)})
	})
	startApp(t, state, routes)
	c := testConnection(t, state, agentapi.TaskTokenFile)
	for _, tc := range []struct {
		client string
		wait   *int
		want   int // Negative for an invalid request.
	}{
		{"codex", nil, 45}, {"codex", new(0), 0}, {"codex", new(50), 50},
		{"codex", new(51), -1}, {"claude", new(1500), 50}, {"claude", new(1501), -1},
		{"claude", new(-1), -1}, {"codex", new(math.MinInt), -1}, // Can wrap to zero in nanoseconds.
	} {
		c.clientName = tc.client
		_, run, err := c.getPeerRun(t.Context(), nil, agentapi.GetPeerRun{RunID: "job", WaitSeconds: tc.wait})
		if tc.want < 0 {
			if err == nil || !strings.Contains(err.Error(), "wait_seconds") {
				t.Errorf("%s accepted wait %d or returned the wrong error: %v", tc.client, *tc.wait, err)
			}
		} else if err != nil || run.Status != agentapi.RunNeedsApproval || run.Seconds != float64(tc.want) {
			t.Errorf("%s expected a %ds wait, got %+v, %v", tc.client, tc.want, run, err)
		}
	}
}
