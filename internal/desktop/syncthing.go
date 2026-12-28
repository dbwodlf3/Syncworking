package desktop

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/conflicts"
	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const syncPort = 22001

// Port probes and Syncthing must bind the same interface, including on startup
// before the REST API is available. Tests restrict both to this machine.
var syncNetwork = struct {
	host         string
	checkProfile func(profile string, port int) error
}{host: "0.0.0.0"}

func syncListenAddress(port int) string {
	return fmt.Sprintf("tcp://%s:%d", syncNetwork.host, port)
}

func syncPortAvailable(port int) bool {
	_, err := freePort(syncNetwork.host, port)
	return err == nil && !listeningOnLoopback(port)
}

type syncEngine struct {
	mu             sync.Mutex
	root           string
	ignoreTemplate string
	syncPort       int
	active         *syncSession
	deviceName     func() string
	nearby         *nearbyDiscovery

	activityIndexes *activityIndexes
}

type syncSession struct {
	key, projectID, url string
	client              *http.Client
	selectedBinary      string
	project             projects.Project
	unavailable         map[string]string // Folder ID to the reason it is paused.
	folderProblems      map[string]FolderStatus
	role                string
	manifestDir         string
	port                int
	process             *os.Process
	started             time.Time
	done                chan struct{}
	stopping            atomic.Bool
	logPath             string
	deviceID            string
	deviceName          func() string
	nearby              *nearbyDiscovery
	pausedStartup       bool
	held                map[string]bool // Devices to leave paused after such a start; see heldDevices.
	absent              []string        // See profileConfig.
	activitySeedRoots   map[string]string
	activitySeedQueue   []activitySeedItem
	activityProblem     string            // Logged once while it lasts.
	conflictChanges     conflicts.Changes // Guarded by the engine lock, like the activity reader.
	cleanup             activityCleanup
	changes             changeRecords
	handoffScans        handoffScans
	published           sync.Map     // A *publishedFolder by folder ID.
	blocked             sync.Map     // *blockedFiles by folder ID.
	scanning            sync.RWMutex // See withScans.
	settings            changedSettings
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

func (engine *syncEngine) prepareProfile(profile string, guiPort int) (string, error) {
	if err := os.MkdirAll(profile, 0700); err != nil {
		return "", err
	}
	file := filepath.Join(profile, "config.xml")
	saved, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		saved = fmt.Appendf(nil, xmlConfig, syncListenAddress(engine.syncPort))
	} else if err != nil {
		return "", err
	}
	before, after, missing, err := cutLogin(saved)
	if err != nil {
		return "", err
	}
	load := agentapi.LoadOrCreateToken
	if missing {
		load = agentapi.RenewToken // The login comes with a key of its own.
	}
	key, err := load(profile, "control-key")
	if err != nil || !missing {
		return key, err
	}
	// Nobody gets this password. The app itself sends the control key.
	password, err := bcrypt.GenerateFromPassword([]byte(rand.Text()), bcrypt.MinCost)
	if err != nil {
		return "", err
	}
	control := fmt.Appendf(nil, controlConfig, guiPort, password, escapeXML(key))
	return key, atomicfile.Replace(file, profile, slices.Concat(before, control, after))
}

// cutLogin finds the place for the login in settings that have none, as earlier
// versions have created them. A login that somebody has set up stays.
func cutLogin(config []byte) (before, after []byte, missing bool, err error) {
	decoder := xml.NewDecoder(bytes.NewReader(config))
	for {
		start := decoder.InputOffset()
		token, err := decoder.Token()
		if err != nil {
			return nil, nil, false, err
		}
		end := start
		switch element := token.(type) {
		case xml.StartElement:
			if element.Name.Local == "configuration" {
				continue
			}
			if element.Name.Local != "gui" {
				if err := decoder.Skip(); err != nil {
					return nil, nil, false, err
				}
				continue
			}
			var current struct {
				Mode     string `xml:"authMode"`
				User     string `xml:"user"`
				Password string `xml:"password"`
			}
			if err := decoder.DecodeElement(&current, &element); err != nil {
				return nil, nil, false, err
			}
			// The engine needs no name and password for a login through LDAP.
			if current.Mode == "ldap" || current.User != "" && current.Password != "" {
				return nil, nil, false, nil
			}
			end = decoder.InputOffset()
		case xml.EndElement: // There is no such section.
		default:
			continue
		}
		return config[:start], config[end:], true, nil
	}
}

const controlConfig = `<gui enabled="true" tls="true"><address>127.0.0.1:%d</address><user>syncworking</user><password>%s</password><apikey>%s</apikey></gui>`

const xmlConfig = `<configuration version="37">
	<options>
		<listenAddress>%s</listenAddress>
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
		return SyncStatus{}, err
	}
	catalog, err := app.store.Catalog()
	if err != nil {
		return SyncStatus{}, err
	}
	shares := catalog.SharedPaths()
	for _, f := range folders {
		shares = append(shares, f.Path)
	}
	executable, ok := process.LocalFile(executable, shares)
	if !ok {
		return SyncStatus{}, errors.New("공유 폴더 밖에 설치된 Syncthing 실행 파일을 선택하세요")
	}
	if !syncPortAvailable(engine.syncPort) {
		// Versions up to 1.0.13 leave their engine behind if they are ended by force.
		return SyncStatus{}, fmt.Errorf("프로젝트의 LAN 포트 %d번이 이미 사용 중입니다. Syncworking이 강제로 종료된 뒤라면 PC를 다시 시작하세요", engine.syncPort)
	}
	// Only this process uses the control address, so any free port will do.
	guiPort, err := freePort("127.0.0.1", 0)
	if err != nil {
		return SyncStatus{}, err
	}
	profile := projectProfilePath(engine.root, role, entryID)
	key, err := engine.prepareProfile(profile, guiPort)
	if err != nil {
		return SyncStatus{}, err
	}
	if syncNetwork.checkProfile != nil {
		if err := syncNetwork.checkProfile(profile, engine.syncPort); err != nil {
			return SyncStatus{}, err
		}
	}
	var shared *sharedFolders
	if folders != nil {
		identities, err := readFolderIdentities(profile)
		if err != nil {
			return SyncStatus{}, err
		}
		prepared := engine.prepareSharedFolders(folders, identities, nil)
		shared = &prepared
	}
	config, err := readProfileConfig(profile)
	if err != nil {
		return SyncStatus{}, err
	}
	manifestDir := filepath.Join(profile, "manifest")
	// After a guarded start, the engine takes the folder settings only once it has
	// created the absent directories, so open can remove them then.
	absent := config.absent(projectID)
	paused := len(absent) > 0 || config.stale(projectID, manifestDir, shared)
	held, err := config.heldDevices(projectID, profile, paused)
	if err != nil {
		return SyncStatus{}, err
	}
	controlURL := fmt.Sprintf("https://127.0.0.1:%d", guiPort)
	auditPath := filepath.Join(profile, activityAuditFile)
	if err := prepareActivityAudit(auditPath, projectID); err != nil {
		return SyncStatus{}, err
	}
	args := []string{"serve", "--home=" + profile, "--gui-address=" + controlURL,
		"--no-browser", "--no-upgrade", "--no-restart", "--audit", "--auditfile=" + auditPath}
	if paused {
		args = append(args, "--paused")
	}
	cmd := exec.Command(executable, args...)
	// Keep the local control key out of process listings on a shared host.
	cmd.Env = append(os.Environ(), "STGUIAPIKEY="+key, "STMONITORED=true", "GODEBUG="+syncthingGoDebug(os.Getenv("GODEBUG")))
	process.HideWindow(cmd)
	logPath := filepath.Join(profile, "launcher.log")
	_ = os.Rename(logPath, logPath+".old") // It can explain why the previous run ended.
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return SyncStatus{}, err
	}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	started := time.Now()
	wait, err := process.StartOwned(cmd)
	if err != nil {
		_ = logFile.Close()
		return SyncStatus{}, err
	}
	session := &syncSession{
		selectedBinary: binary, pausedStartup: paused, started: started, held: held, absent: absent,
		key: key, projectID: projectID, role: role, manifestDir: manifestDir,
		url: controlURL, client: syncthingClient(profile), port: engine.syncPort, process: cmd.Process,
		logPath: logPath, done: make(chan struct{}), deviceName: engine.localDeviceName, nearby: engine.nearby,
	}
	engine.active = session
	go func() {
		err := wait()
		if !session.stopping.Load() {
			log.Printf("the sync engine of project %s ended: %v (its log: %s)", projectID, err, logPath)
		}
		session.client.CloseIdleConnections()
		_ = logFile.Close()
		close(session.done)
	}()
	status, err := session.waitUntilReady()
	if err != nil {
		engine.stopLocked()
	}
	session.removeCreated()
	return status, err
}

// removeCreated removes the directories that the engine has created in place of
// missing folders. An empty one would keep a person from putting the folder back.
func (session *syncSession) removeCreated() {
	for _, directory := range session.absent {
		if info, err := os.Lstat(directory); err == nil && info.IsDir() {
			_ = os.Remove(directory) // Only an empty one can be removed.
		}
	}
}

func (engine *syncEngine) removeCreated() {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active != nil {
		engine.active.removeCreated()
	}
}

func (session *syncSession) waitUntilReady() (SyncStatus, error) {
	// The first start creates keys and a database, which antivirus scans slow down.
	deadline := time.Now().Add(30 * time.Second)
	for ; time.Now().Before(deadline); time.Sleep(150 * time.Millisecond) {
		select {
		case <-session.done:
			return SyncStatus{}, fmt.Errorf("Syncthing이 시작 중 종료됐습니다. 로그: %s", session.logPath)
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
		listen := map[string][]string{"listenAddresses": {syncListenAddress(session.port)}}
		if err := session.api(http.MethodPatch, "config/options", listen, nil); err != nil {
			return SyncStatus{}, err
		}
		if status, err := session.status(); err == nil {
			return status, nil
		}
	}
	return SyncStatus{}, fmt.Errorf("Syncthing 응답 시간이 초과됐습니다. 로그: %s", session.logPath)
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
		session.stopping.Store(true)
		_ = session.request(pollLimit, http.MethodPost, "system/shutdown", nil, nil)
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

// errEngineMissing asks the user to choose an executable. Other failures to
// prepare the engine keep their own reason.
var errEngineMissing = codedError{"engine-missing", "Syncthing 2.x를 설치한 뒤 실행 파일을 선택하세요"}

func locateSyncthing(selected string) (string, error) {
	if selected != "" {
		if path, err := exec.LookPath(selected); err == nil {
			return path, nil
		}
		return "", errEngineMissing
	}
	name := "syncthing"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if app, err := os.Executable(); err == nil {
		directory := filepath.Dir(app)
		if binary, err := bundledSyncthing(directory); err != nil {
			return "", fmt.Errorf("앱에 포함된 Syncthing을 준비하지 못했습니다: %w", err)
		} else if binary != "" {
			return binary, nil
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
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	return "", errEngineMissing
}
