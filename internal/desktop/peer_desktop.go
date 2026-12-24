package desktop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/process"
)

var errPeerDesktopOffline = errors.New("선택한 기기의 직접 LAN 연결을 확인하세요")
var errMoonlightMissing = errors.New("설정 → 기기에서 이 PC에 Moonlight를 설치하세요")

// The PID identifies the visible local window for an agent's computer-use tool.
// Moonlight displays connection, pairing and application errors in that window.
type PeerDesktopWindow = agentapi.PeerDesktopWindow

type viewerCommand func(ctx context.Context, address, action string) (*exec.Cmd, error)

type desktopViewer struct {
	address string
	process *os.Process
	done    chan struct{}
	pairing bool
}

func (d *Desktop) OpenPeerDesktop(projectID, deviceID string) (PeerDesktopWindow, error) {
	return d.launchPeerDesktop(context.Background(), projectID, "", agentapi.PeerDesktop{DeviceID: deviceID}, "stream")
}

func (d *Desktop) PairPeerDesktop(projectID, deviceID string) (PeerDesktopWindow, error) {
	return d.launchPeerDesktop(context.Background(), projectID, "", agentapi.PeerDesktop{DeviceID: deviceID}, "pair")
}

// The caller holds app.mu while selecting or launching a live project peer.
func (d *Desktop) lockDesktopProject(projectID, folderID string) (*App, []Peer, error) {
	if d.peerViewer == nil {
		return nil, nil, errors.New("원격 화면은 Windows 데스크톱에서 열 수 있습니다")
	}
	return d.lockDirectProject(projectID, folderID)
}

func (d *Desktop) lockDirectProject(projectID, folderID string) (*App, []Peer, error) {
	app := d.lookup(projectID)
	if app == nil {
		return nil, nil, errPeerDesktopOffline
	}
	app.mu.Lock()
	if app.active == nil || app.active.ID != projectID {
		app.mu.Unlock()
		return nil, nil, errPeerDesktopOffline
	}
	if folderID != "" {
		if _, ok := app.active.Project.FolderByID(folderID); !ok {
			app.mu.Unlock()
			return nil, nil, errors.New("현재 프로젝트의 공유 폴더를 선택하세요")
		}
	}
	select {
	case <-d.done:
		app.mu.Unlock()
		return nil, nil, errPeerDesktopOffline
	default:
	}
	peers, err := app.refreshDesktopViewers()
	if err != nil {
		app.mu.Unlock()
		return nil, nil, err
	}
	return app, peers, nil
}

func (d *Desktop) lockDesktopPeer(projectID, folderID, deviceID string) (*App, string, error) {
	if !deviceIDPattern.MatchString(deviceID) {
		return nil, "", errPeerDesktopOffline
	}
	app, peers, err := d.lockDesktopProject(projectID, folderID)
	if err != nil {
		return nil, "", err
	}
	address := directPeerAddress(peers, deviceID)
	if address == "" {
		app.mu.Unlock()
		return nil, "", errPeerDesktopOffline
	}
	return app, address, nil
}

// Moonlight's list command uses the current user's pairing and has no window.
// A failed probe can also mean Sunshine is offline, so the UI offers both PIN
// setup and the regular viewer with its native connection diagnostics.
func (d *Desktop) PeerDesktopStatus(projectID, deviceID string) (string, error) {
	return d.peerDesktopStatus(context.Background(), projectID, "", deviceID)
}

func (d *Desktop) peerDesktopStatus(ctx context.Context, projectID, folderID, deviceID string) (string, error) {
	app, address, err := d.lockDesktopPeer(projectID, folderID, deviceID)
	if err != nil {
		return "", err
	}
	_, open := app.currentViewer(deviceID)
	app.mu.Unlock()
	if open {
		return "ready", nil
	}
	return d.probePeerDesktop(ctx, address)
}

func (d *Desktop) probePeerDesktop(ctx context.Context, address string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd, err := d.peerViewer(ctx, address, "list")
	if errors.Is(err, errMoonlightMissing) {
		return "install", nil
	}
	if err != nil {
		return "", err
	}
	process.HideWindow(cmd)
	if err := cmd.Run(); err != nil {
		return "setup", nil
	}
	return "ready", nil
}

func (app *App) currentViewer(deviceID string) (PeerDesktopWindow, bool) {
	if viewer, ok := app.viewers[deviceID]; ok {
		select {
		case <-viewer.done:
			delete(app.viewers, deviceID)
		default:
			return PeerDesktopWindow{Viewer: "Moonlight", PID: viewer.process.Pid, Reused: true, Pairing: viewer.pairing}, true
		}
	}
	return PeerDesktopWindow{}, false
}

// openPairedDesktop opens a viewer that needs no help from a person. Finding
// that out can take seconds, so it happens before the project is locked.
func (d *Desktop) openPairedDesktop(ctx context.Context, projectID, folderID string, target agentapi.PeerDesktop) (PeerDesktopWindow, error) {
	status, err := d.peerDesktopStatus(ctx, projectID, folderID, target.DeviceID)
	if err != nil {
		return PeerDesktopWindow{}, err
	}
	switch status {
	case "install":
		return PeerDesktopWindow{}, errMoonlightMissing
	case "setup":
		return PeerDesktopWindow{}, errors.New("상대 PC의 Sunshine 연결을 확인하고 처음 연결하는 경우 PIN으로 페어링하세요")
	}
	window, err := d.launchPeerDesktop(ctx, projectID, folderID, target, "stream")
	if err == nil && window.Pairing {
		return PeerDesktopWindow{}, errors.New("진행 중인 Moonlight PIN 페어링을 완료한 뒤 다시 연결하세요")
	}
	return window, err
}

func (d *Desktop) launchPeerDesktop(ctx context.Context, projectID, folderID string, target agentapi.PeerDesktop, action string) (PeerDesktopWindow, error) {
	deviceID := target.DeviceID
	app, address, err := d.lockDesktopPeer(projectID, folderID, deviceID)
	if err != nil {
		return PeerDesktopWindow{}, err
	}
	defer app.mu.Unlock()
	if viewer, ok := app.currentViewer(deviceID); ok {
		return viewer, nil
	}
	if target.ReadyFolderID != "" {
		catalog := handoff.OpenCatalog(d.projectManifestDir(*app.active), target.ReadyFolderID)
		offers, err := catalog.WorkerOffers(ctx, handoff.WorkerFilter{ReadyRemoteOnly: true, MinResources: target.MinResources}, map[string]bool{deviceID: true})
		if err != nil {
			return PeerDesktopWindow{}, err
		}
		// The built-in receiver exists without an app profile and continues to
		// publish even when a previously offered program has been withdrawn.
		if !slices.ContainsFunc(offers.Workers, func(w handoff.WorkerStatus) bool { return w.Service == handoff.Verify && w.ExecutionSlot == "idle" }) {
			return PeerDesktopWindow{}, errors.New("선택한 PC가 현재 이 작업을 받을 여유가 있는지 다시 확인하세요")
		}
	}
	// A visible window outlives the HTTP request that opened it.
	cmd, err := d.peerViewer(context.Background(), address, action)
	if err != nil {
		return PeerDesktopWindow{}, err
	}
	if err := ctx.Err(); err != nil {
		return PeerDesktopWindow{}, err
	}
	if err := cmd.Start(); err != nil {
		return PeerDesktopWindow{}, errors.New("Moonlight를 시작할 수 없습니다. 이 PC의 설치 상태를 확인하세요")
	}
	if app.viewers == nil {
		app.viewers = make(map[string]desktopViewer)
	}
	viewer := desktopViewer{address: address, process: cmd.Process, done: make(chan struct{}), pairing: action == "pair"}
	app.viewers[deviceID] = viewer
	go func() {
		_ = cmd.Wait()
		close(viewer.done)
		app.mu.Lock()
		defer app.mu.Unlock()
		if app.viewers[deviceID].process == cmd.Process {
			delete(app.viewers, deviceID)
		}
	}()
	return PeerDesktopWindow{Viewer: "Moonlight", PID: cmd.Process.Pid, Pairing: viewer.pairing}, nil
}

func directPeerAddress(peers []Peer, deviceID string) string {
	for _, peer := range peers {
		if peer.ID == deviceID && peer.DirectLAN {
			return peer.connectedIP
		}
	}
	return ""
}

// The project lock serializes launch, revocation and process exit. Retain only
// windows whose original device is still reachable at the same live address. A
// failed status request tells nothing about the devices.
func (app *App) refreshDesktopViewers() ([]Peer, error) {
	peers, err := app.engine.connectedPeers()
	if err != nil {
		return nil, err
	}
	return peers, app.reconcileViewers(peers)
}

func (app *App) reconcileViewers(peers []Peer) error {
	var err error
	for id, viewer := range app.viewers {
		if viewer.address != directPeerAddress(peers, id) {
			err = errors.Join(err, app.closeViewer(id))
		}
	}
	return err
}

func (app *App) closeViewer(deviceID string) error {
	viewer, ok := app.viewers[deviceID]
	if !ok {
		return nil
	}
	if err := viewer.process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	delete(app.viewers, deviceID)
	return nil
}

func (d *Desktop) screenToolPath(directory, filename string) (string, error) {
	shares, err := d.registeredProgramRoots()
	if err != nil {
		return "", err
	}
	shares = append(shares, d.root)
	for _, variable := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
		base := os.Getenv(variable)
		if !filepath.IsAbs(base) {
			continue
		}
		if path, ok := process.LocalFile(filepath.Join(base, directory, filename), shares); ok {
			return path, nil
		}
	}
	return "", nil
}

func (d *Desktop) moonlightCommand(ctx context.Context, address, action string) (*exec.Cmd, error) {
	path, err := d.screenToolPath("Moonlight Game Streaming", "Moonlight.exe")
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, errMoonlightMissing
	}
	args := []string{action, address}
	switch action {
	case "stream":
		args = append(args, "Desktop", "--display-mode", "windowed", "--absolute-mouse", "--no-quit-after")
	case "pair", "list":
	default:
		return nil, errors.New("unknown Moonlight action")
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = filepath.Dir(path)
	return cmd, nil
}
