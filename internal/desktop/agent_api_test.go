package desktop

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestAgentAPIServesConflictListAndDiff(t *testing.T) {
	config, root := t.TempDir(), t.TempDir()
	original := filepath.Join(root, "notes.txt")
	copyPath := filepath.Join(root, "notes.sync-conflict-20261204-101000-AAAAAAA.txt")
	for path, text := range map[string]string{original: "원본\n", copyPath: "사본\n"} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	d := &Desktop{library: t.TempDir()}
	project, err := projects.New("Notes", []string{root})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.registry().Save(projects.Entry{ID: project.ID, Role: "host", Project: project}); err != nil {
		t.Fatal(err)
	}
	server, err := startAgentAPI(d, config, "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	if !strings.HasPrefix(server.Addr, "127.0.0.1:") {
		t.Fatalf("unexpected listener address: %s", server.Addr)
	}
	token, err := agentapi.ReadToken(config, agentapi.TaskTokenFile)
	if err != nil || len(token) != 64 {
		t.Fatal("agent API token was not available", err)
	}
	tlsConfig, err := agentapi.ClientTLS(config)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig}}
	defer client.CloseIdleConnections()
	request := func(method, path, key string, payload any, status int) []byte {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(method, "https://"+server.Addr+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status {
			t.Fatalf("%s %s: status %d, body %q, error %v", method, path, res.StatusCode, data, err)
		}
		return data
	}
	const projectsPath = "/api/v1/projects"
	conflictPath := projectsPath + "/" + project.ID + "/conflicts"
	request("GET", projectsPath, "invalid", nil, 401)
	var list struct{ Projects []agentProject }
	if err := json.Unmarshal(request("GET", projectsPath, token, nil, 200), &list); err != nil ||
		len(list.Projects) != 1 || list.Projects[0].ID != project.ID {
		t.Fatalf("unexpected projects: %+v, %v", list, err)
	}
	request("GET", conflictPath, token, nil, 503)
	d.scanFileConflicts()
	var conflicts struct{ Conflicts []agentConflict }
	if err := json.Unmarshal(request("GET", conflictPath, token, nil, 200), &conflicts); err != nil ||
		len(conflicts.Conflicts) != 1 || conflicts.Conflicts[0].Original != original ||
		len(conflicts.Conflicts[0].Copies) != 1 || conflicts.Conflicts[0].Copies[0] != copyPath {
		t.Fatalf("unexpected conflicts: %+v, %v", conflicts, err)
	}
	comparePath := conflictPath + "/compare"
	request("POST", comparePath, token, map[string]string{"original": original}, 400)
	request("POST", comparePath, token, map[string]string{"original": original, "copy": original}, 404)
	var result struct {
		Mode  string
		Hunks [][]agentapi.DiffLine
	}
	payload := map[string]string{"original": original, "copy": copyPath}
	if err := json.Unmarshal(request("POST", comparePath, token, payload, 200), &result); err != nil ||
		result.Mode != "diff" || len(result.Hunks) != 1 || len(result.Hunks[0]) < 2 ||
		result.Hunks[0][0] != (agentapi.DiffLine{OriginalLine: 1, Kind: "original", Text: "원본"}) ||
		result.Hunks[0][1] != (agentapi.DiffLine{CopyLine: 1, Kind: "copy", Text: "사본"}) {
		t.Fatalf("unexpected diff: %+v, %v", result, err)
	}
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	request("POST", comparePath, token, payload, 404)
}
