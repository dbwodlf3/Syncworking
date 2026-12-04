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

// A saved project can be edited while stopped. Keep session creation blocked
// during that edit, or lock the existing session before touching its state.
func (d *Desktop) lockProject(id string) (*App, func()) {
	d.mu.Lock()
	ws := d.sessions[id]
	if ws == nil {
		return &App{store: d.registry()}, d.mu.Unlock
	}
	d.mu.Unlock()
	ws.mu.Lock()
	return ws, ws.mu.Unlock
}

func (d *Desktop) session(id string) (*App, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	select {
	case <-d.done:
		return nil, errors.New("Syncworking이 종료 중입니다")
	default:
	}
	if ws := d.sessions[id]; ws != nil {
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
		engine:         &syncEngine{root: d.root, guiPort: gui, syncPort: port, activityName: d.activityDeviceName, ignoreTemplate: d.ignoreTemplate},
		invitationPort: port + 256, store: d.registry(),
		onProjectJoined: d.rememberLastProject,
	}
	d.sessions[id] = ws
	delete(d.failures, id)
	return ws, nil
}

func freePort(host string, port int) (int, error) {
	listener, err := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

// A profile keeps its LAN port across restarts so previously approved peers still reach it.
func (d *Desktop) projectPort(id string) (int, error) {
	path := filepath.Join(d.library, id+".port")
	if current, err := os.ReadFile(path); err == nil {
		port, err := strconv.Atoi(strings.TrimSpace(string(current)))
		if err == nil && port >= syncPort && port < syncPort+128 {
			return port, nil
		}
		return 0, errors.New("저장된 프로젝트 포트를 읽을 수 없습니다")
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	files, err := os.ReadDir(d.library)
	if err != nil {
		return 0, err
	}
	reserved := make(map[int]bool, len(files))
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".port") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(d.library, file.Name()))
		if err != nil {
			return 0, err
		}
		port, _ := strconv.Atoi(strings.TrimSpace(string(data)))
		reserved[port] = true
	}
	for port := syncPort; port < syncPort+128; port++ {
		if reserved[port] {
			continue
		}
		if _, err := freePort("0.0.0.0", port); err != nil || listeningOnLoopback(port) {
			continue
		}
		return port, os.WriteFile(path, []byte(strconv.Itoa(port)), 0600)
	}
	return 0, errors.New("프로젝트에 사용할 LAN 포트가 없습니다")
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
				if err := ws.refresh(); err != nil {
					d.mu.Lock()
					d.failures[id] = err.Error()
					d.mu.Unlock()
				} else {
					ws.mu.Lock()
					active := ws.active != nil || ws.waiting != nil
					ws.mu.Unlock()
					if active {
						d.mu.Lock()
						delete(d.failures, id)
						d.mu.Unlock()
					}
				}
			}
		}
	}
}

func (d *Desktop) shutdown() {
	close(d.done)
	if d.agentServer != nil {
		_ = d.agentServer.Close()
	}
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
