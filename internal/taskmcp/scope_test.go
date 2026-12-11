package taskmcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestScopeWithOlderFolderAPI(t *testing.T) {
	projectID := strings.Repeat("a", 32)
	folderID := projectID + "-01"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /workspace", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"project_id": projectID, "folder_id": folderID})
	})
	mux.HandleFunc("POST /projects/"+projectID+"/folders/"+folderID+"/tasks/check_work_scope", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Paths []string }
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&in); err != nil || !slices.Equal(in.Paths, []string{"notes.md"}) {
			t.Error("unexpected arguments for the older API", in, err)
		}
		w.Write([]byte(`{"overlaps":[]}`))
	})
	api := httptest.NewServer(mux)
	defer api.Close()
	conn := connection{client: api.Client(), base: api.URL, workspace: t.TempDir()}
	ctx := t.Context()
	if err := conn.bind(ctx); err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	server, err := conn.server("test", nil).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	list, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(list.Tools, func(tool *mcp.Tool) bool { return tool.Name == "compare_workspace_conflict" }) ||
		strings.Contains(client.InitializeResult().Instructions, "compare_workspace_conflict") {
		t.Fatal("offered conflict comparison for a version that cannot serve it")
	}
	result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "check_work_scope", Arguments: map[string]any{"paths": []string{"notes.md"}}})
	if err != nil || result.IsError {
		t.Fatal("existing scope check failed", result, err)
	}
}
