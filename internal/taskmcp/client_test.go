package taskmcp

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	testProject = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testFolder  = "/projects/" + testProject + "/folders/" + testProject + "-01"
)

// startApp serves the routes with the credentials of one state directory, as a
// running instance does. The folder lookup allows every peer tool.
func startApp(t *testing.T, state string, routes *http.ServeMux) *httptest.Server {
	t.Helper()
	config, err := agentapi.ServerTLS(state)
	if err != nil {
		t.Fatal(err)
	}
	tokens := map[string]string{}
	for _, name := range []string{agentapi.TaskTokenFile, agentapi.ManagementTokenFile} {
		if tokens[name], err = agentapi.LoadOrCreateToken(state, name); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewUnstartedServer(http.StripPrefix("/api/v1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		managing := token == tokens[agentapi.ManagementTokenFile]
		if (!managing && token != tokens[agentapi.TaskTokenFile]) || (!managing && strings.Contains(r.URL.Path, "/ssh/")) || (r.URL.Query().Get("workspace") == "" && r.URL.Path != "/window/show") {
			t.Error("request without its credential or workspace", r.URL.Path)
		}
		if r.URL.Path == "/workspace" {
			json.NewEncoder(w).Encode(map[string]any{"project_id": testProject, "folder_id": testProject + "-01", "folder_peer_ssh": true, "folder_peer_run": true})
			return
		}
		routes.ServeHTTP(w, r)
	})))
	server.TLS = config
	server.StartTLS()
	t.Cleanup(server.Close)
	if err := agentapi.SavePort(state, server.Listener.Addr().(*net.TCPAddr).Port); err != nil {
		t.Fatal(err)
	}
	return server
}

// Claude Code cuts the instructions of a server after 2 KB.
func TestFolderInstructionsAreRead(t *testing.T) {
	c := &connection{expectedFolder: testFolder}
	folder := &folderBinding{PeerDesktop: true, PeerSSH: true, PeerSecret: true}
	for _, folder.PeerRun = range []bool{false, true} {
		text := c.folderInstructions(folder)
		for _, rule := range []string{".stignore", "/build", "/outputs/checks", "/outputs/qa", "check_sync", "scan_stats", "handoffs/"} {
			if !strings.Contains(text, rule) {
				t.Errorf("missing folder guidance for %s", rule)
			}
		}
		if len(text) > 2048 || !strings.Contains(text, "send_peer_secret") || strings.Contains(text, "run_on_peer") != folder.PeerRun {
			t.Error(len(text), text)
		}
	}
}

func testConnection(t *testing.T, state, tokenFile string) *connection {
	t.Helper()
	api, err := newLocalAPI(state, "", tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.close)
	return &connection{api: api, workspace: t.TempDir(), clientName: "codex"}
}

func TestConnectionFollowsTheApp(t *testing.T) {
	ctx, state := t.Context(), t.TempDir()
	c := testConnection(t, state, agentapi.TaskTokenFile)
	c.expectedFolder = testProject + "-01"
	changes := make(chan struct{}, 8)
	st, ct := mcp.NewInMemoryTransports()
	server, err := c.server("test", nil).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	tools := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(_ context.Context, _ *mcp.ToolListChangedRequest) { changes <- struct{}{} },
	})
	subscribed := make(chan struct{}, 8)
	tools.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
			if method == "notifications/subscriptions/acknowledged" {
				subscribed <- struct{}{}
			}
			return next(ctx, method, request)
		}
	})
	client, err := tools.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	await := func(event <-chan struct{}, missing string) {
		t.Helper()
		select {
		case <-event:
		case <-time.After(time.Minute):
			t.Fatal(missing)
		}
	}
	await(subscribed, "the client does not follow the tools")
	has := func(name string) bool {
		t.Helper()
		list, err := client.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(list.Tools, func(tool *mcp.Tool) bool { return tool.Name == name })
	}
	call := func(name string) (string, bool) {
		t.Helper()
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		return result.Content[0].(*mcp.TextContent).Text, !result.IsError
	}
	if !has("start_task") || has("request_peer_ssh") {
		t.Fatal("unexpected tools while the app is closed")
	}
	if text, ok := call("list_tasks"); ok || !strings.Contains(text, "not running") {
		t.Fatal("closed app:", text)
	}
	routes := http.NewServeMux()
	routes.HandleFunc("GET "+testFolder+"/tasks", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"tasks":[]}`))
	})
	app := startApp(t, state, routes)
	if text, ok := call("list_tasks"); !ok {
		t.Fatal("the app started later:", text)
	}
	await(changes, "the client was not told about the tools of the running app")
	if !has("request_peer_ssh") {
		t.Fatal("missing the tools of the running app")
	}
	// The next instance uses another port and a renewed certificate.
	app.Close()
	if err := os.Remove(filepath.Join(state, "agent-api-identity.pem")); err != nil {
		t.Fatal(err)
	}
	startApp(t, state, routes)
	if text, ok := call("list_tasks"); !ok {
		t.Fatal("the app restarted:", text)
	}
}
