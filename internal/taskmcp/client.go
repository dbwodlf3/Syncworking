package taskmcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type connection struct {
	client              *http.Client
	base                string
	workspace           string
	token               string
	folderPath          string
	expectedFolder      string
	folderInbox         bool
	folderConflicts     bool
	folderPeerDesktop   bool
	folderPeerSSH       bool
	folderPeerSecret    bool
	clientName, contact string
}

func newConnection(port int, token string, config *tls.Config) *connection {
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSClientConfig:     config,
		TLSHandshakeTimeout: 5 * time.Second,
	}
	return &connection{
		client: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		base:  "https://127.0.0.1:" + strconv.Itoa(port) + "/api/v1",
		token: token,
	}
}

func (c *connection) bind(ctx context.Context) error {
	var target struct {
		ProjectID         string `json:"project_id"`
		FolderID          string `json:"folder_id"`
		FolderInbox       bool   `json:"folder_inbox"`
		FolderConflicts   bool   `json:"folder_conflicts"`
		FolderPeerDesktop bool   `json:"folder_peer_desktop"`
		FolderPeerSSH     bool   `json:"folder_peer_ssh"`
		FolderPeerSecret  bool   `json:"folder_peer_secret"`
	}
	if err := c.request(ctx, "GET", "/workspace", "", "", nil, &target); err != nil {
		return err
	}
	if !projects.ValidEntryID(target.ProjectID) || !projects.ValidFolderID(target.ProjectID[:32], target.FolderID) {
		return errors.New("the local API returned an invalid shared folder")
	}
	if c.expectedFolder != "" && c.expectedFolder != target.FolderID {
		return errFolderInactive
	}
	c.folderPath = "/projects/" + target.ProjectID + "/folders/" + target.FolderID
	c.folderInbox = target.FolderInbox
	c.folderConflicts = target.FolderConflicts
	c.folderPeerDesktop = target.FolderPeerDesktop
	c.folderPeerSSH = target.FolderPeerSSH
	c.folderPeerSecret = target.FolderPeerSecret
	return nil
}

func (c *connection) request(ctx context.Context, method, path, status, key string, body, result any) error {
	// Resolve the client's local working directory on each call so a moved
	// link is checked against the folder bound at startup.
	workspace, err := filepath.EvalSymlinks(c.workspace)
	if err != nil {
		return errors.New("cannot resolve this agent's local working directory")
	}
	query := url.Values{"workspace": {workspace}}
	if status != "" {
		query.Set("status", status)
	}
	return c.do(ctx, method, path, query, key, body, result)
}

func (c *connection) do(ctx context.Context, method, path string, query url.Values, key string, body, result any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return err
	}
	req.URL.RawQuery = query.Encode()
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if path == "/workspace" && c.contact != "" {
		req.Header.Set("X-Syncworking-Folder", c.expectedFolder)
		req.Header.Set("X-Syncworking-Client", c.clientName)
		req.Header.Set("X-Syncworking-Contact", c.contact)
	}
	if key != "" {
		req.Header.Set("X-Syncworking-Task-Key", key)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var verification *tls.CertificateVerificationError
		if errors.As(err, &verification) {
			return errors.New("local API certificate verification failed; check that the port and state directory belong to the same Syncworking instance")
		}
		return errors.New("cannot reach Syncworking on this computer; check that its local API is running on the configured port")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return responseError(resp)
	}
	decoder := json.NewDecoder(resp.Body)
	decoder.UseNumber()
	return decoder.Decode(result)
}

var errTaskNotFound = errors.New("this task has not been registered in this folder")
var errFolderInactive = errors.New("this folder is no longer registered for this connection")

func responseError(resp *http.Response) error {
	var problem struct{ Error, Message string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&problem)
	switch problem.Error {
	case "handoff_rejected", "project_operation_rejected", "task_question_rejected":
		return errors.New(problem.Message)
	case "handoff_store_unavailable", "invalid_handoff_body":
		return fmt.Errorf("Syncworking could not process this handoff (%s)", problem.Error)
	case "workspace_not_shared":
		return errFolderInactive
	case "ambiguous_workspace":
		return errors.New("this workspace belongs to more than one registered folder")
	case "invalid_workspace_paths":
		return errors.New("use relative paths inside the shared folder, totaling up to 1024 UTF-8 bytes in the recorded scope. Use directory names or . for the whole working directory")
	case "conflicts_not_ready":
		return errors.New("this folder is waiting for a conflict scan; retry the conflict lookup shortly")
	case "conflict_pair_unavailable":
		return errors.New("the listed conflict pair is unavailable; refresh the conflict list for this connection")
	case "invalid_task_key":
		return errors.New("supply the private task key as 32 lowercase hex characters")
	case "task_not_found":
		return errTaskNotFound
	case "task_owned_by_another_agent", "task_owned_by_another_device":
		return errors.New("this task key cannot edit a task in this folder on this device")
	case "task_changed":
		return errors.New("the task was updated or completed; list tasks to check its latest revision")
	case "task_id_in_use":
		return errors.New("this task key already belongs to a different assignment")
	case "invalid_task":
		return errors.New("supply a contributor label and a single-line task title of 1 to 100 characters each")
	case "invalid_update":
		return errors.New("supply a positive revision and a report of 1 to 2048 UTF-8 bytes")
	case "invalid_status":
		return fmt.Errorf("Syncworking rejected the tool arguments (%s)", problem.Error)
	case "unauthorized":
		return errors.New("the local token was rejected; check the state directory and restart the MCP connection")
	case "management_token_required":
		return errors.New("this operation requires the project management credential")
	case "activity_busy", "activity_query_interrupted":
		return errors.New("the project activity index is busy; retry the same request shortly")
	}
	if problem.Error != "" {
		return fmt.Errorf("Syncworking returned HTTP %d (%s)", resp.StatusCode, problem.Error)
	}
	return fmt.Errorf("Syncworking returned HTTP %d; check that the local instance supports this operation", resp.StatusCode)
}
