package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentsetup"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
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
	retry  time.Time
}

// The registry is populated only after local project creation or approved
// enrollment. Reconciliation also covers folders added later and app restarts.
type connectionMonitor struct {
	desktop        *Desktop
	setupEnabled   bool
	state, program string
	detect         func(...string) []agentworker.Installation
	login          func(agentworker.Installation, context.Context, string) string
	probeAt        time.Time
	clients        map[string]detectedClient
	attempts       map[clientFolder]setupAttempt
}

func newConnectionMonitor(d *Desktop, state string) (*connectionMonitor, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	program, err = filepath.EvalSymlinks(program)
	if err != nil {
		return nil, err
	}
	return &connectionMonitor{
		desktop: d, state: state, program: program, setupEnabled: true,
		detect: agentworker.Installations, login: agentworker.Installation.Login,
		attempts: make(map[clientFolder]setupAttempt),
	}, nil
}

func (m *connectionMonitor) run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		m.scan(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *connectionMonitor) scan(ctx context.Context, now time.Time) {
	entries, err := m.desktop.registry().Projects()
	if err != nil {
		return
	}
	var roots []string
	for _, e := range entries {
		for _, f := range e.Project.Folders {
			roots = append(roots, f.Path)
		}
	}
	if len(roots) == 0 {
		m.clients = nil
		m.probeAt = time.Time{}
	} else if !now.Before(m.probeAt) {
		m.clients = map[string]detectedClient{}
		for _, i := range m.detect(roots...) {
			if ctx.Err() != nil {
				return
			}
			state := "unsafe-program"
			if i.Outside(roots) {
				state = m.login(i, ctx, m.state)
			}
			m.clients[i.Name] = detectedClient{i, state}
		}
		m.probeAt = now.Add(time.Minute)
	}
	statuses := make(map[string]map[string][]agentsetup.Status)
	attempts := make(map[clientFolder]setupAttempt)
	var active []agentworker.Agent
	// Recheck paths even between authentication probes when a new share
	// appears. Only executables outside every share may run on this PC.
	for _, name := range []string{"codex", "claude"} {
		i, ok := m.clients[name]
		if os.Getenv("SYNCWORKING_ALLOW_MODEL_REVIEW") == "1" && ok && i.login == "signed-in" && i.Outside(roots) {
			active = append(active, i.Agent())
		}
	}
	if !m.setupEnabled {
		m.desktop.publishAgentConnections(nil, active)
		return
	}
	safeProgram := (agentworker.Installation{Path: m.program}).Outside(roots)
	for _, e := range entries {
		byFolder := make(map[string][]agentsetup.Status)
		for _, f := range e.Project.Folders {
			for _, name := range []string{"codex", "claude"} {
				if ctx.Err() != nil {
					return
				}
				key := clientFolder{e.ID, f.ID, name}
				a := m.folderAttempt(ctx, now, key, f, safeProgram, roots)
				attempts[key] = a
				state := a.status
				byFolder[f.ID] = append(byFolder[f.ID], agentsetup.Status{Client: name, State: state})
			}
		}
		statuses[e.ID] = byFolder
	}
	m.attempts = attempts
	m.desktop.publishAgentConnections(statuses, active)
}

func (m *connectionMonitor) folderAttempt(ctx context.Context, now time.Time, key clientFolder, folder projects.Folder, safeProgram bool, roots []string) setupAttempt {
	client, ok := m.clients[key.client]
	if !ok {
		return setupAttempt{status: "not-found"}
	}
	if client.login != "signed-in" {
		return setupAttempt{status: client.login}
	}
	if !safeProgram || !client.Outside(roots) {
		return setupAttempt{status: "unsafe-program"}
	}
	if last := m.attempts[key]; last.path == folder.Path && last.client == client.Installation && now.Before(last.retry) {
		return last
	}
	state := m.connect(ctx, key.entry, folder, client.Installation, roots)
	return setupAttempt{folder.Path, client.Installation, state, now.Add(time.Minute)}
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

func (m *connectionMonitor) connect(ctx context.Context, entryID string, folder projects.Folder, i agentworker.Installation, roots []string) string {
	store := m.desktop.registry()
	release, err := store.LockFolderChanges()
	if err != nil {
		return "setup-failed"
	}
	defer release()
	ws, problem := m.desktop.resolveTaskWorkspace(folder.Path)
	if problem != nil || ws.entry.ID != entryID || ws.folder.ID != folder.ID || ws.relative != "." {
		return "folder-unavailable"
	}
	// The same required Syncthing defaults used on enrollment exclude both
	// client settings directories before any machine-specific path is written.
	if m.desktop.ignoreTemplate == "" || prepareIgnores(ws.folder.Path, m.desktop.ignoreTemplate) != nil {
		return "ignore-required"
	}
	dir := filepath.Join(m.state, "agent-connections")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "setup-failed"
	}
	physical := ws.folder.Path // resolveTaskWorkspace already resolved the physical root.
	if runtime.GOOS == "windows" {
		physical = strings.ToLower(physical)
	}
	receipt := filepath.Join(dir, manifest.ScopedID("client-setup", i.Name, physical)+".json")
	var previous *agentsetup.Endpoint
	data, err := os.ReadFile(receipt)
	if err == nil {
		if json.Unmarshal(data, &previous) != nil {
			return "setup-failed"
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "setup-failed"
	}
	ep := agentsetup.Endpoint{Program: m.program, FolderID: folder.ID, StateDir: m.state}
	if config, err := os.UserConfigDir(); err == nil && filepath.Clean(m.state) == filepath.Join(config, "Syncworking") {
		ep.StateDir = ""
	}
	result := agentsetup.Configure(ctx, ws.folder.Path, i, ep, previous, roots...)
	if result == "configured" && (previous == nil || *previous != ep) {
		if err := atomicfile.WriteJSON(receipt, ep); err != nil {
			return "setup-failed"
		}
	}
	return result
}
