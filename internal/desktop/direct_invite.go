package desktop

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const directInvitePort = 22256

type DirectInvitation struct {
	ID, Sender, SenderID, Project string
	Expires                       int64
	code                          string
	projectID                     string
}

type SentInvitation struct {
	Name, DeviceID string
	Expires        int64
}

type directOffer struct {
	Project, Code string
}

type directInbox struct {
	discovery *nearbyDiscovery
	cert      tls.Certificate
	server    *http.Server
	mu        sync.Mutex
	offers    []DirectInvitation
}

func startDirectInbox(discovery *nearbyDiscovery, d *Desktop) (*directInbox, error) {
	return listenDirectInbox(discovery, net.JoinHostPort("0.0.0.0", strconv.Itoa(directInvitePort)), d.registerSecretInbox)
}

func listenDirectInbox(discovery *nearbyDiscovery, address string, register ...func(*http.ServeMux)) (*directInbox, error) {
	cert, _, err := issueCertificate(discovery.key, time.Now().AddDate(10, 0, 0),
		x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		return nil, err
	}
	inbox := &directInbox{discovery: discovery, cert: cert}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /invite", inbox.receive)
	for _, add := range register {
		add(mux)
	}
	inbox.server = &http.Server{
		Addr:    listener.Addr().String(),
		Handler: mux, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second,
		MaxHeaderBytes: 4096,
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519MLKEM768},
			Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert,
			VerifyConnection: verifyPinnedPeer(x509.ExtKeyUsageClientAuth, func(leaf *x509.Certificate) bool {
				_, ok := inbox.senderFor(leaf)
				return ok
			}),
		},
	}
	go func() { _ = inbox.server.Serve(tls.NewListener(listener, inbox.server.TLSConfig)) }()
	return inbox, nil
}

func directPeerID(leaf *x509.Certificate) string {
	if key, ok := leaf.PublicKey.(ed25519.PublicKey); ok {
		return nearbyID(key)
	}
	return ""
}

func (d *nearbyDiscovery) directPeer(id string) (NearbyDevice, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	peer := d.online[id]
	return peer.device(id, time.Now()), peer.directAddress
}

func (inbox *directInbox) senderFor(leaf *x509.Certificate) (NearbyDevice, bool) {
	peer, _ := inbox.discovery.directPeer(directPeerID(leaf))
	return peer, peer.CanInvite
}

func (inbox *directInbox) receive(w http.ResponseWriter, r *http.Request) {
	// A verified connection can outlive the sender's signed LAN announcement.
	sender, ok := inbox.senderFor(r.TLS.PeerCertificates[0])
	if !ok {
		http.Error(w, "Sender unavailable", http.StatusForbidden)
		return
	}
	var offer directOffer
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&offer) != nil || !projects.ValidLabel(offer.Project) {
		http.Error(w, "Invalid invitation", http.StatusBadRequest)
		return
	}
	code, err := parseCode(offer.Code)
	source, _, sourceErr := net.SplitHostPort(r.RemoteAddr)
	now := time.Now()
	// The sender's clock can be ahead by the skew allowed for its signed LAN announcement.
	inboxDeadline := now.Add(codeLifetime)
	if err != nil || !code.VerifyGuest || sourceErr != nil || code.Host != source ||
		code.Expires > inboxDeadline.Add(lan.PresenceLifetime).Unix() {
		http.Error(w, "Invalid invitation endpoint", http.StatusBadRequest)
		return
	}
	key := sha256.Sum256([]byte(offer.Code))
	id := hex.EncodeToString(key[:])
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	inbox.expire(now.Unix())
	received := DirectInvitation{
		ID: id, Sender: sender.Name, SenderID: sender.ID, Project: offer.Project,
		Expires: min(code.Expires, inboxDeadline.Unix()),
		code:    offer.Code, projectID: code.ProjectID,
	}
	for i, existing := range inbox.offers {
		if existing.ID == id {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if existing.SenderID == sender.ID && existing.projectID == code.ProjectID {
			inbox.offers[i] = received
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	if len(inbox.offers) >= 16 {
		http.Error(w, "Inbox full", http.StatusTooManyRequests)
		return
	}
	inbox.offers = append(inbox.offers, received)
	w.WriteHeader(http.StatusNoContent)
}

func (inbox *directInbox) expire(now int64) {
	kept := inbox.offers[:0]
	for _, offer := range inbox.offers {
		if offer.Expires > now {
			kept = append(kept, offer)
		}
	}
	clear(inbox.offers[len(kept):])
	inbox.offers = kept
}

func (inbox *directInbox) list() []DirectInvitation {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	inbox.expire(time.Now().Unix())
	return append([]DirectInvitation(nil), inbox.offers...)
}

func (inbox *directInbox) dismiss(id string) {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	for i, offer := range inbox.offers {
		if offer.ID == id {
			copy(inbox.offers[i:], inbox.offers[i+1:])
			inbox.offers[len(inbox.offers)-1] = DirectInvitation{}
			inbox.offers = inbox.offers[:len(inbox.offers)-1]
			return
		}
	}
}

func (d *Desktop) SendDirectInvitation(projectID, peerID string) error {
	if d.nearby == nil || d.nearby.direct == nil {
		return errors.New("직접 초대를 사용할 수 없습니다")
	}
	peer, address := d.nearby.directPeer(peerID)
	if !peer.CanInvite || address == "" {
		return errors.New("상대 PC가 지금 직접 초대를 받을 수 없습니다")
	}
	ws := d.lookup(projectID)
	if ws == nil {
		return errors.New("먼저 프로젝트 동기화를 시작하세요")
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.active == nil || ws.active.Role != "host" {
		return errors.New("Manager는 동기화를 시작한 뒤 초대를 보낼 수 있습니다")
	}
	status, err := ws.engine.status()
	if err != nil {
		return err
	}
	if !status.Running {
		return errors.New("먼저 프로젝트 동기화를 시작하세요")
	}
	for _, member := range status.Peers {
		if member.NearbyID == peerID {
			return errors.New("이미 이 프로젝트에 참여 중인 기기입니다")
		}
	}
	if current := ws.invite; current != nil {
		current.mu.Lock()
		busy := current.waiting() && (current.direct != nil || current.request != nil)
		current.mu.Unlock()
		if busy {
			return errors.New("보낸 초대를 취소하거나 참여 요청에 응답한 뒤 다시 시도하세요")
		}
	}
	endpoint := net.JoinHostPort(address, strconv.Itoa(directInvitePort))
	conn, err := dialDirectInbox(endpoint, peer.ID, d.nearby.direct.cert)
	if err != nil {
		return errors.New("상대 PC에 연결할 수 없습니다. 상대가 Syncworking을 실행 중인지, LAN에서 TCP 22256을 사용할 수 있는지 확인하세요")
	}
	defer conn.Close()
	host := conn.LocalAddr().(*net.TCPAddr).IP.String()
	if err := ws.invite.replace(); err != nil {
		return err
	}
	ws.invite = nil
	active, result, err := ws.engine.makeInvitation(host, ws.invitationPort, true)
	if err != nil {
		return err
	}
	active.mu.Lock()
	active.direct = &SentInvitation{Name: peer.Name, DeviceID: peer.ID, Expires: result.Expires}
	active.mu.Unlock()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := deliverDirectOffer(conn, endpoint, directOffer{Project: ws.active.Project.Label(), Code: result.Code}); err != nil {
		active.close()
		return err
	}
	ws.invite = active
	return nil
}

func (d *Desktop) CancelDirectInvitation(projectID string) error {
	ws := d.lookup(projectID)
	if ws == nil {
		return nil
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	active := ws.invite
	if active == nil {
		return nil
	}
	active.mu.Lock()
	if active.direct == nil || !active.waiting() {
		active.mu.Unlock()
		return nil
	}
	if active.request != nil {
		active.mu.Unlock()
		return errors.New("상대가 이미 수락했습니다. 참여 요청에서 승인하거나 거절하세요")
	}
	active.decision = "denied"
	active.mu.Unlock()
	active.close()
	ws.invite = nil
	return nil
}

func dialDirectInbox(endpoint, id string, cert tls.Certificate) (*tls.Conn, error) {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519MLKEM768},
		Certificates:       []tls.Certificate{cert},
		InsecureSkipVerify: true, // Pin the recipient's public key to its signed LAN announcement.
		VerifyConnection: verifyPinnedPeer(x509.ExtKeyUsageServerAuth, func(leaf *x509.Certificate) bool {
			return id != "" && directPeerID(leaf) == id
		}),
	}
	return tls.DialWithDialer(&net.Dialer{Timeout: 4 * time.Second}, "tcp4", endpoint, cfg)
}

func deliverDirectOffer(conn net.Conn, endpoint string, offer directOffer) error {
	body, err := json.Marshal(offer)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(http.MethodPost, "https://"+endpoint+"/invite", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Close = true
	if err := request.Write(conn); err != nil {
		return errors.New("상대 PC로 초대를 보내지 못했습니다")
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), request)
	if err != nil {
		return errors.New("상대 PC의 응답을 받지 못했습니다")
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusBadRequest:
		return errors.New("상대 PC가 초대 정보를 확인할 수 없습니다. 두 PC의 시간과 LAN 연결을 확인한 뒤 다시 초대하세요")
	case http.StatusForbidden:
		return errors.New("상대 PC의 주변 기기 목록에 이 PC가 표시되면 다시 초대하세요")
	case http.StatusTooManyRequests:
		return errors.New("상대 PC의 받은 초대가 가득 찼습니다. 상대 PC에서 받은 초대를 처리한 뒤 다시 보내세요")
	default:
		return fmt.Errorf("상대 PC가 연결을 완료하지 못했습니다 (HTTP %d)", response.StatusCode)
	}
}

func (d *Desktop) RespondDirectInvitation(id string, accept bool, binary string) (string, error) {
	if d.nearby == nil || d.nearby.direct == nil {
		return "", errors.New("직접 초대를 사용할 수 없습니다")
	}
	inbox := d.nearby.direct
	for _, offer := range inbox.list() {
		if offer.ID == id {
			if !accept {
				inbox.dismiss(id)
				if code, err := parseCode(offer.code); err == nil {
					if response, err := code.postAdmission("decline", joinRequest{Token: code.Token}); err == nil {
						response.Body.Close()
					}
				}
				return "", nil
			}
			projectID, err := d.Join(offer.code, binary)
			if err == nil {
				inbox.dismiss(id)
			}
			return projectID, err
		}
	}
	if !accept {
		return "", nil
	}
	return "", errors.New("초대가 만료됐습니다")
}
