package taskmcp

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// localAPI reaches the Syncworking instance that owns a state directory. Its
// port, certificate and token are read for every call, so a connection that
// stays open also finds an instance that starts or restarts later.
type localAPI struct {
	state     string
	port      int // given by -api-port, otherwise the recorded port applies
	tokenFile string

	mu     sync.Mutex
	client *http.Client
	roots  *x509.CertPool
}

func newLocalAPI(state, portFlag, tokenFile string) (*localAPI, error) {
	if state == "" {
		var err error
		if state, err = agentapi.DefaultState(); err != nil {
			return nil, err
		}
	}
	if !filepath.IsAbs(state) {
		return nil, errors.New("the state directory must be absolute")
	}
	api := &localAPI{state: state, tokenFile: tokenFile}
	if portFlag != "" {
		var err error
		if api.port, err = strconv.Atoi(portFlag); err != nil || api.port < 1 || api.port > 65535 {
			return nil, errors.New("-api-port must be a port number from 1 to 65535")
		}
	}
	return api, nil
}

func (a *localAPI) token() (string, error) {
	return agentapi.ReadToken(a.state, a.tokenFile)
}

func (a *localAPI) open() (*http.Client, int, error) {
	port := a.port
	if port == 0 {
		var err error
		if port, err = agentapi.Port(a.state); err != nil {
			return nil, 0, err
		}
	}
	config, err := agentapi.ClientTLS(a.state)
	if err != nil {
		return nil, 0, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.client == nil || !a.roots.Equal(config.RootCAs) {
		if a.client != nil {
			a.client.CloseIdleConnections()
		}
		a.roots = config.RootCAs
		a.client = &http.Client{
			Transport: &http.Transport{
				DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
				TLSClientConfig:     config,
				TLSHandshakeTimeout: 5 * time.Second,
				IdleConnTimeout:     90 * time.Second,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return a.client, port, nil
}

func (a *localAPI) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.client != nil {
		a.client.CloseIdleConnections()
	}
}

// errNotRunning also covers an instance that has never run with this state
// directory and a port that another program has taken in the meantime.
var errNotRunning = errors.New("Syncworking is not running on this PC. Start it and retry.")

func (a *localAPI) do(ctx context.Context, method, path string, query url.Values, header map[string]string, body, result any) error {
	client, port, err := a.open()
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w Its state directory has no local API credentials yet.", errNotRunning)
	}
	if err != nil {
		return err
	}
	token, err := a.token()
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://127.0.0.1:"+strconv.Itoa(port)+"/api/v1"+path, reader)
	if err != nil {
		return err
	}
	req.URL.RawQuery = query.Encode()
	for name, value := range header {
		req.Header.Set(name, value)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var verification *tls.CertificateVerificationError
		if errors.As(err, &verification) {
			return fmt.Errorf("%w Another program answers on its port %d.", errNotRunning, port)
		}
		return errNotRunning
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return responseError(resp)
	}
	decoder := json.NewDecoder(resp.Body)
	decoder.UseNumber()
	return decoder.Decode(result)
}

// apiError carries the reason that the local API gives for a refusal.
type apiError struct{ code, message string }

func (err apiError) Error() string { return err.message }

func (err apiError) Is(target error) bool {
	other, ok := target.(apiError)
	return ok && other.code == err.code
}

var (
	errTaskNotFound   = apiError{code: "task_not_found"}
	errUnknownRequest = apiError{code: "http_404"}
	errFolderInactive = apiError{"workspace_not_shared", "this folder is no longer registered for this connection"}
)

func responseError(resp *http.Response) error {
	var problem struct{ Error, Message string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&problem)
	switch {
	case problem.Message != "":
	case problem.Error != "":
		problem.Message = fmt.Sprintf("Syncworking returned HTTP %d (%s)", resp.StatusCode, problem.Error)
	default:
		problem.Message = fmt.Sprintf("Syncworking returned HTTP %d", resp.StatusCode)
	}
	return apiError{cmp.Or(problem.Error, "http_"+strconv.Itoa(resp.StatusCode)), problem.Message}
}

// folderBinding is the shared folder that contains a client's working directory.
type folderBinding struct {
	ProjectID   string `json:"project_id"`
	FolderID    string `json:"folder_id"`
	PeerDesktop bool   `json:"folder_peer_desktop"`
	PeerSSH     bool   `json:"folder_peer_ssh"`
	PeerSecret  bool   `json:"folder_peer_secret"`
	PeerRun     bool   `json:"folder_peer_run"`
}

func (f *folderBinding) path() string {
	return "/projects/" + f.ProjectID + "/folders/" + f.FolderID
}

// connection serves one working directory on this PC.
type connection struct {
	api            *localAPI
	workspace      string
	expectedFolder string
	clientName     string
	profile        handoff.AgentProfile

	mu      sync.Mutex
	contact string // the component that this client has proved to run
	folder  *folderBinding
	seen    []seenInbox
	offers  workerOffers
}

func (c *connection) publicProfile(in handoff.AgentProfile) handoff.AgentProfile {
	return cmp.Or(in, c.profile)
}

// bind finds the shared folder once. Every request names that folder, so a
// directory that is moved or registered again cannot redirect an open connection.
func (c *connection) bind(ctx context.Context) (*folderBinding, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.folder == nil {
		folder, err := c.lookup(ctx, c.contact)
		if err != nil {
			return nil, err
		}
		c.folder = folder
	}
	return c.folder, nil
}

// lookup also tells the window which components of a client have been seen.
func (c *connection) lookup(ctx context.Context, contact string) (*folderBinding, error) {
	var header map[string]string
	if contact != "" {
		header = map[string]string{
			"X-Syncworking-Folder":  c.expectedFolder,
			"X-Syncworking-Client":  c.clientName,
			"X-Syncworking-Contact": contact,
		}
	}
	var folder folderBinding
	if err := c.inWorkspace(ctx, "GET", "/workspace", nil, header, nil, &folder); err != nil {
		return nil, err
	}
	if !projects.ValidEntryID(folder.ProjectID) || !projects.ValidFolderID(folder.ProjectID[:32], folder.FolderID) {
		return nil, errors.New("the local API returned an invalid shared folder")
	}
	if c.expectedFolder != "" && c.expectedFolder != folder.FolderID {
		return nil, errFolderInactive
	}
	return &folder, nil
}

// request calls a route of the bound folder. The filter is an encoded query.
func (c *connection) request(ctx context.Context, method, path, filter, key string, body, result any) error {
	folder, err := c.bind(ctx)
	if err != nil {
		return err
	}
	query, err := url.ParseQuery(filter)
	if err != nil {
		return err
	}
	var header map[string]string
	if key != "" {
		header = map[string]string{"X-Syncworking-Task-Key": key}
	}
	return c.inWorkspace(ctx, method, folder.path()+path, query, header, body, result)
}

func (c *connection) inWorkspace(ctx context.Context, method, path string, query url.Values, header map[string]string, body, result any) error {
	// Resolve the client's local working directory on each call so a moved
	// link is checked against the folder found first.
	workspace, err := realpath.ResolveKeepingDrive(c.workspace)
	if err != nil {
		return errors.New("cannot resolve this agent's local working directory")
	}
	if query == nil {
		query = url.Values{}
	}
	query.Set("workspace", workspace)
	return c.api.do(ctx, method, path, query, header, body, result)
}
