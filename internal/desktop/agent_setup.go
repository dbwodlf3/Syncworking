package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentsetup"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// setupReceipt remembers what the app wrote into a client's settings for one
// folder, so that it can later renew or withdraw exactly that.
type setupReceipt struct {
	agentsetup.Endpoint
	Client  string
	Removed bool `json:",omitempty"` // A person disconnected the client.
	Moves   int  `json:",omitempty"` // Tells the latest receipt of a folder that moved.
}

func (m *connectionMonitor) receiptFile(client, folder string) string {
	if runtime.GOOS == "windows" {
		folder = strings.ToLower(folder)
	}
	return filepath.Join(m.state, "agent-connections", manifest.ScopedID("client-setup", client, folder)+".json")
}

// receiptHere returns the last receipt of a folder. A folder brings its settings
// and the decision about them along when it moves, and so does the receipt.
// former lists what is left of other places.
func (m *connectionMonitor) receiptHere(client, folderID, physical string, former []setupReceipt) (setupReceipt, error) {
	var stored setupReceipt
	found, err := manifest.Read(m.receiptFile(client, physical), &stored)
	if err != nil {
		return setupReceipt{}, err
	}
	receipt, moved := stored, false
	for _, earlier := range former {
		if earlier.Client == client && earlier.FolderID == folderID && (!found && !moved || earlier.Moves > receipt.Moves) {
			receipt, moved = earlier, true
		}
	}
	if moved {
		receipt.Moves++
	}
	receipt.Client, receipt.Folder = client, physical // Up to v1.0.13 only the file name told them.
	if (found || moved) && receipt != stored {
		err = m.saveReceipt(receipt)
	}
	return receipt, err
}

func (m *connectionMonitor) saveReceipt(receipt setupReceipt) error {
	file := m.receiptFile(receipt.Client, receipt.Folder)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	return atomicfile.WriteJSON(file, receipt)
}

func (m *connectionMonitor) receipts() []setupReceipt {
	dir := filepath.Join(m.state, "agent-connections")
	files, _ := os.ReadDir(dir)
	var result []setupReceipt
	for _, file := range files {
		var receipt setupReceipt
		if _, err := manifest.Read(filepath.Join(dir, file.Name()), &receipt); err == nil && receipt.Folder != "" {
			result = append(result, receipt)
		}
	}
	return result
}

// unregistered lists the setups in folders that this PC no longer shares.
func (m *connectionMonitor) unregistered(roots []string) []setupReceipt {
	registered := make(map[string]bool)
	for _, root := range roots {
		if physical, err := realpath.ResolveKeepingDrive(root); err == nil {
			root = physical
		}
		for _, client := range []string{"codex", "claude"} {
			registered[m.receiptFile(client, root)] = true
		}
	}
	var result []setupReceipt
	for _, receipt := range m.receipts() {
		if !registered[m.receiptFile(receipt.Client, receipt.Folder)] {
			result = append(result, receipt)
		}
	}
	return result
}

// withdraw takes the setup out of a folder that left the project library. The
// receipt stays for another try while the folder or the client is missing.
func (m *connectionMonitor) withdraw(ctx context.Context, receipt setupReceipt, client detectedClient) {
	err := m.removeSetup(ctx, receipt, client)
	if err == nil || errors.Is(err, agentsetup.ErrKept) {
		_ = os.Remove(m.receiptFile(receipt.Client, receipt.Folder))
	}
}

func (m *connectionMonitor) removeSetup(ctx context.Context, receipt setupReceipt, client detectedClient) error {
	if receipt.Program == "" {
		return nil
	}
	cli := client.Installation
	if cli.Name = receipt.Client; client.login == "unsafe-program" {
		cli.Path = ""
	}
	return agentsetup.Remove(ctx, cli, receipt.Endpoint)
}

func (m *connectionMonitor) changeSetup(projectID, folderID, client string, removed bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	folder, err := m.desktop.registeredFolder(projectID, folderID)
	if err != nil {
		return err
	}
	physical, err := realpath.ResolveKeepingDrive(folder.Path)
	if err != nil {
		return errFolderMissing
	}
	catalog, err := m.desktop.registry().Catalog()
	if err != nil {
		return err
	}
	receipt, err := m.receiptHere(client, folderID, physical, m.unregistered(catalog.SharedPaths()))
	if err != nil {
		return err
	}
	written := receipt.Program != ""
	if !written {
		receipt.FolderID = folderID
	}
	// Record the decision first. It also holds if the removal stops halfway.
	receipt.Removed = removed
	if err := m.saveReceipt(receipt); err != nil {
		return err
	}
	if removed {
		if !written { // Entries that the setup left alone stay. Tell the person.
			receipt.Endpoint = m.endpoint(folderID, physical)
		}
		err = m.removeSetup(context.Background(), receipt, m.clients[client])
	}
	delete(m.attempts, clientFolder{projectID, folderID, client})
	m.pass(context.Background(), time.Now())
	return err
}

// connections returns nil if the connection service did not start.
func (d *Desktop) connections() *connectionMonitor {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.agentMonitor
}

func (d *Desktop) changeAgentSetup(projectID, folderID, client string, removed bool) error {
	if client != "codex" && client != "claude" {
		return errors.New("Codex 또는 Claude Code를 선택하세요")
	}
	monitor := d.connections()
	if monitor == nil {
		return errors.New("이 PC의 에이전트 연결 서비스를 시작하지 못했습니다. Syncworking을 다시 시작하세요")
	}
	return monitor.changeSetup(projectID, folderID, client, removed)
}

// RemoveAgentSetup takes back what the app added to a client's settings for a
// folder, and automatic setup leaves that client alone from then on.
func (d *Desktop) RemoveAgentSetup(projectID, folderID, client string) error {
	return d.changeAgentSetup(projectID, folderID, client, true)
}

// RestoreAgentSetup connects a client again that RemoveAgentSetup disconnected.
func (d *Desktop) RestoreAgentSetup(projectID, folderID, client string) error {
	return d.changeAgentSetup(projectID, folderID, client, false)
}

// CheckAgentClients looks for installed clients and their logins now instead
// of at the next scheduled time.
func (d *Desktop) CheckAgentClients() {
	monitor := d.connections()
	if monitor == nil {
		return
	}
	select {
	case monitor.wake <- struct{}{}:
	default: // A check is already due.
	}
}
