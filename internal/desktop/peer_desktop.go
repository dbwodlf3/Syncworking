package desktop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/process"
)

var errPeerDesktopOffline = errors.New("선택한 기기의 직접 LAN 연결을 확인하세요")

// The PID identifies the visible local window for an agent's computer-use tool.
// Moonlight displays connection, pairing and application errors in that window.
type PeerDesktopWindow struct {
	Viewer string `json:"viewer"`
	PID    int    `json:"pid"`
	Reused bool   `json:"reused"`
}

type viewerCommand func(address string) (*exec.Cmd, error)

type desktopViewer struct {
	address string
	process *os.Process
	done    chan struct{}
}

func (d *Desktop) OpenPeerDesktop(projectID, deviceID string) (PeerDesktopWindow, error) {
	return d.openPeerDesktop(context.Background(), projectID, agentapi.PeerDesktop{DeviceID: deviceID})
}

func (d *Desktop) openPeerDesktop(ctx context.Context, projectID string, target agentapi.PeerDesktop) (PeerDesktopWindow, error) {
	deviceID := target.DeviceID
	if d.peerViewer == nil {
		return PeerDesktopWindow{}, errors.New("원격 화면은 Windows 데스크톱에서 열 수 있습니다")
	}
	app := d.lookup(projectID)
	if app == nil || !deviceIDPattern.MatchString(deviceID) {
		return PeerDesktopWindow{}, errPeerDesktopOffline
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.active == nil || app.active.ID != projectID {
		return PeerDesktopWindow{}, errPeerDesktopOffline
	}
	select {
	case <-d.done:
		return PeerDesktopWindow{}, errPeerDesktopOffline
	default:
	}
	peers, err := app.refreshDesktopViewers()
	if err != nil {
		return PeerDesktopWindow{}, err
	}
	address := directPeerAddress(peers, deviceID)
	if address == "" {
		return PeerDesktopWindow{}, errPeerDesktopOffline
	}
	if target.ReadyFolderID != "" {
		if _, ok := app.active.Project.FolderByID(target.ReadyFolderID); !ok {
			return PeerDesktopWindow{}, errors.New("현재 프로젝트의 공유 폴더를 선택하세요")
		}
	}
	if viewer, ok := app.viewers[deviceID]; ok {
		select {
		case <-viewer.done:
			delete(app.viewers, deviceID)
		default:
			return PeerDesktopWindow{Viewer: "Moonlight", PID: viewer.process.Pid, Reused: true}, nil
		}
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
	cmd, err := d.peerViewer(address)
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
	viewer := desktopViewer{address: address, process: cmd.Process, done: make(chan struct{})}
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
	return PeerDesktopWindow{Viewer: "Moonlight", PID: cmd.Process.Pid}, nil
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
// windows whose original device is still reachable at the same live address.
func (app *App) refreshDesktopViewers() ([]Peer, error) {
	peers, err := app.engine.connectedPeers()
	return peers, errors.Join(err, app.reconcileViewers(peers))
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

func (d *Desktop) moonlightCommand(address string) (*exec.Cmd, error) {
	shares, err := d.registeredProgramRoots()
	if err != nil {
		return nil, err
	}
	shares = append(shares, d.root)
	for _, variable := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
		base := os.Getenv(variable)
		if !filepath.IsAbs(base) {
			continue
		}
		path, ok := process.LocalFile(filepath.Join(base, "Moonlight Game Streaming", "Moonlight.exe"), shares)
		if !ok {
			continue
		}
		cmd := exec.Command(path, "stream", address, "Desktop", "--display-mode", "windowed", "--absolute-mouse", "--no-quit-after")
		cmd.Dir = filepath.Dir(path)
		return cmd, nil
	}
	return nil, errors.New("이 PC의 Program Files에 Moonlight를 설치하고 옆 PC의 Sunshine과 PIN으로 페어링하세요")
}
