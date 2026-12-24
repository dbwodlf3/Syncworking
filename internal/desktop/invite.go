package desktop

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const (
	codePrefix    = "SW2-"
	codeLifetime  = 10 * time.Minute
	maxCodeLength = 2048
	listLifetime  = 10 * time.Minute // To send the files of a large project.
)

type connectionCode struct {
	Host        string
	InvitePort  int
	SyncPort    int
	DeviceID    string
	ProjectID   string
	Token       string
	Fingerprint string
	Expires     int64
	VerifyGuest bool `json:",omitempty"`
}

// An invitation admits one device. The lock of its admissions guards it.
type invitation struct {
	code             connectionCode
	expires          time.Time
	direct           *SentInvitation // Set for a nearby PC, which shows an approval code.
	guest            string          // The device that asked first.
	request          *AdmissionRequest
	decision         string // The Manager's "approved" or "denied", or the guest's "declined".
	approvalAttempts int
	fetched          bool
}

// admissions serves every invitation of a running project at one port. An
// approved guest can still fetch the project while the Manager invites the next.
type admissions struct {
	mu          sync.Mutex
	session     *syncSession
	project     projects.Project
	entries     map[[sha256.Size]byte]*invitation // By token digest, so that a lookup reveals nothing.
	current     *invitation                       // The one that the Manager sees.
	sending     bool                              // A direct invitation is on its way.
	server      *http.Server
	fingerprint string
	ports       map[string]int // The open port of each address.
}

type AdmissionRequest struct {
	DeviceID     string
	NearbyID     string `json:",omitempty"`
	Address      string
	Name         string
	RequiresCode bool
}

var (
	errAdmissionClosed   = errors.New("참여가 거절됐거나 코드를 더 이상 쓸 수 없습니다. Manager에게 새 코드를 요청하세요")
	errCodeExpired       = errors.New("연결 코드가 만료됐습니다. Manager에게 새 코드를 요청하세요")
	errInvitationPending = errors.New("보낸 초대를 취소하거나 참여 요청에 응답한 뒤 다시 시도하세요")
	errRequestEnded      = errors.New("참여 요청이 취소됐거나 만료됐습니다. 다시 초대하세요")
)

// unreachableError tells people what to check. Its cause only suits the log.
type unreachableError struct {
	port  int
	cause error
}

func (err unreachableError) Error() string {
	return fmt.Sprintf("상대 PC에 연결하지 못했습니다. 초대가 취소되지 않았는지, 상대 PC에서 프로젝트가 실행 중인지, LAN에서 TCP %d에 연결할 수 있는지 확인하세요", err.port)
}

type joinRequest struct {
	Name     string
	Token    string
	DeviceID string
	SyncPort int
	Items    map[string][]string `json:",omitempty"` // By folder.
}

type InvitationResult struct {
	Code    string
	Expires int64
}

func createCertificate() (tls.Certificate, string, error) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return issueCertificate(private, x509.ExtKeyUsageServerAuth)
}

func issueCertificate(private crypto.Signer, usage ...x509.ExtKeyUsage) (tls.Certificate, string, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, "", err
	}
	template := &x509.Certificate{
		SerialNumber: serial,
		// The peer knows this exact certificate or its key. Released versions
		// also compare the dates with their own clock, which may be wrong.
		NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: usage,
	}
	certificate, err := x509.CreateCertificate(rand.Reader, template, template, private.Public(), private)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	digest := sha256.Sum256(certificate)
	return tls.Certificate{Certificate: [][]byte{certificate}, PrivateKey: private}, hex.EncodeToString(digest[:]), nil
}

// newInvitation prepares an invitation that the Manager does not see yet.
// Call with app.mu held.
func (app *App) newInvitation(host string, direct *SentInvitation) (*invitation, error) {
	session, project, err := app.engine.sharedProject()
	if err != nil {
		return nil, err
	}
	if !lan.IsLocalIPv4(host) {
		return nil, errors.New("이 PC의 LAN 주소를 다시 선택하세요")
	}
	return app.invite.add(session, project, host, app.invitationPort, direct)
}

func (engine *syncEngine) sharedProject() (*syncSession, projects.Project, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil {
		return nil, projects.Project{}, errSyncStopped
	}
	if len(session.project.Folders) == 0 {
		return nil, projects.Project{}, errors.New("공유할 프로젝트 폴더가 없습니다")
	}
	return session, session.project.ForSharing(), session.api(http.MethodGet, "system/ping", nil, nil)
}

func (a *admissions) add(session *syncSession, project projects.Project, host string, port int, direct *SentInvitation) (*invitation, error) {
	token := make([]byte, 24)
	if _, err := rand.Read(token); err != nil {
		return nil, err
	}
	expires := time.Now().Add(codeLifetime)
	if direct != nil {
		// Released inboxes check the ten-minute limit on their own clock, which
		// can lag the Manager's by up to one signed discovery window.
		expires = expires.Add(-lan.PresenceLifetime)
		direct.Expires = expires.Unix()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	port, err := a.listen(host, port)
	if err != nil {
		return nil, err
	}
	entry := &invitation{expires: expires, direct: direct, code: connectionCode{
		Host: host, InvitePort: port, SyncPort: session.port,
		DeviceID: session.deviceID, ProjectID: session.projectID,
		Token: base64.RawURLEncoding.EncodeToString(token), Fingerprint: a.fingerprint, Expires: expires.Unix(),
		VerifyGuest: direct != nil,
	}}
	a.session, a.project = session, project
	a.entries[tokenDigest(entry.code.Token)] = entry
	return entry, nil
}

func tokenDigest(token string) [sha256.Size]byte {
	return sha256.Sum256([]byte(token))
}

// listen returns the port that accepts requests at host. Call with a.mu held.
func (a *admissions) listen(host string, port int) (int, error) {
	if a.server == nil {
		certificate, fingerprint, err := createCertificate()
		if err != nil {
			return 0, err
		}
		handler := http.NewServeMux()
		handler.HandleFunc("POST /join", a.join)
		handler.HandleFunc("POST /files", a.files)
		handler.HandleFunc("POST /decline", a.decline)
		a.server = &http.Server{
			Handler: handler, ReadHeaderTimeout: peerLimit, ReadTimeout: 5 * time.Second, WriteTimeout: 12 * time.Second,
			TLSConfig: &tls.Config{
				MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519MLKEM768},
				Certificates: []tls.Certificate{certificate},
				ClientAuth:   tls.RequestClientCert, // For files. The other requests come without one.
			},
		}
		a.fingerprint, a.ports, a.entries = fingerprint, make(map[string]int), make(map[[sha256.Size]byte]*invitation)
	}
	if open := a.ports[host]; open != 0 {
		return open, nil
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return 0, fmt.Errorf("연결 코드용 TCP 포트를 열 수 없습니다: %w", err)
	}
	server, ports := a.server, a.ports
	ports[host] = listener.Addr().(*net.TCPAddr).Port
	go func() {
		_ = server.Serve(tls.NewListener(listener, server.TLSConfig))
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(ports, host)
	}()
	return ports[host], nil
}

func (a *admissions) join(w http.ResponseWriter, r *http.Request) {
	var request joinRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	if decoder.Decode(&request) != nil || !deviceIDPattern.MatchString(request.DeviceID) ||
		!projects.ValidLabel(request.Name) || request.SyncPort < 1 || request.SyncPort > 65535 {
		http.Error(w, "Invalid join request", http.StatusBadRequest)
		return
	}
	address, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		http.Error(w, "Invalid peer address", http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	entry := a.entries[tokenDigest(request.Token)]
	if entry == nil || request.DeviceID == entry.code.DeviceID || !entry.openTo(request.DeviceID) ||
		entry.decision != "approved" && !entry.waiting() {
		http.Error(w, "Code unavailable", http.StatusForbidden)
		return
	}
	if entry.request == nil {
		entry.guest = request.DeviceID
		entry.request = &AdmissionRequest{
			DeviceID: request.DeviceID, Address: net.JoinHostPort(address, strconv.Itoa(request.SyncPort)), Name: request.Name,
			RequiresCode: entry.direct != nil,
		}
		if entry.direct != nil {
			entry.request.NearbyID = entry.direct.DeviceID
		}
	}
	// A member can accept an invitation after it only stopped the project or
	// lost the connection. It was approved before.
	if entry.decision == "" && a.session.hasMember(request.DeviceID, address) {
		entry.decision = "approved"
	}
	if entry.decision != "approved" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	// The reply can get lost, or the guest can fail to save the project.
	// Leave it time to ask again.
	entry.fetched = true
	entry.keep(time.Minute)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(announcedProject(a.project))
}

// files tells an approved PC which files the project has, by folder. A PC that
// already has the project counts those that it would delete; see
// unsentDeletions. The list is null for a folder that is unavailable here. If
// the request names items, the answer only has these, with their versions.
// Everybody can know the ID of a device, so the PC has to prove its identity.
func (a *admissions) files(w http.ResponseWriter, r *http.Request) {
	var request joinRequest
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&request)
	a.mu.Lock()
	entry, session, folders := a.entries[tokenDigest(request.Token)], a.session, a.project.Folders
	allowed := err == nil && entry != nil && entry.decision == "approved" && entry.guest != "" && entry.guest == provenDevice(r)
	if allowed {
		// It can ask again after a long scan, or once a person has answered.
		entry.keep(time.Hour)
	}
	a.mu.Unlock()
	if !allowed {
		http.Error(w, "Code unavailable", http.StatusForbidden)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(listLifetime))
	files := make(map[string][]listedItem)
	for _, folder := range folders {
		var items []listedItem
		var err error
		if request.Items != nil {
			items, err = session.versions(folder.ID, request.Items[folder.ID])
		} else if err = session.load("db/browse?folder="+folder.ID, &items); err != nil {
			items = nil
		}
		if err != nil {
			log.Printf("listing the files of folder %s for another PC: %v", folder.ID, err)
		}
		files[folder.ID] = items
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(files)
}

// provenDevice returns the ID of the device whose certificate and private key the
// client has used for this connection.
func provenDevice(r *http.Request) string {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return ""
	}
	return activityDeviceID(r.TLS.PeerCertificates[0].Raw)
}

// decline serves a recipient that turns down a direct invitation and a guest
// that stops waiting for approval. The recipient does not name its device, even
// if an earlier request of it got through. Only it knows the token.
func (a *admissions) decline(w http.ResponseWriter, r *http.Request) {
	var request joinRequest
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&request)
	a.mu.Lock()
	defer a.mu.Unlock()
	entry := a.entries[tokenDigest(request.Token)]
	if err != nil || entry == nil || !entry.waiting() ||
		!entry.openTo(request.DeviceID) && !(entry.direct != nil && request.DeviceID == "") {
		http.Error(w, "Code unavailable", http.StatusForbidden)
		return
	}
	if entry.direct != nil {
		entry.decision = "declined"
	}
	entry.request = nil // The same device can use a connection code again.
	w.WriteHeader(http.StatusNoContent)
}

// prune ends invitations that no guest can use any more, and the server with
// the last one.
func (a *admissions) prune() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for token, entry := range a.entries {
		if time.Now().After(entry.expires) && (entry.decision != "approved" || entry.fetched) {
			delete(a.entries, token)
		}
	}
	if len(a.entries) == 0 {
		a.closeServer()
	}
}

func (a *admissions) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries, a.current = nil, nil
	a.closeServer()
}

func (a *admissions) closeServer() {
	if a.server != nil {
		_ = a.server.Close()
		a.server = nil
	}
}

// show makes entry the invitation that the Manager sees. It drops the entry if
// the project has stopped meanwhile, or if another PC has asked to join with
// the previous code and needs an answer first.
func (a *admissions) show(entry *invitation) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	token := tokenDigest(entry.code.Token)
	if a.entries[token] != entry {
		return errSyncStopped
	}
	if a.current != nil && a.current.waiting() && a.current.request != nil {
		delete(a.entries, token)
		return errInvitationPending
	}
	if a.current != nil && a.current.decision == "" {
		a.current.decision = "denied" // A new code replaces an unused one.
	}
	a.current = entry
	return nil
}

func (a *admissions) discard(entry *invitation) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.entries, tokenDigest(entry.code.Token))
}

// busy reports an invitation that the Manager has to settle before the next.
func (a *admissions) busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	current := a.current
	return a.sending || current != nil && current.waiting() && (current.direct != nil || current.request != nil)
}

// setSending keeps other invitations away while a direct one is on its way.
func (a *admissions) setSending(sending bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sending = sending
}

func (a *admissions) pending() *AdmissionRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == nil || !a.current.waiting() {
		return nil
	}
	return a.current.request
}

// openCode returns the connection code that was issued last, until a PC has
// used it. An expired one stays, so that the page can say so.
func (a *admissions) openCode() *InvitationResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == nil || a.current.direct != nil || a.current.guest != "" || a.current.decision != "" {
		return nil
	}
	return a.current.result()
}

// sent returns the direct invitation until its recipient asks to join, or how
// it ended until the Manager dismisses it. A request that nobody answered in
// time leaves such a trace too, also if it came with a connection code.
func (a *admissions) sent() *SentInvitation {
	a.mu.Lock()
	defer a.mu.Unlock()
	current := a.current
	if current == nil || current.direct == nil && !current.unanswered() {
		return nil
	}
	if current.unanswered() {
		guest := current.request
		return &SentInvitation{Name: guest.Name, DeviceID: guest.NearbyID, Expires: current.expires.Unix(), Outcome: "unanswered"}
	}
	sent := *current.direct
	switch {
	case current.decision == "declined":
		sent.Outcome = "declined"
	case current.decision != "" || current.request != nil:
		return nil
	case !current.waiting():
		sent.Outcome = "expired"
	}
	return &sent
}

func (entry *invitation) result() *InvitationResult {
	return &InvitationResult{Code: entry.code.String(), Expires: entry.code.Expires}
}

// openTo keeps a code for the first device that used it. The Manager compares
// the ID of that device, so another one never takes its place in the request.
func (entry *invitation) openTo(deviceID string) bool {
	return entry.guest == "" || entry.guest == deviceID
}

// keep leaves an approved guest at least this much time to ask again.
func (entry *invitation) keep(limit time.Duration) {
	if until := time.Now().Add(limit); until.After(entry.expires) {
		entry.expires = until
	}
}

func (entry *invitation) waiting() bool {
	return entry.decision == "" && time.Now().Before(entry.expires)
}

func (entry *invitation) unanswered() bool {
	return entry.request != nil && entry.decision == "" && !entry.waiting()
}

func guestApprovalCode(token, deviceID string) string {
	key := hmac.New(sha256.New, []byte(token))
	key.Write([]byte("SyncWorking guest approval v1\n" + deviceID))
	number := binary.BigEndian.Uint64(key.Sum(nil)[:8]) % 100
	return fmt.Sprintf("%02d", number)
}

func (entry *invitation) checkApprovalCode(supplied string) error {
	if len(supplied) != 2 || strings.IndexFunc(supplied, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return errors.New("상대 PC 화면의 두 자리 승인 코드를 입력하세요")
	}
	expected := guestApprovalCode(entry.code.Token, entry.request.DeviceID)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(supplied)) == 1 {
		return nil
	}
	entry.approvalAttempts++
	if entry.approvalAttempts >= 5 {
		entry.decision = "denied"
		return errors.New("승인 코드가 5번 일치하지 않아 요청을 종료했습니다. 새 초대를 보내세요")
	}
	return errors.New("승인 코드가 일치하지 않습니다. 상대 PC 화면을 확인하세요")
}

func (a *admissions) decide(engine *syncEngine, id string, approve bool, supplied string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	entry := a.current
	if entry == nil || !entry.waiting() || entry.request == nil || entry.request.DeviceID != id {
		return errRequestEnded
	}
	if !approve {
		entry.decision = "denied"
		return nil
	}
	if entry.direct != nil {
		if err := entry.checkApprovalCode(supplied); err != nil {
			return err
		}
	}
	if err := engine.pairFor(a.session, id, entry.request.Address); err != nil {
		return err
	}
	entry.decision = "approved"
	if entry.direct != nil {
		if err := a.session.writeNearbyTag(id, entry.direct.DeviceID); err != nil {
			log.Printf("recording approved nearby device: %v", err)
		}
	}
	return nil
}

func (a *admissions) block(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, entry := range a.entries {
		if entry.guest == id {
			entry.decision = "denied"
		}
	}
}

// String returns the text that a person or a direct invitation passes on.
func (code connectionCode) String() string {
	payload, _ := json.Marshal(code)
	return codePrefix + base64.RawURLEncoding.EncodeToString(payload)
}

func parseCode(input string) (connectionCode, error) {
	var code connectionCode
	invalid := errors.New("연결 코드가 올바르지 않습니다")
	raw := strings.TrimSpace(input)
	if !strings.HasPrefix(raw, codePrefix) || len(raw) > maxCodeLength {
		return code, invalid
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(raw, codePrefix))
	if err != nil || json.Unmarshal(data, &code) != nil {
		return code, invalid
	}
	fingerprint, fpErr := hex.DecodeString(code.Fingerprint)
	token, tokenErr := base64.RawURLEncoding.DecodeString(code.Token)
	if net.ParseIP(code.Host).To4() == nil || !deviceIDPattern.MatchString(code.DeviceID) ||
		!projects.ValidID(code.ProjectID) || fpErr != nil || len(fingerprint) != sha256.Size ||
		tokenErr != nil || len(token) != 24 || code.InvitePort < 1 || code.InvitePort > 65535 ||
		code.SyncPort < 1 || code.SyncPort > 65535 {
		return code, invalid
	}
	return code, nil
}

func (code connectionCode) requestJoin(id, name string, port int) (*projects.Project, error) {
	response, err := code.postAdmission("join", joinRequest{Token: code.Token, DeviceID: id, SyncPort: port, Name: name})
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusAccepted:
		return nil, nil
	case http.StatusOK:
		var project projects.Project
		if err := json.NewDecoder(io.LimitReader(response.Body, 32768)).Decode(&project); err != nil {
			return nil, err
		}
		if project.ID != code.ProjectID {
			return nil, errors.New("승인된 프로젝트의 ID가 연결 코드와 다릅니다")
		}
		if err := project.Validate(); err != nil {
			return nil, err
		}
		return &project, nil
	case http.StatusForbidden:
		return nil, errAdmissionClosed
	default:
		return nil, fmt.Errorf("상대 PC가 연결을 완료하지 못했습니다 (HTTP %d)", response.StatusCode)
	}
}

// requestFiles asks the Manager that approved this PC which files the project
// has there, or for the versions of some items. An earlier version has no
// answer. The identity is that of the engine.
func (code connectionCode) requestFiles(identity tls.Certificate, items map[string][]string) (map[string][]listedItem, error) {
	response, err := code.postAdmission("files", joinRequest{Token: code.Token, Items: items}, identity)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		log.Printf("the inviting PC does not list its files: %s", response.Status)
		return nil, nil
	}
	files := make(map[string][]listedItem)
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<30)).Decode(&files); err != nil {
		return nil, unreachableError{code.InvitePort, err}
	}
	return files, nil
}

// reach only checks the connection. The server answers any other path with an
// error.
func (code connectionCode) reach() error {
	response, err := code.postAdmission("", joinRequest{})
	if err != nil {
		return err
	}
	return response.Body.Close()
}

// decline tells the Manager that this PC will not join. Without it the
// invitation simply expires, so a failure does no harm.
func (code connectionCode) decline(id string) {
	if response, err := code.postAdmission("decline", joinRequest{Token: code.Token, DeviceID: id}); err == nil {
		response.Body.Close()
	}
}

// Another PC that needs longer for an answer cannot be reached at the moment.
var peerLimit = 3 * time.Second

func (code connectionCode) postAdmission(path string, request joinRequest, identity ...tls.Certificate) (*http.Response, error) {
	tlsConfig := &tls.Config{
		Certificates:     identity,
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.X25519MLKEM768},
		// VerifyConnection authenticates the temporary server with the fingerprint in the code.
		InsecureSkipVerify: true,
		VerifyConnection: verifyPinnedPeer(x509.ExtKeyUsageServerAuth, func(leaf *x509.Certificate) bool {
			hash := sha256.Sum256(leaf.Raw)
			return hex.EncodeToString(hash[:]) == code.Fingerprint
		}),
	}
	limit := peerLimit
	transport := &http.Transport{
		TLSClientConfig: tlsConfig, DisableKeepAlives: true,
		DialContext: (&net.Dialer{Timeout: limit}).DialContext, TLSHandshakeTimeout: limit,
	}
	if path == "files" {
		limit = listLifetime
	}
	client := &http.Client{
		Timeout: limit, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	address := net.JoinHostPort(code.Host, strconv.Itoa(code.InvitePort))
	body, _ := json.Marshal(request)
	response, err := client.Post("https://"+address+"/"+path, "application/json", bytes.NewReader(body))
	switch {
	case err == nil:
		return response, nil
	case errors.Is(err, errPeerMismatch):
		return nil, errAdmissionClosed // The Manager has started another server since.
	case time.Now().Unix() >= code.Expires:
		// The Manager alone ends a code. This clock only explains its silence.
		return nil, errCodeExpired
	default:
		return nil, unreachableError{code.InvitePort, err}
	}
}
