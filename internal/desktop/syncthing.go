package desktop

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const (
	guiPort  = 8385
	syncPort = 22001
)

type syncEngine struct {
	mu                sync.Mutex
	root              string
	ignoreTemplate    string
	guiPort, syncPort int
	active            *syncSession
	deviceName        func() string
	nearby            *nearbyDiscovery
}

type syncSession struct {
	key, projectID, url string
	selectedBinary      string
	project             projects.Project
	role                string
	manifestDir         string
	port                int
	process             *os.Process
	done                chan struct{}
	exitError           error
	deviceID            string
	deviceName          func() string
	nearby              *nearbyDiscovery
	activityStarted     time.Time
	pausedStartup       bool
	activitySeedRoots   map[string]string
	activitySeedQueue   []activitySeedItem
}

func escapeXML(value string) string {
	var result strings.Builder
	_ = xml.EscapeText(&result, []byte(value))
	return result.String()
}

func projectProfilePath(root, role, entryID string) string {
	hash := sha256.Sum256([]byte(role + ":" + entryID))
	return filepath.Join(root, hex.EncodeToString(hash[:]))
}

func (engine *syncEngine) prepareProfile(profile string) (string, error) {
	if err := os.MkdirAll(profile, 0700); err != nil {
		return "", err
	}
	keyPath := filepath.Join(profile, "control-key")
	key, err := os.ReadFile(keyPath)
	if os.IsNotExist(err) {
		newKey := make([]byte, 32)
		if _, err := rand.Read(newKey); err != nil {
			return "", err
		}
		key = []byte(hex.EncodeToString(newKey))
		err = os.WriteFile(keyPath, key, 0600)
	}
	if err != nil {
		return "", err
	}
	config := filepath.Join(profile, "config.xml")
	if _, err := os.Stat(config); os.IsNotExist(err) {
		contents := fmt.Sprintf(xmlConfig, engine.guiPort, escapeXML(string(key)), engine.syncPort)
		pending := filepath.Join(profile, "config.pending")
		if err := os.WriteFile(pending, []byte(contents), 0600); err != nil {
			return "", err
		}
		if err := os.Rename(pending, config); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	return string(key), nil
}

const xmlConfig = `<configuration version="37">
	<gui enabled="true" tls="false"><address>127.0.0.1:%d</address><apikey>%s</apikey></gui>
	<options>
		<listenAddress>tcp://0.0.0.0:%d</listenAddress>
		<globalAnnounceEnabled>false</globalAnnounceEnabled>
		<localAnnounceEnabled>false</localAnnounceEnabled>
		<relaysEnabled>false</relaysEnabled><natEnabled>false</natEnabled>
		<crashReportingEnabled>false</crashReportingEnabled>
		<autoUpgradeIntervalH>0</autoUpgradeIntervalH><releasesURL></releasesURL><urAccepted>-1</urAccepted>
	</options>
</configuration>
`

func (app *App) startEngine(projectID, entryID, role, binary string, folders []projects.Folder) (SyncStatus, error) {
	engine := app.engine
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active != nil {
		select {
		case <-engine.active.done:
			engine.active = nil
		default:
			return SyncStatus{}, errors.New("Syncthing이 이미 실행 중입니다")
		}
	}
	if !projects.ValidID(projectID) || !projects.ValidEntryID(entryID) || (role != "host" && role != "guest") {
		return SyncStatus{}, errors.New("프로젝트 ID를 확인하세요")
	}
	executable, err := locateSyncthing(binary)
	if err != nil {
		return SyncStatus{}, errors.New("Syncthing 2.x를 설치한 뒤 실행 파일을 선택하세요")
	}
	entries, err := app.store.Projects()
	if err != nil {
		return SyncStatus{}, err
	}
	var shares []string
	for _, f := range folders {
		shares = append(shares, f.Path)
	}
	for _, entry := range entries {
		for _, f := range entry.Project.Folders {
			shares = append(shares, f.Path)
		}
	}
	executable, ok := process.LocalExecutable(executable, shares)
	if !ok {
		return SyncStatus{}, errors.New("공유 폴더 밖에 설치된 Syncthing 실행 파일을 선택하세요")
	}
	if engine.guiPort == 0 {
		engine.guiPort, err = freePort("127.0.0.1", 0)
		if err != nil {
			return SyncStatus{}, err
		}
	}
	if listeningOnLoopback(engine.syncPort) {
		return SyncStatus{}, fmt.Errorf("프로젝트의 LAN 포트가 이미 사용 중입니다: %d", engine.syncPort)
	}
	for _, address := range []string{fmt.Sprintf("127.0.0.1:%d", engine.guiPort), fmt.Sprintf("0.0.0.0:%d", engine.syncPort)} {
		listener, err := net.Listen("tcp4", address)
		if err != nil {
			return SyncStatus{}, fmt.Errorf("포트를 사용할 수 없습니다: %s", address)
		}
		_ = listener.Close()
	}
	profile := projectProfilePath(engine.root, role, entryID)
	key, err := engine.prepareProfile(profile)
	if err != nil {
		return SyncStatus{}, err
	}
	allowed, err := engine.prepareSharedFolders(folders)
	if err != nil {
		return SyncStatus{}, err
	}
	paused, err := staleSyncFolders(profile, projectID, allowed)
	if err != nil {
		return SyncStatus{}, err
	}
	address := fmt.Sprintf("127.0.0.1:%d", engine.guiPort)
	auditPath := filepath.Join(profile, activityAuditFile)
	if err := prepareActivityAudit(auditPath); err != nil {
		return SyncStatus{}, err
	}
	args := []string{"serve", "--home=" + profile, "--gui-address=" + address,
		"--no-browser", "--no-upgrade", "--no-restart", "--audit", "--auditfile=" + auditPath}
	if paused {
		args = append(args, "--paused")
	}
	cmd := exec.Command(executable, args...)
	// Keep the local control key out of process listings on a shared host.
	cmd.Env = append(os.Environ(), "STGUIAPIKEY="+key, "STMONITORED=true", "GODEBUG="+syncthingGoDebug(os.Getenv("GODEBUG")))
	process.HideWindow(cmd)
	logFile, err := os.OpenFile(filepath.Join(profile, "launcher.log"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return SyncStatus{}, err
	}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	started := time.Now()
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return SyncStatus{}, err
	}
	session := &syncSession{
		selectedBinary:  binary,
		activityStarted: started, pausedStartup: paused,
		key: key, projectID: projectID, role: role, manifestDir: filepath.Join(profile, "manifest"),
		url: "http://" + address, port: engine.syncPort, process: cmd.Process,
		done: make(chan struct{}), deviceName: engine.localDeviceName, nearby: engine.nearby,
	}
	engine.active = session
	go func() {
		session.exitError = cmd.Wait()
		_ = logFile.Close()
		close(session.done)
	}()
	status, err := session.waitUntilReady(logFile.Name())
	if err != nil {
		engine.stopLocked()
		return SyncStatus{}, err
	}
	return status, nil
}

func (session *syncSession) waitUntilReady(logPath string) (SyncStatus, error) {
	deadline := time.Now().Add(12 * time.Second)
	for ; time.Now().Before(deadline); time.Sleep(150 * time.Millisecond) {
		select {
		case <-session.done:
			return SyncStatus{}, fmt.Errorf("Syncthing이 시작 중 종료됐습니다. 로그: %s", logPath)
		default:
		}
		var version struct{ Version string }
		if err := session.api(http.MethodGet, "system/version", nil, &version); err != nil {
			continue
		}
		if !strings.HasPrefix(version.Version, "v2.") {
			return SyncStatus{}, errors.New("Syncthing 2.x가 필요합니다")
		}
		// The device certificate and its ID stay fixed for this process.
		if session.deviceID == "" {
			var system struct{ MyID string }
			if err := session.api(http.MethodGet, "system/status", nil, &system); err != nil {
				continue
			}
			if !deviceIDPattern.MatchString(system.MyID) {
				return SyncStatus{}, errors.New("Syncthing 기기 ID를 확인할 수 없습니다")
			}
			session.deviceID = system.MyID
		}
		listen := map[string][]string{"listenAddresses": {fmt.Sprintf("tcp://0.0.0.0:%d", session.port)}}
		if err := session.api(http.MethodPatch, "config/options", listen, nil); err != nil {
			return SyncStatus{}, err
		}
		if status, err := session.status(); err == nil {
			return status, nil
		}
	}
	return SyncStatus{}, fmt.Errorf("Syncthing 응답 시간이 초과됐습니다. 로그: %s", logPath)
}

func (engine *syncEngine) stop() {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	engine.stopLocked()
}

func (engine *syncEngine) stopLocked() {
	session := engine.active
	if session == nil {
		return
	}
	select {
	case <-session.done:
	default:
		if session.project.ID != "" {
			// Capture while the index is available. Leave any later events
			// in the audit log for the next start.
			_ = session.publishActivity()
		}
		_ = session.api(http.MethodPost, "system/shutdown", nil, nil)
		select {
		case <-session.done:
		case <-time.After(5 * time.Second):
			_ = session.process.Kill()
			<-session.done
		}
	}
	engine.active = nil
}

func syncthingGoDebug(inherited string) string {
	// The last value wins in GODEBUG. Keep unrelated settings for the child.
	if inherited != "" {
		return inherited + ",tlsmlkem=1"
	}
	return "tlsmlkem=1"
}

func locateSyncthing(selected string) (string, error) {
	if selected != "" {
		return exec.LookPath(selected)
	}
	name := "syncthing"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if app, err := os.Executable(); err == nil {
		directory := filepath.Dir(app)
		if binary, err := bundledSyncthing(directory); binary != "" || err != nil {
			return binary, err
		}
		directories := []string{filepath.Join(directory, "syncthing"), directory}
		if runtime.GOOS == "darwin" {
			directories = append(directories, filepath.Join(directory, "..", "Resources", "syncthing"))
		}
		for _, candidate := range directories {
			if binary, err := exec.LookPath(filepath.Join(candidate, name)); err == nil {
				return binary, nil
			}
		}
	}
	return exec.LookPath(name)
}
