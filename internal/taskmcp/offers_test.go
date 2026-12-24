package taskmcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestOffersLastWhileTheClientIsConnected(t *testing.T) {
	received := make(chan handoff.Advertise, 8)
	routes := http.NewServeMux()
	routes.HandleFunc("POST "+testFolder+"/handoffs/advertise_worker", func(w http.ResponseWriter, r *http.Request) {
		var in handoff.Advertise
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		received <- in
		json.NewEncoder(w).Encode(handoff.Worker{ID: in.WorkerKey, Available: in.Available, Tags: []string{}})
	})
	state := t.TempDir()
	startApp(t, state, routes)
	c := testConnection(t, state, agentapi.TaskTokenFile)
	st, ct := mcp.NewInMemoryTransports()
	server, ended := c.server("test", nil), make(chan error, 1)
	go func() { ended <- c.serve(t.Context(), server, st) }()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	advertise := func(key string, available bool) handoff.Advertise {
		t.Helper()
		in := handoff.Advertise{WorkerKey: strings.Repeat(key, 32), Agent: "Worker", Capabilities: "GPU " + key, Available: available, Tags: []string{"gpu"}}
		result, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: handoff.AdvertiseWorkerTool, Arguments: in})
		if err != nil || result.IsError {
			t.Fatal(result, err)
		}
		<-received
		return in
	}
	waiting := advertise("a", true)
	advertise("b", true)
	advertise("b", false)
	c.repeatOffers(t.Context(), true)
	if renewed := <-received; renewed.WorkerKey != waiting.WorkerKey || renewed.Capabilities != waiting.Capabilities || !renewed.Available || len(renewed.Tags) != 1 {
		t.Fatalf("renewed %+v", renewed)
	}
	client.Close()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if last := <-received; last.WorkerKey != waiting.WorkerKey || last.Available || len(received) != 0 {
		t.Fatalf("the closed connection left %+v and %d more offers", last, len(received))
	}
}
