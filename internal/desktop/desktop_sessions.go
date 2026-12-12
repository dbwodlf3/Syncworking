package desktop

import (
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func (d *Desktop) snapshot() map[string]*App {
	d.mu.Lock()
	defer d.mu.Unlock()
	return maps.Clone(d.sessions)
}

func (d *Desktop) lookup(id string) *App {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sessions[id]
}

// Keep session creation blocked during an offline edit. The edit can wait
// for the OS folder lock, whose owner may need d.mu to look up a session.
// Never hold either desktop lock while waiting for an existing session.
func (d *Desktop) lockProject(id string) (*App, func()) {
	d.sessionMu.Lock()
	ws := d.lookup(id)
	if ws == nil {
		return &App{store: d.registry()}, d.sessionMu.Unlock
	}
	d.sessionMu.Unlock()
	ws.mu.Lock()
	return ws, ws.mu.Unlock
}

func (d *Desktop) session(id string) (*App, error) {
	d.sessionMu.Lock()
	defer d.sessionMu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	select {
	case <-d.done:
		return nil, errors.New("Syncworking이 종료 중입니다")
	default:
	}
	if ws := d.sessions[id]; ws != nil {
		ws.sessionUsers++
		return ws, nil
	}
	if !projects.ValidEntryID(id) {
		return nil, errors.New("프로젝트 ID가 올바르지 않습니다")
	}
	gui, err := freePort("127.0.0.1", 0)
	if err != nil {
		return nil, err
	}
	port, err := d.projectPort(id)
	if err != nil {
		return nil, err
	}
	ws := &App{
		sessionUsers:   1,
		engine:         &syncEngine{root: d.root, guiPort: gui, syncPort: port, deviceName: d.activityDeviceName, ignoreTemplate: d.ignoreTemplate, nearby: d.nearby},
		invitationPort: port + 256, store: d.registry(),
		onProjectJoined: d.rememberLastProject,
	}
	d.sessions[id] = ws
	delete(d.failures, id)
	return ws, nil
}

// Existing registrations keep their stable port even while stopped. A pending
// admission also needs its port until it is saved or cancelled.
func (d *Desktop) releaseSession(id string, ws *App, acquired bool) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if acquired {
		ws.sessionUsers--
	}
	if d.sessions[id] != ws || ws.sessionUsers != 0 || ws.active != nil || ws.waiting != nil {
		return
	}
	if _, err := os.Stat(filepath.Join(d.library, id+".json")); os.IsNotExist(err) {
		if listeningOnLoopback(ws.engine.syncPort) {
			// A different process can be awaiting approval for this same guest ID.
			delete(d.sessions, id)
			return
		}
		if err := os.Remove(filepath.Join(d.library, id+".port")); err == nil || os.IsNotExist(err) {
			delete(d.sessions, id)
		}
	}
}

func freePort(host string, port int) (int, error) {
	listener, err := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

const projectPortLimit = syncPort + 128

func validProjectPort(port int) bool {
	return port >= syncPort && port < projectPortLimit
}

// A profile keeps its LAN port across restarts so previously approved peers still reach it.
func (d *Desktop) projectPort(id string) (int, error) {
	path := filepath.Join(d.library, id+".port")
	files, err := os.ReadDir(d.library)
	if err != nil {
		return 0, err
	}
	reserved := make(map[int]bool, len(files))
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".port") {
			continue
		}
		owner := strings.TrimSuffix(file.Name(), ".port")
		data, err := os.ReadFile(filepath.Join(d.library, file.Name()))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return 0, err
		}
		port, _ := strconv.Atoi(strings.TrimSpace(string(data)))
		released, err := d.releaseStalePort(owner, port, file)
		if err != nil {
			return 0, err
		}
		if released {
			continue
		}
		if owner == id {
			if !validProjectPort(port) {
				return 0, errors.New("저장된 프로젝트 포트를 읽을 수 없습니다")
			}
			return port, nil
		}
		reserved[port] = true
	}
	for port := syncPort; port < projectPortLimit; port++ {
		if reserved[port] {
			continue
		}
		if _, err := freePort("0.0.0.0", port); err != nil || listeningOnLoopback(port) {
			continue
		}
		return port, atomicfile.Replace(path, d.library, []byte(strconv.Itoa(port)))
	}
	return 0, errors.New("프로젝트에 사용할 LAN 포트가 없습니다")
}

func (d *Desktop) releaseStalePort(owner string, port int, file os.DirEntry) (bool, error) {
	if !projects.ValidEntryID(owner) || d.sessions[owner] != nil {
		return false, nil
	}
	if _, err := os.Stat(filepath.Join(d.library, owner+".json")); !os.IsNotExist(err) {
		return false, err
	}
	info, err := file.Info()
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	// Another instance may still be launching or awaiting approval.
	live := validProjectPort(port) && listeningOnLoopback(port)
	if time.Since(info.ModTime()) <= time.Minute || live {
		return false, nil
	}
	if err := os.Remove(filepath.Join(d.library, file.Name())); err != nil && !os.IsNotExist(err) {
		return false, err
	}
	return true, nil
}

func (d *Desktop) monitor() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-d.done:
			return
		case <-ticker.C:
			for id, ws := range d.snapshot() {
				d.refreshSession(id, ws)
			}
		}
	}
}

// Publish the outcome before releasing the session lock, so a concurrent
// stop or retry cannot be overwritten by a previous refresh.
func (d *Desktop) refreshSession(id string, ws *App) {
	ws.mu.Lock()
	if ws.active == nil && ws.waiting == nil {
		ws.mu.Unlock()
		return
	}
	err := ws.refreshLocked()
	d.setSessionFailure(id, ws, err)
	ws.mu.Unlock()
	if err != nil {
		d.releaseSession(id, ws, false)
	}
}

func (d *Desktop) setSessionFailure(id string, ws *App, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sessions[id] != ws {
		return
	}
	if err == nil {
		delete(d.failures, id)
		return
	}
	if d.failures == nil {
		d.failures = make(map[string]string)
	}
	d.failures[id] = err.Error()
}

func (d *Desktop) shutdown() {
	close(d.done)
	if d.stopReceiver != nil {
		d.stopReceiver()
	}
	if d.agentServer != nil {
		_ = d.agentServer.Close()
	}
	d.activityIndexes.close()
	if d.nearby != nil && d.nearby.direct != nil {
		_ = d.nearby.direct.server.Close()
	}
	var stops sync.WaitGroup
	for _, ws := range d.snapshot() {
		stops.Go(ws.Stop)
	}
	stops.Wait()
}

func listeningOnLoopback(port int) bool {
	socket, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 100*time.Millisecond)
	if err != nil {
		return false
	}
	_ = socket.Close()
	return true
}
