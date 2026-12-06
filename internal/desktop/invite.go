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
	invitePort    = 22002
	codePrefix    = "SW2-"
	codeLifetime  = 10 * time.Minute
	maxCodeLength = 2048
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

type invitation struct {
	server           *http.Server
	timer            *time.Timer
	mu               sync.Mutex
	expires          time.Time
	project          projects.Project
	request          *AdmissionRequest
	decision         string
	direct           *SentInvitation
	engine           *syncEngine
	session          *syncSession
	approvalToken    string
	approvalAttempts int
}

type AdmissionRequest struct {
	DeviceID     string
	NearbyID     string `json:",omitempty"`
	Address      string
	Name         string
	RequiresCode bool
}

var (
	errAdmissionClosed = errors.New("참여가 거절됐거나 코드가 만료됐습니다. Manager에게 새 코드를 요청하세요")
	errCodeExpired     = errors.New("연결 코드가 만료됐습니다. Manager에게 새 코드를 요청하세요")
)

type joinRequest struct {
	Name     string
	Token    string
	DeviceID string
	SyncPort int
}

type InvitationResult struct {
	Code    string
	Expires int64
}

func createCertificate(expires time.Time) (tls.Certificate, string, error) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return issueCertificate(private, expires, x509.ExtKeyUsageServerAuth)
}

func issueCertificate(private crypto.Signer, expires time.Time, usage ...x509.ExtKeyUsage) (tls.Certificate, string, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, "", err
	}
	template := &x509.Certificate{
		SerialNumber: serial, NotBefore: time.Now().Add(-time.Minute), NotAfter: expires,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: usage,
	}
	certificate, err := x509.CreateCertificate(rand.Reader, template, template, private.Public(), private)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	digest := sha256.Sum256(certificate)
	return tls.Certificate{Certificate: [][]byte{certificate}, PrivateKey: private}, hex.EncodeToString(digest[:]), nil
}

func verifyInvitationPeer(usage x509.ExtKeyUsage, matchesPin func(*x509.Certificate) bool) func(tls.ConnectionState) error {
	return func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 {
			return errors.New("초대 연결에 상대 PC의 인증서가 없습니다")
		}
		leaf := state.PeerCertificates[0]
		if !matchesPin(leaf) {
			return errors.New("상대 PC의 인증서가 초대 정보와 일치하지 않습니다")
		}
		// Invitation certificates are self-signed and have no hostname. Trust only
		// the matched leaf and let X.509 check its validity, usage and extensions.
		roots := x509.NewCertPool()
		roots.AddCert(leaf)
		_, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}})
		return err
	}
}

func (engine *syncEngine) invite(host string, port int) (*invitation, InvitationResult, error) {
	return engine.makeInvitation(host, port, false)
}

func (engine *syncEngine) makeInvitation(host string, port int, verifyGuest bool) (*invitation, InvitationResult, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil || len(engine.active.project.Folders) == 0 || !lan.IsLocalIPv4(host) {
		return nil, InvitationResult{}, errors.New("공유를 시작하고 이 PC의 LAN 주소를 선택하세요")
	}
	session := engine.active
	var system struct{ MyID string }
	if err := session.api(http.MethodGet, "system/status", nil, &system); err != nil {
		return nil, InvitationResult{}, err
	}
	expires := time.Now().Add(codeLifetime)
	if verifyGuest {
		// Released inboxes check the ten-minute limit on their own clock, which
		// can lag the Manager's by up to one signed discovery window.
		expires = expires.Add(-lan.PresenceLifetime)
	}
	certificate, fingerprint, err := createCertificate(expires)
	if err != nil {
		return nil, InvitationResult{}, err
	}
	token := make([]byte, 24)
	if _, err := rand.Read(token); err != nil {
		return nil, InvitationResult{}, err
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, InvitationResult{}, fmt.Errorf("연결 코드용 TCP 포트를 열 수 없습니다: %w", err)
	}

	code := connectionCode{
		Host: host, InvitePort: listener.Addr().(*net.TCPAddr).Port, SyncPort: session.port,
		DeviceID: system.MyID, ProjectID: session.projectID,
		Token: base64.RawURLEncoding.EncodeToString(token), Fingerprint: fingerprint, Expires: expires.Unix(),
		VerifyGuest: verifyGuest,
	}
	active := &invitation{engine: engine, session: session, project: session.project.ForSharing(), expires: expires}
	if verifyGuest {
		active.approvalToken = code.Token
	}
	handler := http.NewServeMux()
	handler.HandleFunc("POST /decline", func(w http.ResponseWriter, r *http.Request) {
		var request joinRequest
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&request) != nil ||
			subtle.ConstantTimeCompare([]byte(code.Token), []byte(request.Token)) != 1 {
			http.Error(w, "Code unavailable", http.StatusForbidden)
			return
		}
		active.mu.Lock()
		defer active.mu.Unlock()
		if active.direct == nil || active.request != nil || active.decision != "" || time.Now().After(expires) {
			http.Error(w, "Code unavailable", http.StatusForbidden)
			return
		}
		active.decision = "denied"
		w.WriteHeader(http.StatusNoContent)
	})
	handler.HandleFunc("POST /join", func(w http.ResponseWriter, r *http.Request) {
		var request joinRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		if decoder.Decode(&request) != nil || !deviceIDPattern.MatchString(request.DeviceID) ||
			request.DeviceID == code.DeviceID || !projects.ValidLabel(request.Name) || request.SyncPort < 1 || request.SyncPort > 65535 {
			http.Error(w, "Invalid join request", http.StatusBadRequest)
			return
		}
		address, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "Invalid peer address", http.StatusBadRequest)
			return
		}
		active.mu.Lock()
		defer active.mu.Unlock()
		if time.Now().After(expires) || subtle.ConstantTimeCompare([]byte(code.Token), []byte(request.Token)) != 1 ||
			(active.request != nil && active.request.DeviceID != request.DeviceID) || active.decision == "denied" {
			http.Error(w, "Code unavailable", http.StatusForbidden)
			return
		}
		if active.request == nil {
			active.request = &AdmissionRequest{
				DeviceID: request.DeviceID, Address: net.JoinHostPort(address, strconv.Itoa(request.SyncPort)), Name: request.Name,
				RequiresCode: verifyGuest,
			}
			if active.direct != nil {
				active.request.NearbyID = active.direct.DeviceID
			}
		}
		if active.decision != "approved" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(active.project)
	})
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 12 * time.Second,
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519MLKEM768},
			Certificates: []tls.Certificate{certificate},
		},
	}
	active.server = server
	active.timer = time.AfterFunc(time.Until(expires), func() { _ = server.Close() })
	go func() { _ = server.Serve(tls.NewListener(listener, server.TLSConfig)) }()
	payload, _ := json.Marshal(code)
	return active, InvitationResult{Code: codePrefix + base64.RawURLEncoding.EncodeToString(payload), Expires: expires.Unix()}, nil
}

func (active *invitation) close() {
	if active == nil {
		return
	}
	active.timer.Stop()
	_ = active.server.Close()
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
	if code.expired() {
		return code, errCodeExpired
	}
	return code, nil
}

func (code connectionCode) expired() bool {
	return time.Now().Unix() >= code.Expires
}

func (active *invitation) pending() *AdmissionRequest {
	if active == nil {
		return nil
	}
	active.mu.Lock()
	defer active.mu.Unlock()
	if active.request == nil || active.decision != "" || time.Now().After(active.expires) {
		return nil
	}
	return active.request
}

func (active *invitation) sent() *SentInvitation {
	if active == nil {
		return nil
	}
	active.mu.Lock()
	defer active.mu.Unlock()
	if !active.waiting() || active.request != nil || active.direct == nil {
		return nil
	}
	return active.direct
}

// Call with active.mu held.
func (active *invitation) waiting() bool {
	return active.decision == "" && time.Now().Before(active.expires)
}

func (active *invitation) replace() error {
	if active == nil {
		return nil
	}
	active.mu.Lock()
	if active.waiting() && (active.direct != nil || active.request != nil) {
		active.mu.Unlock()
		return errors.New("보낸 초대를 취소하거나 참여 요청에 응답한 뒤 다시 시도하세요")
	}
	active.decision = "denied"
	active.mu.Unlock()
	active.close()
	return nil
}

func guestApprovalCode(token, deviceID string) string {
	key := hmac.New(sha256.New, []byte(token))
	key.Write([]byte("SyncWorking guest approval v1\n" + deviceID))
	number := binary.BigEndian.Uint64(key.Sum(nil)[:8]) % 100
	return fmt.Sprintf("%02d", number)
}

func (active *invitation) decide(id string, approve bool, supplied string) error {
	if active == nil {
		return errAdmissionClosed
	}
	active.mu.Lock()
	defer active.mu.Unlock()
	if active.request == nil || active.request.DeviceID != id || active.decision != "" || time.Now().After(active.expires) {
		return errAdmissionClosed
	}
	if approve {
		if active.approvalToken != "" {
			if len(supplied) != 2 || strings.IndexFunc(supplied, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
				return errors.New("상대 PC 화면의 두 자리 승인 코드를 입력하세요")
			}
			expected := guestApprovalCode(active.approvalToken, id)
			if subtle.ConstantTimeCompare([]byte(expected), []byte(supplied)) != 1 {
				active.approvalAttempts++
				if active.approvalAttempts >= 5 {
					active.decision = "denied"
					return errors.New("승인 코드가 5번 일치하지 않아 요청을 종료했습니다. 새 초대를 보내세요")
				}
				return errors.New("승인 코드가 일치하지 않습니다. 상대 PC 화면을 확인하세요")
			}
		}
		if _, err := active.engine.pairFor(active.session, id, active.request.Address); err != nil {
			return err
		}
		active.decision = "approved"
		if active.direct != nil {
			if err := active.session.writeNearbyTag(id, active.direct.DeviceID); err != nil {
				log.Printf("recording approved nearby device: %v", err)
			}
		}
	} else {
		active.decision = "denied"
	}
	return nil
}

func (active *invitation) block(id string) {
	if active == nil {
		return
	}
	active.mu.Lock()
	defer active.mu.Unlock()
	if active.request != nil && active.request.DeviceID == id {
		active.decision = "denied"
	}
}

func (code connectionCode) requestJoin(id, name string, port int) (*projects.Project, error) {
	if code.expired() {
		return nil, errAdmissionClosed
	}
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

func (code connectionCode) postAdmission(path string, request joinRequest) (*http.Response, error) {
	tlsConfig := &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.X25519MLKEM768},
		// VerifyConnection authenticates the temporary server with the fingerprint in the code.
		InsecureSkipVerify: true,
		VerifyConnection: verifyInvitationPeer(x509.ExtKeyUsageServerAuth, func(leaf *x509.Certificate) bool {
			hash := sha256.Sum256(leaf.Raw)
			return hex.EncodeToString(hash[:]) == code.Fingerprint
		}),
	}
	transport := &http.Transport{TLSClientConfig: tlsConfig, DisableKeepAlives: true}
	client := &http.Client{
		Timeout: 3 * time.Second, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	address := net.JoinHostPort(code.Host, strconv.Itoa(code.InvitePort))
	body, _ := json.Marshal(request)
	response, err := client.Post("https://"+address+"/"+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("상대 PC에 연결하지 못했습니다. 같은 LAN과 TCP %d 연결을 확인하세요: %w", code.InvitePort, err)
	}
	return response, nil
}
