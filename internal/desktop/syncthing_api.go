package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

var deviceIDPattern = regexp.MustCompile("^" + projects.DeviceIDFormat + "$")

type SyncStatus struct {
	Running   bool           `json:"running"`
	Starting  bool           `json:"starting,omitempty"`
	DeviceID  string         `json:"deviceId"`
	Addresses []string       `json:"addresses"`
	LAN       []lan.Address  `json:"lan"`
	Peers     []Peer         `json:"peers"`
	Folders   []FolderStatus `json:"folders"`
	Remaining int            `json:"remaining"`
	Error     string         `json:"error"`
}

type FolderStatus struct {
	ID        string
	Name      string
	State     string // idle, scanning, syncing, error, missing or unrecognized.
	Remaining int
	Error     string `json:",omitempty"` // What keeps the folder from being complete.
	Warning   string `json:",omitempty"` // What delays its changes.
	sequence  int64  // See DesktopState.
}

type Peer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName,omitempty"`
	Address     string `json:"address"`
	Connected   bool   `json:"connected"`
	LastSeen    int64  `json:"lastSeen,omitempty"`    // When a device that is away was connected last.
	Manager     bool   `json:"manager,omitempty"`     // This device admitted this PC.
	NeedsInvite bool   `json:"needsInvite,omitempty"` // It stays paused until it approves this PC.
	NearbyID    string `json:"nearbyId,omitempty"`
	Replaced    bool   `json:"replaced,omitempty"` // Its PC joined again and is connected as another device.
	DirectLAN   bool   `json:"directLan,omitempty"`
	SSHPort     uint16 `json:"sshPort,omitempty"`
	SSHRequest  bool   `json:"sshRequest,omitempty"`
	signIn      string // The ID of this request.
	SSHApproved bool   `json:"sshApproved,omitempty"`
	connectedIP string
	confirmed   bool // It is connected and shares this project; see connections.
	paused      bool
}

const (
	pollLimit  = 1500 * time.Millisecond
	applyLimit = time.Minute
)

// api calls the local engine. A read gives up quickly, because callers poll
// and hold the project's lock. A change waits, because abandoning it would
// report a failure for something that the engine still completes.
func (session *syncSession) api(method, endpoint string, data, output any) error {
	limit := max(pollLimit, session.apiTimeout)
	if method != http.MethodGet {
		limit = applyLimit
	}
	if !startsFolders(method, endpoint) {
		return session.request(limit, method, endpoint, data, output)
	}
	applied, answer := session.settings.change(), make(chan error, 1)
	go func() {
		err := session.request(scanLimit, method, endpoint, data, nil)
		applied()
		answer <- err
	}()
	select {
	case err := <-answer:
		return err
	case <-time.After(limit):
		return engineError{context.DeadlineExceeded}
	}
}

// startsFolders tells whether the engine starts folders again for a change to
// its settings. It does not for the address of a device or its pause.
func startsFolders(method, endpoint string) bool {
	switch {
	case method == http.MethodGet:
		return false
	case strings.HasPrefix(endpoint, "config/devices/"):
		return method == http.MethodDelete
	}
	return endpoint == "config" || strings.HasPrefix(endpoint, "config/folders")
}

// load reads configuration that a pending change depends on.
func (session *syncSession) load(endpoint string, output any) error {
	return session.request(applyLimit, http.MethodGet, endpoint, nil, output)
}

// engineError hides the engine's own words, which name a local address, but
// keeps the cause for callers that can wait for a busy engine.
type engineError struct{ cause error }

func (err engineError) Error() string {
	return "동기화 엔진이 응답하지 않습니다. 잠시 후 다시 시도하세요"
}

func (err engineError) Unwrap() error { return err.cause }

func engineBusy(err error) bool { return errors.Is(err, context.DeadlineExceeded) }

// engineStatus is an answer that reports a failure.
type engineStatus int

func (status engineStatus) Error() string {
	return fmt.Sprintf("Syncthing API %d: %s", int(status), http.StatusText(int(status)))
}

func (session *syncSession) request(limit time.Duration, method, endpoint string, data, output any) error {
	if session.client == nil {
		return errors.New("Syncthing 제어 연결이 없습니다")
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	var body io.Reader
	if data != nil {
		payload, err := json.Marshal(data)
		if err != nil {
			return err
		}
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, session.url+"/rest/"+endpoint, body)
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
		return engineError{err}
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		// Engine errors may echo configuration, including control credentials.
		// Only return a locally generated description to the UI and API clients.
		return engineStatus(response.StatusCode)
	}
	if output == nil {
		return nil
	}
	if err := json.NewDecoder(response.Body).Decode(output); err != nil {
		return engineError{err}
	}
	return nil
}

func (engine *syncEngine) status() (SyncStatus, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return SyncStatus{}, nil
	}
	if engine.active.exited() {
		engine.active = nil
		return SyncStatus{}, nil
	}
	return engine.active.status()
}

func (session *syncSession) status() (SyncStatus, error) {
	result := SyncStatus{Running: true, DeviceID: session.deviceID, LAN: lan.Addresses()}
	var err error
	if result.Peers, err = session.peers(result.LAN); err != nil {
		return SyncStatus{}, err
	}
	if result.Folders, err = session.folderStatuses(); err != nil {
		return SyncStatus{}, err
	}
	for _, folder := range result.Folders {
		result.Remaining += folder.Remaining
	}
	for _, address := range result.LAN {
		result.Addresses = append(result.Addresses, net.JoinHostPort(address.IP, strconv.Itoa(session.port)))
	}
	return result, nil
}

func (engine *syncEngine) connectedPeers() ([]Peer, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil || engine.active.exited() {
		return nil, nil
	}
	return engine.active.peers(lan.Addresses())
}

func (engine *syncEngine) connectedWorkerDevices(projectID, manifestDir string) (map[string]bool, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	s := engine.active
	if s == nil || s.projectID != projectID || s.manifestDir != manifestDir || s.exited() {
		return nil, nil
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

// connection is the engine's link to a device.
type connection struct {
	Connected bool
	Type      string
	Address   string
	confirmed bool
}

// directIP returns the address of a device that is connected without a relay.
func (link connection) directIP() string {
	if link.Connected && (link.Type == "tcp-client" || link.Type == "tcp-server") {
		if endpoint, err := netip.ParseAddrPort(link.Address); err == nil {
			return endpoint.Addr().Unmap().String()
		}
	}
	return ""
}

// connections returns the links by device. A PC that removed this one accepts
// a connection every few seconds and closes it again without naming any folder.
// That does not count as connected. An engine that is too busy to tell leaves
// the link unconfirmed.
func (session *syncSession) connections() (map[string]connection, error) {
	var links struct{ Connections map[string]connection }
	if err := session.api(http.MethodGet, "system/connections", nil, &links); err != nil {
		return nil, err
	}
	for id, link := range links.Connections {
		if !link.Connected {
			continue
		}
		var completion struct{ RemoteState string }
		err := session.api(http.MethodGet, "db/completion?folder="+session.projectID+"-manifest&device="+id, nil, &completion)
		if engineBusy(err) {
			break
		}
		link.Connected = err != nil || completion.RemoteState != "unknown"
		link.confirmed = err == nil && link.Connected
		links.Connections[id] = link
	}
	return links.Connections, nil
}

// hasMember reports whether an approved device is connected from an address.
// Its certificate proves the ID that a join request only claims.
func (session *syncSession) hasMember(deviceID, address string) bool {
	links, err := session.connections()
	link := links[deviceID]
	return err == nil && link.confirmed && link.directIP() == address
}

func (session *syncSession) peers(local []lan.Address) ([]Peer, error) {
	var devices []struct {
		DeviceID  string
		Name      string
		Addresses []string
		Paused    bool
	}
	links, err := session.connections()
	if err != nil {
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
		link := links[device.DeviceID]
		peer := Peer{
			ID: device.DeviceID, Name: device.Name, DisplayName: session.peerDisplayName(device.DeviceID),
			Connected: link.Connected, confirmed: link.confirmed, connectedIP: link.directIP(), paused: device.Paused,
		}
		if len(device.Addresses) > 0 {
			peer.Address = device.Addresses[0]
		}
		peers = append(peers, peer)
	}
	session.identifyPeers(peers, local)
	markReplaced(peers)
	session.addLastSeen(peers)
	return peers, nil
}

// markReplaced finds the old device of a PC that joined again, which stays
// registered until somebody revokes its access.
func markReplaced(peers []Peer) {
	here := make(map[string]bool)
	for _, peer := range peers {
		if peer.Connected && peer.NearbyID != "" {
			here[peer.NearbyID] = true
		}
	}
	for i, peer := range peers {
		peers[i].Replaced = !peer.Connected && here[peer.NearbyID]
	}
}

// lastingLink tells a connection from the attempts of this PC to reach a device
// that no longer accepts it. The engine counts such a device as seen each time.
const lastingLink = 10 // Seconds.

// addLastSeen tells for how long a device has been away. Without the engine's
// answer the page only says that it is not connected.
func (session *syncSession) addLastSeen(peers []Peer) {
	if !slices.ContainsFunc(peers, func(peer Peer) bool { return !peer.Connected }) {
		return
	}
	var seen map[string]struct {
		LastSeen                time.Time
		LastConnectionDurationS float64
	}
	if session.api(http.MethodGet, "stats/device", nil, &seen) != nil {
		return
	}
	for i, peer := range peers {
		if last := seen[peer.ID]; !peer.Connected && last.LastSeen.Unix() > 0 && last.LastConnectionDurationS >= lastingLink {
			peers[i].LastSeen = last.LastSeen.Unix()
		}
	}
}

func (engine *syncEngine) pair(id, address string) error {
	return engine.pairFor(nil, id, address)
}

// follow pairs with a Manager and removes every other device in one change, so
// an interruption cannot leave this PC with two Managers.
func (engine *syncEngine) follow(id, address string) error {
	return engine.changePeers(nil, id, address, true)
}

func (engine *syncEngine) pairFor(expected *syncSession, id, address string) error {
	return engine.changePeers(expected, id, address, false)
}

// pause keeps a device from connecting until this PC pairs with it again.
func (engine *syncEngine) pause(id string) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return errSyncStopped
	}
	return engine.active.api(http.MethodPatch, "config/devices/"+id, map[string]bool{"paused": true}, nil)
}

func (engine *syncEngine) changePeers(expected *syncSession, id, address string, removeOthers bool) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil || (expected != nil && session != expected) {
		return errSyncStopped
	}
	id = strings.ToUpper(strings.TrimSpace(id))
	if !deviceIDPattern.MatchString(id) {
		return errors.New("상대 기기의 기기 ID를 확인하세요")
	}
	endpoint, err := peerEndpoint(address, session.port)
	if err != nil {
		return err
	}
	if session.deviceID == id {
		return errors.New("다른 기기의 기기 ID를 입력하세요")
	}

	// We include every configured device when we add future folders.
	// Commit the device and all current memberships in one config update.
	// A subsequent status refresh must not turn an approval back into a request.
	var config syncConfigRecord
	if err := session.load("config", &config); err != nil {
		return err
	}
	if err := session.addPeerToFolders(config, id); err != nil {
		return err
	}
	if err := config.setPeerAddress(session.deviceID, id, endpoint); err != nil {
		return err
	}
	if removeOthers {
		if err := config.keepDevices(session.deviceID, id); err != nil {
			return err
		}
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
	device["paused"] = json.RawMessage("false")
	var err error
	config["devices"], err = json.Marshal(devices)
	return err
}

// Syncthing also drops the removed devices from its folders.
func (config syncConfigRecord) keepDevices(ids ...string) error {
	var devices []syncConfigRecord
	if err := json.Unmarshal(config["devices"], &devices); err != nil {
		return err
	}
	var kept []syncConfigRecord
	for _, device := range devices {
		var id string
		if err := json.Unmarshal(device["deviceID"], &id); err != nil {
			return err
		}
		if slices.Contains(ids, id) {
			kept = append(kept, device)
		}
	}
	var err error
	config["devices"], err = json.Marshal(kept)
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
	expected := sharedFolders{folders: session.project.Folders, unavailable: session.unavailable}.paths(session.projectID, session.manifestDir)
	mismatch := errors.New("Syncthing의 공유 폴더가 프로젝트와 다릅니다. 프로젝트를 다시 여세요")
	for _, folder := range folders {
		var folderID string
		if json.Unmarshal(folder["id"], &folderID) != nil {
			return mismatch
		}
		// A paused folder shares nothing until its directory passes these checks.
		if session.unavailable[folderID] == "" || !folder.paused() {
			path, err := folder.path()
			if err != nil || !expected.matches(folderID, path) {
				return mismatch
			}
			// Shared paths were resolved when the session opened. A directory may
			// have disappeared or become a link since that check.
			if info, err := os.Stat(path); err != nil || !info.IsDir() {
				return mismatch
			}
			if folderID != session.projectID+"-manifest" {
				if resolved, err := realpath.ResolveKeepingDrive(path); err != nil || resolved != expected[folderID] {
					return mismatch
				}
			}
			delete(expected, folderID)
		}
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
	if len(expected) != 0 {
		return mismatch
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
