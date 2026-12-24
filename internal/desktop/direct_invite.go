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
	"slices"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const directInvitePort = 22256

// DirectInvitation is an entry of the inbox. One that ended stays listed for a
// while, so that it does not vanish without an explanation.
type DirectInvitation struct {
	ID, Sender, SenderID, Project string
	Expires                       int64  // On this PC's clock. After a withdrawal, when that happened.
	Ended                         string // "expired" or "withdrawn"
	NameConflict                  bool
	code                          string
	projectID                     string
	source                        string
}

type SentInvitation struct {
	Name, DeviceID string
	Expires        int64
	Outcome        string // "declined" or "expired" once the recipient cannot accept any more, or "unanswered" here.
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

func listenDirectInbox(discovery *nearbyDiscovery, address string, register ...func(*http.ServeMux)) (*directInbox, error) {
	cert, _, err := issueCertificate(discovery.key, x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth)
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
	mux.HandleFunc("POST /withdraw", inbox.withdraw)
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
			// The handshake proves the sender's key. Each handler decides about
			// the sender, because it can still answer with a reason.
			VerifyConnection: verifyPinnedPeer(x509.ExtKeyUsageClientAuth, func(leaf *x509.Certificate) bool {
				return directPeerID(leaf) != ""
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

// directPeer returns a PC that announces an inbox, and the address of that inbox.
func (d *nearbyDiscovery) directPeer(id string) (NearbyDevice, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	peer := d.online[id]
	return peer.device(id, time.Now()), peer.inbox
}

func offerID(code string) string {
	digest := sha256.Sum256([]byte(code))
	return hex.EncodeToString(digest[:])
}

func (inbox *directInbox) receive(w http.ResponseWriter, r *http.Request) {
	sender, _ := inbox.discovery.directPeer(directPeerID(r.TLS.PeerCertificates[0]))
	if !sender.CanInvite {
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
	if err != nil || !code.VerifyGuest || sourceErr != nil || code.Host != source {
		http.Error(w, "Invalid invitation endpoint", http.StatusBadRequest)
		return
	}
	received := DirectInvitation{
		ID: offerID(offer.Code), Sender: sender.Name, SenderID: sender.ID, Project: offer.Project,
		// A code is delivered as soon as it exists. Count its time here instead
		// of comparing the clocks of two PCs.
		Expires: time.Now().Add(codeLifetime - lan.PresenceLifetime).Unix(),
		code:    offer.Code, projectID: code.ProjectID, source: source,
	}
	if !inbox.add(received) {
		http.Error(w, "Inbox full", http.StatusTooManyRequests)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// add keeps room for every sender. One device can create any number of
// identities, so its address counts as well.
func (inbox *directInbox) add(received DirectInvitation) bool {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	inbox.expire(time.Now())
	if slices.ContainsFunc(inbox.offers, func(offer DirectInvitation) bool { return offer.ID == received.ID }) {
		return true
	}
	sameSender := func(offer DirectInvitation) bool {
		return offer.SenderID == received.SenderID || offer.source == received.source
	}
	// A new invitation replaces its sender's previous one to the same project
	// and those that ended.
	kept := slices.DeleteFunc(slices.Clone(inbox.offers), func(offer DirectInvitation) bool {
		return sameSender(offer) && (offer.Ended != "" || offer.SenderID == received.SenderID && offer.projectID == received.projectID)
	})
	var open, fromSender int
	for _, offer := range kept {
		if offer.Ended == "" {
			open++
			if sameSender(offer) {
				fromSender++
			}
		}
	}
	if open >= 16 || fromSender >= 3 {
		return false
	}
	inbox.offers = append(kept, received)
	return true
}

func (inbox *directInbox) withdraw(w http.ResponseWriter, r *http.Request) {
	var offer directOffer
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&offer) != nil {
		http.Error(w, "Invalid invitation", http.StatusBadRequest)
		return
	}
	id := offerID(offer.Code)
	if received, _ := inbox.find(id); received.SenderID == directPeerID(r.TLS.PeerCertificates[0]) {
		inbox.markWithdrawn(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

// expire marks invitations whose time is over and drops those that ended ten
// minutes ago. Call with inbox.mu held.
func (inbox *directInbox) expire(now time.Time) {
	inbox.offers = slices.DeleteFunc(inbox.offers, func(offer DirectInvitation) bool {
		return offer.Expires <= now.Add(-codeLifetime).Unix()
	})
	for i := range inbox.offers {
		if offer := &inbox.offers[i]; offer.Ended == "" && offer.Expires <= now.Unix() {
			offer.Ended = "expired"
		}
	}
}

func (inbox *directInbox) list() []DirectInvitation {
	inbox.mu.Lock()
	inbox.expire(time.Now())
	offers := slices.Clone(inbox.offers)
	inbox.mu.Unlock()
	for i := range offers {
		offers[i].NameConflict = inbox.discovery.nameConflict(offers[i].SenderID, offers[i].Sender)
	}
	return offers
}

func (inbox *directInbox) find(id string) (DirectInvitation, bool) {
	for _, offer := range inbox.list() {
		if offer.ID == id {
			return offer, true
		}
	}
	return DirectInvitation{}, false
}

func (inbox *directInbox) markWithdrawn(id string) {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	for i := range inbox.offers {
		if offer := &inbox.offers[i]; offer.ID == id && offer.Ended == "" {
			offer.Ended, offer.Expires = "withdrawn", time.Now().Unix()
		}
	}
}

func (inbox *directInbox) dismiss(id string) {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	inbox.offers = slices.DeleteFunc(inbox.offers, func(offer DirectInvitation) bool { return offer.ID == id })
}

func (d *Desktop) SendDirectInvitation(projectID, peerID string) error {
	if d.nearby == nil {
		return errInboxUnavailable
	}
	ws := d.lookup(projectID)
	if ws == nil {
		return errSyncStopped
	}
	project, err := ws.reserveInvitation(peerID)
	if err != nil {
		return err
	}
	defer ws.invite.setSending(false)
	peer, conn, err := d.nearby.connect(peerID)
	if err != nil {
		return err
	}
	defer conn.Close()
	ws.mu.Lock()
	entry, err := ws.newInvitation(conn.LocalAddr().(*net.TCPAddr).IP.String(), &SentInvitation{Name: peer.Name, DeviceID: peer.ID})
	ws.mu.Unlock()
	if err != nil {
		return err
	}
	// The previous invitation stays valid until this one has arrived.
	if err := deliverDirectOffer(conn, "invite", directOffer{Project: project, Code: entry.code.String()}); err != nil {
		ws.invite.discard(entry)
		return err
	}
	if err := ws.invite.show(entry); err != nil {
		go d.nearby.withdraw(entry)
		return err
	}
	return nil
}

// reserveInvitation checks that a nearby PC can be invited and keeps other
// invitations away until the delivery is over.
func (app *App) reserveInvitation(peerID string) (project string, err error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.active == nil || !app.active.CanManage() {
		return "", errors.New("Manager는 동기화를 시작한 뒤 초대를 보낼 수 있습니다")
	}
	peers, err := app.engine.connectedPeers()
	if err != nil {
		return "", err
	}
	for _, member := range peers {
		// A member that disconnected the project stays registered here until it
		// is revoked. Inviting it again lets it return.
		if member.NearbyID == peerID && member.Connected {
			return "", errAlreadyInProject
		}
	}
	if app.invite.busy() {
		return "", errInvitationPending
	}
	app.invite.setSending(true)
	return app.active.Project.Label(), nil
}

// CancelDirectInvitation also dismisses an invitation that has ended.
func (d *Desktop) CancelDirectInvitation(projectID string) error {
	ws := d.lookup(projectID)
	if ws == nil {
		return nil
	}
	return ws.cancelInvitation()
}

func (app *App) cancelInvitation() error {
	entry, err := app.invite.cancel()
	if entry != nil && app.engine.nearby != nil {
		go app.engine.nearby.withdraw(entry)
	}
	return err
}

// cancel takes the direct invitation, or how the last one ended, off display. It
// returns the entry if the recipient still sees it as open.
func (a *admissions) cancel() (*invitation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	entry := a.current
	if entry == nil || entry.direct == nil && !entry.unanswered() {
		return nil, nil
	}
	open := entry.waiting()
	if open && entry.request != nil {
		return nil, errors.New("상대가 이미 수락했습니다. 참여 요청에서 승인하거나 거절하세요")
	}
	a.current = nil
	if !open {
		return nil, nil
	}
	entry.decision = "denied"
	return entry, nil
}

var errInboxUnavailable = errors.New("직접 초대를 사용할 수 없습니다")

// connect opens an authenticated connection to the inbox of a nearby PC.
func (d *nearbyDiscovery) connect(peerID string) (NearbyDevice, *tls.Conn, error) {
	inbox := d.direct.Load()
	if inbox == nil {
		return NearbyDevice{}, nil, errInboxUnavailable
	}
	peer, endpoint := d.directPeer(peerID)
	if !peer.CanInvite {
		return peer, nil, errors.New("상대 PC가 지금 직접 초대를 받을 수 없습니다")
	}
	conn, err := dialDirectInbox(endpoint, peer.ID, inbox.cert)
	if err != nil {
		return peer, nil, errors.New("상대 PC에 연결할 수 없습니다. 상대가 Syncworking을 실행 중인지, LAN에서 TCP 22256을 사용할 수 있는지 확인하세요")
	}
	return peer, conn, nil
}

// withdraw tells the recipient that an invitation is void. The Manager refuses
// its code in any case, so a failure does no harm.
func (d *nearbyDiscovery) withdraw(entry *invitation) {
	if _, conn, err := d.connect(entry.direct.DeviceID); err == nil {
		defer conn.Close()
		_ = deliverDirectOffer(conn, "withdraw", directOffer{Code: entry.code.String()})
	}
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

func deliverDirectOffer(conn net.Conn, path string, offer directOffer) error {
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	body, err := json.Marshal(offer)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(http.MethodPost, "https://"+conn.RemoteAddr().String()+"/"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Close = true
	if err := request.Write(conn); err != nil {
		return errors.New("상대 PC로 초대를 보내지 못했습니다")
	}
	errUndiscovered := errors.New("상대 PC의 주변 기기 목록에 이 PC가 표시되면 다시 초대하세요")
	response, err := http.ReadResponse(bufio.NewReader(conn), request)
	if err != nil {
		// Versions up to v1.0.13 refuse an unknown sender during the handshake.
		var refused *net.OpError
		if errors.As(err, &refused) && refused.Op == "remote error" {
			return errUndiscovered
		}
		return errors.New("상대 PC의 응답을 받지 못했습니다")
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusBadRequest:
		return errors.New("상대 PC가 초대 정보를 확인할 수 없습니다. 두 PC의 시간과 LAN 연결을 확인한 뒤 다시 초대하세요")
	case http.StatusForbidden:
		return errUndiscovered
	case http.StatusTooManyRequests:
		return errors.New("상대 PC의 받은 초대가 가득 찼습니다. 상대 PC에서 받은 초대를 처리한 뒤 다시 보내세요")
	default:
		return fmt.Errorf("상대 PC가 연결을 완료하지 못했습니다 (HTTP %d)", response.StatusCode)
	}
}

// receivedInvitation returns an invitation that can still be accepted.
func (d *Desktop) receivedInvitation(id string) (*directInbox, DirectInvitation, error) {
	if d.nearby == nil || d.nearby.direct.Load() == nil {
		return nil, DirectInvitation{}, errInboxUnavailable
	}
	inbox := d.nearby.direct.Load()
	offer, found := inbox.find(id)
	if offer.Ended == "withdrawn" {
		return inbox, offer, errors.New("상대가 초대를 취소했습니다")
	}
	if !found || offer.Ended != "" {
		return inbox, offer, errInviteExpired
	}
	return inbox, offer, nil
}

func (d *Desktop) RespondDirectInvitation(id string, accept bool, binary string) (string, error) {
	inbox, offer, err := d.receivedInvitation(id)
	if inbox == nil {
		return "", err
	}
	if !accept {
		inbox.dismiss(id)
		if err == nil {
			if code, err := parseCode(offer.code); err == nil {
				go code.decline("")
			}
		}
		return "", nil
	}
	if err != nil {
		return "", err
	}
	projectID, err := d.join(projects.DefaultSpaceID, offer.code, binary, offer.Project)
	inbox.accepted(id, err)
	return projectID, err
}

// accepted removes an invitation that led to a request. One that the sender
// closed stays listed with that reason.
func (inbox *directInbox) accepted(id string, err error) {
	if err == nil {
		inbox.dismiss(id)
	} else if errors.Is(err, errAdmissionClosed) {
		inbox.markWithdrawn(id)
	}
}
