package desktop

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/agentsetup"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

type detectedClient struct {
	agentworker.Installation
	login string
}

type clientFolder struct{ entry, folder, client string }

func (d *Desktop) recordAgentContact(ws *taskWorkspace, client, component string) {
	if (client != "codex" && client != "claude") || (component != "mcp" && component != "hook") {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.agentContacts == nil {
		d.agentContacts = make(map[clientFolder]agentsetup.Contact)
	}
	key := clientFolder{ws.entry.ID, ws.folder.ID, client}
	c := d.agentContacts[key]
	if component == "mcp" {
		c.MCP = true
	} else {
		c.Hook = true
	}
	d.agentContacts[key] = c
}

type setupAttempt struct {
	path   string
	client agentworker.Installation
	status string
}

// The registry is populated only after local project creation or approved
// enrollment. Reconciliation also covers folders added later and app restarts.
type connectionMonitor struct {
	desktop        *Desktop
	setupEnabled   bool
	state, program string
	detect         func(...string) []agentworker.Installation
	login          func(agentworker.Installation, context.Context, string) string
	wake           chan struct{}

	mu       sync.Mutex // Held for a whole pass and for a change by a person.
	roots    []string
	probeAt  time.Time
	interval time.Duration
	clients  map[string]detectedClient
	attempts map[clientFolder]setupAttempt
}

func newConnectionMonitor(d *Desktop, state string) (*connectionMonitor, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	program, err = realpath.ResolveKeepingDrive(program)
	if err != nil {
		return nil, err
	}
	return &connectionMonitor{
		desktop: d, state: state, program: program, setupEnabled: true,
		detect: agentworker.Installations, login: agentworker.Installation.Login,
		wake: make(chan struct{}, 1),
	}, nil
}

func (m *connectionMonitor) run(ctx context.Context) {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for ctx.Err() == nil {
		m.scan(ctx, time.Now())
		timer.Reset(5 * time.Second)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-m.wake:
			m.mu.Lock()
			m.probeAt, m.interval = time.Time{}, 0
			m.mu.Unlock()
		}
	}
}

func (m *connectionMonitor) scan(ctx context.Context, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pass(ctx, now)
}

// pass follows the project list at once. Looking for clients and their logins
// starts other programs, so while nothing changes it happens less and less.
func (m *connectionMonitor) pass(ctx context.Context, now time.Time) {
	catalog, err := m.desktop.registry().Catalog()
	if err != nil {
		return
	}
	roots := m.desktop.programRoots(catalog)
	former := sync.OnceValue(func() []setupReceipt { return m.unregistered(roots) })
	due := !now.Before(m.probeAt) || !slices.Equal(roots, m.roots)
	clients := m.clients
	var left []setupReceipt
	if due {
		// A project whose file cannot be read may own any of the other folders.
		if m.setupEnabled && len(catalog.Unreadable) == 0 {
			left = former()
		}
		clients = nil
		if len(roots)+len(left) > 0 {
			clients = m.probe(ctx, roots)
		}
	}
	statuses := make(map[string]map[string][]agentsetup.Status)
	attempts := make(map[clientFolder]setupAttempt)
	for _, e := range catalog.Projects {
		if !m.setupEnabled {
			break
		}
		statuses[e.ID] = make(map[string][]agentsetup.Status)
		for _, f := range e.Project.Folders {
			for _, name := range []string{"codex", "claude"} {
				if ctx.Err() != nil {
					return
				}
				key, client := clientFolder{e.ID, f.ID, name}, clients[name]
				a, known := m.attempts[key]
				if due || !known || a.path != f.Path || a.client != client.Installation {
					a = setupAttempt{f.Path, client.Installation, m.setUp(ctx, e.ID, f, name, client, roots, former())}
				}
				attempts[key] = a
				statuses[e.ID][f.ID] = append(statuses[e.ID][f.ID], agentsetup.Status{Client: name, State: a.status})
			}
		}
	}
	for _, receipt := range left {
		m.withdraw(ctx, receipt, clients[receipt.Client])
	}
	if ctx.Err() != nil {
		return
	}
	if due {
		m.interval = min(2*m.interval, time.Hour)
		if m.interval == 0 || !maps.Equal(clients, m.clients) || !maps.Equal(attempts, m.attempts) {
			m.interval = time.Minute
		}
		m.probeAt = now.Add(m.interval)
	}
	m.roots, m.clients, m.attempts = roots, clients, attempts
	m.desktop.publishAgentConnections(statuses, m.reviewers(roots))
}

func (m *connectionMonitor) probe(ctx context.Context, roots []string) map[string]detectedClient {
	clients := make(map[string]detectedClient)
	for _, i := range m.detect(roots...) {
		login := "unsafe-program"
		if i.Outside(roots) && ctx.Err() == nil {
			login = m.login(i, ctx, m.state)
		}
		clients[i.Name] = detectedClient{i, login}
	}
	return clients
}

// reviewers lists the clients for background work. Only executables outside
// every share may run on this PC. The list is never nil, even without a client.
func (m *connectionMonitor) reviewers(roots []string) []agentworker.Agent {
	active := []agentworker.Agent{}
	if !m.desktop.modelReviewAllowed() {
		return active
	}
	for _, name := range []string{"codex", "claude"} {
		if i, ok := m.clients[name]; ok && i.login == "signed-in" && i.Outside(roots) {
			active = append(active, m.desktop.backgroundReviewer(i.Installation))
		}
	}
	return active
}

// A review can wait in the receiver after the person has withdrawn consent
// or registered another folder. Check again before the CLI sees any text.
func (d *Desktop) backgroundReviewer(client agentworker.Installation) agentworker.Agent {
	agent := client.Agent()
	run := agent.Run
	agent.Run = func(ctx context.Context, instruction string, packet any) (string, error) {
		if !d.modelReviewAllowed() {
			return "", errors.New("background model review is disabled")
		}
		roots, err := d.registeredProgramRoots()
		if err != nil || !client.Outside(roots) {
			return "", errors.New("cannot verify the local review client")
		}
		return run(ctx, instruction, packet)
	}
	return agent
}

func (m *connectionMonitor) setUp(ctx context.Context, entryID string, folder projects.Folder, name string, client detectedClient, roots []string, former []setupReceipt) string {
	physical, err := realpath.ResolveKeepingDrive(folder.Path)
	if err != nil {
		return "folder-unavailable"
	}
	receipt, receiptErr := m.receiptHere(name, folder.ID, physical, former)
	switch {
	case receipt.Removed:
		return "removed"
	case client.Path == "":
		return "not-found"
	case client.login != "signed-in" && !client.AppLogin: // The setup itself needs no login.
		return client.login
	case !client.Outside(roots) || !(agentworker.Installation{Path: m.program}).Outside(roots):
		return "unsafe-program"
	}
	if problem := m.protectFolder(entryID, folder, physical); problem != "" {
		return problem
	}
	if receiptErr != nil {
		return "setup-failed"
	}
	next := setupReceipt{Client: name, Endpoint: m.endpoint(folder.ID, physical), Moves: receipt.Moves}
	// Setup can wait for Git and for the client. It leaves the project library
	// open to others. A folder that they remove meanwhile is withdrawn next.
	state := agentsetup.Configure(ctx, client.Installation, next.Endpoint, receipt.Endpoint, roots...)
	if state == "configured" && receipt != next && m.saveReceipt(next) != nil {
		return "setup-failed"
	}
	return state
}

func (m *connectionMonitor) endpoint(folderID, physical string) agentsetup.Endpoint {
	ep := agentsetup.Endpoint{Program: m.program, StateDir: m.state, FolderID: folderID, Folder: physical}
	if usual, err := agentapi.DefaultState(); err == nil && filepath.Clean(m.state) == usual {
		ep.StateDir = ""
	}
	return ep
}

// protectFolder confirms the registration. The same required Syncthing
// defaults used on enrollment exclude both client settings directories before
// any machine-specific path is written.
func (m *connectionMonitor) protectFolder(entryID string, folder projects.Folder, physical string) (problem string) {
	release, err := m.desktop.registry().LockFolderChanges()
	if err != nil {
		return "setup-failed"
	}
	defer release()
	ws, refused := m.desktop.resolveTaskWorkspace(folder.Path)
	if refused != nil || ws.entry.ID != entryID || ws.folder.ID != folder.ID || ws.folder.Path != physical || ws.relative != "." {
		return "folder-unavailable"
	}
	if m.desktop.ignoreTemplate == "" || prepareIgnores(physical, m.desktop.ignoreTemplate) != nil {
		return "ignore-required"
	}
	return ""
}

func (d *Desktop) publishAgentConnections(statuses map[string]map[string][]agentsetup.Status, active []agentworker.Agent) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for entry, folders := range statuses {
		for id, rows := range folders {
			for i := range rows {
				rows[i].Contact = d.agentContacts[clientFolder{entry, id, rows[i].Client}]
			}
		}
	}
	for key := range d.agentContacts {
		if _, ok := statuses[key.entry][key.folder]; !ok {
			delete(d.agentContacts, key)
		}
	}
	d.agentConnections = statuses
	d.signedInAgents = active
}
