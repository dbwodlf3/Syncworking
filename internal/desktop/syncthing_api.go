package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

var deviceIDPattern = regexp.MustCompile("^" + projects.DeviceIDFormat + "$")

type SyncStatus struct {
	Running   bool           `json:"running"`
	DeviceID  string         `json:"deviceId"`
	Addresses []string       `json:"addresses"`
	LAN       []lan.Address  `json:"lan"`
	Peers     []Peer         `json:"peers"`
	Folders   []FolderStatus `json:"folders"`
	Remaining int            `json:"remaining"`
	Error     string         `json:"error"`
}

type FolderStatus struct {
	Name      string
	State     string
	Remaining int
}

type Peer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName,omitempty"`
	Address     string `json:"address"`
	Connected   bool   `json:"connected"`
	NearbyID    string `json:"nearbyId,omitempty"`
	DirectLAN   bool   `json:"directLan,omitempty"`
	SSHPort     uint16 `json:"sshPort,omitempty"`
	SSHRequest  bool   `json:"sshRequest,omitempty"`
	SSHApproved bool   `json:"sshApproved,omitempty"`
	connectedIP string
}

func (session *syncSession) api(method, endpoint string, data, output any) error {
	if session.client == nil {
		return errors.New("Syncthing 제어 연결이 없습니다")
	}
	var body io.Reader
	if data != nil {
		payload, err := json.Marshal(data)
		if err != nil {
			return err
		}
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, session.url+"/rest/"+endpoint, body)
	if err != nil {
		return err
	}
	if session.key != "" && req.URL.Scheme != "https" {
		return errors.New("Syncthing 제어 키를 보내려면 HTTPS 연결이 필요합니다")
	}
	req.Header.Set("X-API-Key", session.key)
	req.Header.Set("Content-Type", "application/json")
	response, err := session.client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		// Engine errors may echo configuration, including control credentials.
		// Only return a locally generated description to the UI and API clients.
		return fmt.Errorf("Syncthing API %d: %s", response.StatusCode, http.StatusText(response.StatusCode))
	}
	if output == nil {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(output)
}

func (engine *syncEngine) status() (SyncStatus, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return SyncStatus{}, nil
	}
	select {
	case <-engine.active.done:
		var result SyncStatus
		if engine.active.exitError != nil {
			result.Error = "Syncthing 프로세스가 종료됐습니다"
		}
		engine.active = nil
		return result, nil
	default:
		return engine.active.status()
	}
}

func (session *syncSession) status() (SyncStatus, error) {
	result := SyncStatus{Running: true, DeviceID: session.deviceID, LAN: lan.Addresses()}
	var err error
	if result.Peers, err = session.peers(result.LAN); err != nil {
		return SyncStatus{}, err
	}
	for _, expected := range session.project.Folders {
		var stats struct {
			State          string
			NeedTotalItems int
		}
		if err := session.api(http.MethodGet, "db/status?folder="+expected.ID, nil, &stats); err != nil {
			return SyncStatus{}, err
		}
		result.Folders = append(result.Folders, FolderStatus{Name: expected.Name, State: stats.State, Remaining: stats.NeedTotalItems})
		result.Remaining += stats.NeedTotalItems
	}
	for _, address := range result.LAN {
		result.Addresses = append(result.Addresses, net.JoinHostPort(address.IP, strconv.Itoa(session.port)))
	}
	return result, nil
}

func (engine *syncEngine) connectedPeers() ([]Peer, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return nil, nil
	}
	select {
	case <-engine.active.done:
		return nil, nil
	default:
		return engine.active.peers(lan.Addresses())
	}
}

func (engine *syncEngine) connectedWorkerDevices(projectID, manifestDir string) (map[string]bool, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	s := engine.active
	if s == nil || s.projectID != projectID || s.manifestDir != manifestDir {
		return nil, nil
	}
	select {
	case <-s.done:
		return nil, nil
	default:
	}
	peers, err := s.peers(lan.Addresses())
	if err != nil {
		return nil, err
	}
	connected := make(map[string]bool)
	for _, p := range peers {
		if p.Connected {
			connected[p.ID] = true
		}
	}
	return connected, nil
}

func (session *syncSession) peers(local []lan.Address) ([]Peer, error) {
	var links struct {
		Connections map[string]struct {
			Connected bool
			Type      string
			Address   string
		}
	}
	var devices []struct {
		DeviceID  string
		Name      string
		Addresses []string
	}
	if err := session.api(http.MethodGet, "system/connections", nil, &links); err != nil {
		return nil, err
	}
	if err := session.api(http.MethodGet, "config/devices", nil, &devices); err != nil {
		return nil, err
	}
	var peers []Peer
	for _, device := range devices {
		if device.DeviceID == session.deviceID {
			continue
		}
		link := links.Connections[device.DeviceID]
		peer := Peer{ID: device.DeviceID, Name: device.Name, DisplayName: session.peerDisplayName(device.DeviceID), Connected: link.Connected}
		if link.Connected && (link.Type == "tcp-client" || link.Type == "tcp-server") {
			if endpoint, err := netip.ParseAddrPort(link.Address); err == nil {
				peer.connectedIP = endpoint.Addr().Unmap().String()
			}
		}
		if len(device.Addresses) > 0 {
			peer.Address = device.Addresses[0]
		}
		peers = append(peers, peer)
	}
	session.identifyPeers(peers, local)
	return peers, nil
}

func (engine *syncEngine) pair(id, address string) error {
	return engine.pairFor(nil, id, address)
}

func (engine *syncEngine) pairFor(expected *syncSession, id, address string) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil || (expected != nil && session != expected) {
		return errors.New("먼저 동기화를 시작하세요")
	}
	id = strings.ToUpper(strings.TrimSpace(id))
	if !deviceIDPattern.MatchString(id) {
		return errors.New("상대 장치의 Device ID를 확인하세요")
	}
	endpoint, err := peerEndpoint(address, session.port)
	if err != nil {
		return err
	}
	if session.deviceID == id {
		return errors.New("다른 장치의 Device ID를 입력하세요")
	}

	// We include every configured device when we add future folders.
	// Commit the device and all current memberships in one config update.
	// A subsequent status refresh must not turn an approval back into a request.
	var config syncConfigRecord
	if err := session.api(http.MethodGet, "config", nil, &config); err != nil {
		return err
	}
	if err := session.addPeerToFolders(config, id); err != nil {
		return err
	}
	if err := config.setPeerAddress(session.deviceID, id, endpoint); err != nil {
		return err
	}
	return session.api(http.MethodPut, "config", config, nil)
}

// Preserve settings outside the fields we own, including large JSON integers.
type syncConfigRecord map[string]json.RawMessage

func (config syncConfigRecord) setPeerAddress(localID, id, endpoint string) error {
	var devices []syncConfigRecord
	if err := json.Unmarshal(config["devices"], &devices); err != nil {
		return err
	}
	var device syncConfigRecord
	var localFound bool
	for _, candidate := range devices {
		var current string
		if err := json.Unmarshal(candidate["deviceID"], &current); err != nil {
			return err
		}
		switch current {
		case localID:
			localFound = true
		case id:
			device = candidate
		}
	}
	if !localFound {
		return errors.New("Syncthing 기기 ID를 확인할 수 없습니다")
	}
	if device == nil {
		var defaults struct{ Device syncConfigRecord }
		if err := json.Unmarshal(config["defaults"], &defaults); err != nil {
			return err
		}
		device = defaults.Device
		if device == nil {
			return errors.New("Syncthing 기기 기본 설정을 읽을 수 없습니다")
		}
		device["deviceID"], _ = json.Marshal(id)
		devices = append(devices, device)
	}
	device["addresses"], _ = json.Marshal([]string{endpoint})
	var err error
	config["devices"], err = json.Marshal(devices)
	return err
}

func peerEndpoint(address string, defaultPort int) (string, error) {
	address = strings.TrimPrefix(strings.TrimSpace(address), "tcp://")
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		host, port = address, strconv.Itoa(defaultPort)
	}
	ip := net.ParseIP(host)
	portNumber, portErr := strconv.Atoi(port)
	if ip == nil || ip.To4() == nil || portErr != nil || portNumber < 1 || portNumber > 65535 {
		return "", errors.New("상대 PC의 IPv4 주소와 포트를 확인하세요")
	}
	return "tcp://" + net.JoinHostPort(host, port), nil
}

func (session *syncSession) addPeerToFolders(config syncConfigRecord, id string) error {
	if len(session.project.Folders) == 0 {
		return errors.New("공유할 프로젝트 폴더가 없습니다")
	}
	var folders []syncConfigRecord
	if err := json.Unmarshal(config["folders"], &folders); err != nil {
		return err
	}
	// Reject stale, missing or duplicated folders before granting access.
	expected := expectedSyncFolders(session.projectID, session.manifestDir, session.project.Folders)
	mismatch := errors.New("Syncthing의 공유 폴더가 프로젝트와 다릅니다. 프로젝트를 다시 여세요")
	if len(expected) != len(folders) {
		return mismatch
	}
	for _, folder := range folders {
		var folderID, path string
		if json.Unmarshal(folder["id"], &folderID) != nil || json.Unmarshal(folder["path"], &path) != nil ||
			!expected.matches(folderID, path) {
			return mismatch
		}
		// Shared paths were resolved when the session opened. A directory may
		// have disappeared or become a link since that check.
		if info, err := os.Lstat(path); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return mismatch
		}
		if folderID != session.projectID+"-manifest" {
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil || !expected.matches(folderID, resolved) {
				return mismatch
			}
		}
		delete(expected, folderID)
		var members []syncConfigRecord
		if err := json.Unmarshal(folder["devices"], &members); err != nil {
			return err
		}
		found := false
		for _, member := range members {
			var deviceID, password string
			if err := json.Unmarshal(member["deviceID"], &deviceID); err != nil {
				return err
			}
			if value, ok := member["encryptionPassword"]; ok && (json.Unmarshal(value, &password) != nil || password != "") {
				return errors.New("프로젝트 폴더가 별도 저장 암호화를 사용합니다")
			}
			found = found || deviceID == id
		}
		if !found {
			memberID, _ := json.Marshal(id)
			members = append(members, syncConfigRecord{"deviceID": memberID, "encryptionPassword": json.RawMessage(`""`)})
		}
		var err error
		folder["devices"], err = json.Marshal(members)
		if err != nil {
			return err
		}
	}
	var err error
	config["folders"], err = json.Marshal(folders)
	return err
}

func (engine *syncEngine) revoke(id string) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil || !deviceIDPattern.MatchString(id) {
		return errors.New("접근을 해제할 기기를 확인하세요")
	}
	if id == session.deviceID {
		return errors.New("이 PC의 접근 권한은 해제할 수 없습니다")
	}
	return session.api(http.MethodDelete, "config/devices/"+id, nil, nil)
}
