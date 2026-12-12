package desktop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const secretLimit = 16 << 10
const consentTime = 90 * time.Second

var secretName = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,95}$")

type secretOffer struct {
	Project, Folder, From, To, Name string
}

func (o secretOffer) valid() bool {
	return projects.ValidID(o.Project) && projects.ValidFolderID(o.Project, o.Folder) &&
		deviceIDPattern.MatchString(o.From) && deviceIDPattern.MatchString(o.To) && o.From != o.To && secretName.MatchString(o.Name)
}

// Nearby discovery keys identify a LAN endpoint, not a project member.
// Require both project identities to sign this exact TLS session and offer.
func (o secretOffer) proof(state *tls.ConnectionState, role string) []byte {
	data, _ := json.Marshal(o)
	binding, err := state.ExportKeyingMaterial("EXPORTER-SyncWorking-secret-v1-"+role, data, 32)
	if err != nil {
		return nil
	}
	return append([]byte("SyncWorking secret v1 "+role+"\x00"), binding...)
}

type secretPacket struct {
	Offer             secretOffer
	Sender, Recipient deviceSignature
	Expires           int64
	Value             []byte
}

func (p *secretPacket) acceptance(state *tls.ConnectionState) []byte {
	return p.Offer.proof(state, "receive-"+strconv.FormatInt(p.Expires, 10))
}

func validSecret(v []byte) bool {
	return len(v) > 0 && len(v) <= secretLimit && utf8.Valid(v) && !bytes.ContainsRune(v, 0)
}

// Keep both requests on one pinned connection. Never follow redirects or
// retry the value on another connection, even when the receipt is lost.
func deliverSecret(ctx context.Context, conn *tls.Conn, profile string, o secretOffer, load func() []byte) bool {
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(consentTime + 10*time.Second))
	state := conn.ConnectionState()
	packet := secretPacket{Offer: o}
	proof := o.proof(&state, "send")
	if proof == nil || packet.Sender.sign(profile, o.From, proof) != nil {
		return false
	}
	reader := bufio.NewReader(io.LimitReader(conn, 64<<10))
	post := func(path string) (*http.Response, error) {
		body, err := json.Marshal(packet)
		if err != nil {
			return nil, err
		}
		defer clear(body)
		req, err := http.NewRequest("POST", "https://"+conn.RemoteAddr().String()+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if err = req.Write(conn); err != nil {
			return nil, err
		}
		return http.ReadResponse(reader, req)
	}
	reply, err := post("/secret/offer")
	if err != nil {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(reply.Body, 32<<10))
	reply.Body.Close()
	var approval secretPacket
	if err != nil || reply.StatusCode != http.StatusOK || json.Unmarshal(data, &approval) != nil || approval.Offer != o {
		return false
	}
	proof = approval.acceptance(&state)
	if proof == nil || !approval.Recipient.verify(o.To, proof) || ctx.Err() != nil {
		return false
	}
	value := load()
	defer clear(value)
	if !validSecret(value) || ctx.Err() != nil {
		return false
	}
	packet.Recipient, packet.Expires, packet.Value = approval.Recipient, approval.Expires, value
	reply, err = post("/secret/store")
	if err != nil {
		return false
	}
	reply.Body.Close()
	return reply.StatusCode == http.StatusNoContent
}

type secretInbox struct {
	resolve func(secretOffer, string, string) (secretPeer, bool)
	approve func(secretOffer, secretPeer) bool
	store   func(secretOffer, []byte) error
}

func (box secretInbox) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /secret/offer", box.receive)
	mux.HandleFunc("POST /secret/store", box.receive)
}

func (box secretInbox) receive(w http.ResponseWriter, r *http.Request) {
	var p secretPacket
	if !decodeAgentBody(w, r, 80<<10, &p) || !p.Offer.valid() {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	defer clear(p.Value)
	o := p.Offer
	proof := o.proof(r.TLS, "send")
	if proof == nil || !p.Sender.verify(o.From, proof) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	nearby := directPeerID(r.TLS.PeerCertificates[0])
	peer, ok := box.resolve(o, nearby, ip)
	if err != nil || !ok {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.URL.Path == "/secret/offer" {
		box.accept(w, r, &p, peer)
		return
	}
	w.Header().Set("Connection", "close")
	proof = p.acceptance(r.TLS)
	if proof == nil || time.Now().Unix() >= p.Expires || !p.Recipient.verify(o.To, proof) || !validSecret(p.Value) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if box.store(o, p.Value) != nil {
		w.WriteHeader(http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (box secretInbox) accept(w http.ResponseWriter, r *http.Request, p *secretPacket, peer secretPeer) {
	o := p.Offer
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(consentTime + 5*time.Second))
	if p.Value != nil || !box.approve(o, peer) || r.Context().Err() != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	approval := secretPacket{Offer: o, Expires: time.Now().Add(10 * time.Second).Unix()}
	proof := approval.acceptance(r.TLS)
	if proof == nil || approval.Recipient.sign(peer.profile, o.To, proof) != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	writeAgentJSON(w, http.StatusOK, approval)
}
