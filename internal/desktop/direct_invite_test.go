package desktop

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestDirectOfferFitsReleasedInboxDeadline(t *testing.T) {
	deviceID := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/system/ping" {
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	project, err := projects.New("Linked folder", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	engine := &syncEngine{active: &syncSession{url: api.URL, client: api.Client(), deviceID: deviceID, project: project, projectID: project.ID, port: 22001}}
	issued := time.Now()
	active, result, err := engine.makeInvitation("127.0.0.1", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	defer active.close()
	code, err := parseCode(result.Code)
	if err != nil || code.DeviceID != deviceID || !code.VerifyGuest || code.Expires != result.Expires || code.Expires != active.expires.Unix() {
		t.Fatalf("inconsistent direct invitation: %v", err)
	}
	// Released inboxes compare this timestamp with their own ten-minute deadline.
	earliest := issued.Add(codeLifetime - lan.PresenceLifetime).Unix()
	latest := time.Now().Add(-lan.PresenceLifetime).Add(codeLifetime).Unix()
	if code.Expires < earliest || code.Expires > latest {
		t.Fatal("offer falls outside the released inbox's acceptance window")
	}
}

func TestCancelDirectInvitationPreservesPendingAdmission(t *testing.T) {
	now := time.Now()
	active := &invitation{
		timer: time.NewTimer(time.Minute), server: &http.Server{}, expires: now.Add(time.Minute),
		direct: &SentInvitation{Name: "5080PC", Expires: now.Add(time.Minute).Unix()},
	}
	defer active.close()
	ws := &App{invite: active}
	d := &Desktop{sessions: map[string]*App{"project": ws}}
	if got := active.sent(); got == nil || got.Name != "5080PC" {
		t.Fatalf("sent invitation missing: %+v", got)
	}
	if err := active.replace(); err == nil {
		t.Fatal("replaced an invitation awaiting a response")
	}
	active.request = &AdmissionRequest{DeviceID: "guest"}
	if active.sent() != nil || active.pending() == nil {
		t.Fatal("pending request did not take precedence over the sent invitation")
	}
	if err := d.CancelDirectInvitation("project"); err == nil {
		t.Fatal("cancelled an invitation after the guest requested admission")
	}
	active.request = nil
	if err := d.CancelDirectInvitation("project"); err != nil || ws.invite != nil || active.sent() != nil {
		t.Fatalf("invitation remained after cancellation: %v", err)
	}
}

func TestDirectAdmissionRequiresGuestApprovalCode(t *testing.T) {
	active := &invitation{
		expires: time.Now().Add(time.Minute), engine: &syncEngine{},
		request: &AdmissionRequest{DeviceID: "guest"}, approvalToken: "test token",
	}
	valid := guestApprovalCode(active.approvalToken, "guest")
	if len(valid) != 2 {
		t.Fatalf("expected a two-digit approval code, got %q", valid)
	}
	wrong := "99"
	if valid == wrong {
		wrong = "00"
	}
	for _, invalid := range []string{"", "7", "123456"} {
		if err := active.decide("guest", true, invalid); err == nil || !strings.Contains(err.Error(), "두 자리") {
			t.Fatalf("approval with invalid format %q reached pairing: %v", invalid, err)
		}
	}
	if err := active.decide("guest", true, wrong); err == nil || !strings.Contains(err.Error(), "일치하지") {
		t.Fatalf("wrong code reached pairing: %v", err)
	}
	if err := active.decide("guest", true, valid); err == nil || err.Error() != "먼저 동기화를 시작하세요" {
		t.Fatalf("correct code did not reach pairing: %v", err)
	}
	for range 4 {
		_ = active.decide("guest", true, wrong)
	}
	if active.decision != "denied" || active.pending() != nil {
		t.Fatal("request was not closed after five incorrect attempts")
	}
}

func TestDirectInviteDeliversOnlyToDiscoveredIdentity(t *testing.T) {
	recipient, err := newNearbyDiscovery(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sender, err := newNearbyDiscovery(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	inbox, err := listenDirectInbox(recipient, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer inbox.server.Close()
	cert, _, err := issueCertificate(sender.key, now.Add(time.Hour), x509.ExtKeyUsageClientAuth)
	if err != nil {
		t.Fatal(err)
	}
	address := inbox.server.Addr
	if conn, err := dialDirectInbox(address, sender.self.ID, cert); err == nil {
		conn.Close()
		t.Fatal("connected despite a mismatched recipient ID")
	}
	code := connectionCode{
		Host: "127.0.0.1", InvitePort: 22257, SyncPort: 22001,
		DeviceID:  strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-"),
		ProjectID: strings.Repeat("a", 32), Fingerprint: strings.Repeat("b", 64),
		Token: base64.RawURLEncoding.EncodeToString(make([]byte, 24)), Expires: now.Add(5 * time.Minute).Unix(),
		VerifyGuest: true,
	}
	send := func(clientCert tls.Certificate) error {
		raw, err := json.Marshal(code)
		if err != nil {
			return err
		}
		conn, err := dialDirectInbox(address, recipient.self.ID, clientCert)
		if err != nil {
			return err
		}
		defer conn.Close()
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		return deliverDirectOffer(conn, address, directOffer{Project: "프로젝트", Code: codePrefix + base64.RawURLEncoding.EncodeToString(raw)})
	}
	if err := send(cert); err == nil || len(inbox.list()) != 0 {
		t.Fatal("accepted an invitation from an undiscovered sender")
	}
	lan.ReadPresence(sender.announcement(now, directCapability), func(fields []string) {
		recipient.acceptFrom(fields, now, "127.0.0.1")
	})
	if peer, address := recipient.directPeer(sender.self.ID); !peer.CanInvite || address != "127.0.0.1" {
		t.Fatal("signed direct invitation capability was not discovered")
	}
	code.Host = "127.0.0.2"
	if err := send(cert); err == nil || len(inbox.list()) != 0 {
		t.Fatal("accepted a code for a different host")
	}
	code.Host = "127.0.0.1"
	code.Expires = time.Now().Add(codeLifetime + time.Minute).Unix()
	if err := send(cert); err == nil || !strings.Contains(err.Error(), "다시 초대") || len(inbox.list()) != 0 {
		t.Fatalf("expected a rejected invitation and retry guidance for excessive clock skew, got %v", err)
	}
	code.Expires = time.Now().Add(5 * time.Minute).Unix()
	if err := send(cert); err != nil {
		t.Fatal(err)
	}
	if got := inbox.list(); len(got) != 1 || got[0].Expires != code.Expires {
		t.Fatal("did not preserve the original expiration of a shorter invitation")
	}
	// A newly issued ten-minute invitation from a PC whose clock is five seconds ahead.
	localDeadline := time.Now().Add(codeLifetime)
	code.Expires = localDeadline.Add(5 * time.Second).Unix()
	for range 2 {
		if err := send(cert); err != nil {
			t.Fatalf("could not deliver a fresh invitation with a small clock difference: %v", err)
		}
	}
	offers := inbox.list()
	if len(offers) != 1 || offers[0].Project != "프로젝트" || offers[0].SenderID != sender.self.ID {
		t.Fatalf("unexpected inbox contents: %+v", offers)
	}
	if expires := offers[0].Expires; expires < localDeadline.Unix() || expires > time.Now().Add(codeLifetime).Unix() {
		t.Fatalf("expected the fresh invitation to expire after ten local minutes, got %v", time.Unix(expires, 0))
	}
	raw, err := json.Marshal(offers)
	if err != nil || strings.Contains(string(raw), codePrefix) {
		t.Fatal("inbox exposed the invitation code")
	}
	inbox.dismiss(offers[0].ID)
	for _, tc := range []struct {
		name    string
		expires time.Time
		usage   x509.ExtKeyUsage
	}{
		{"expired sender", now.Add(-30 * time.Second), x509.ExtKeyUsageClientAuth},
		{"server-only sender", now.Add(time.Hour), x509.ExtKeyUsageServerAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clientCert, _, err := issueCertificate(sender.key, tc.expires, tc.usage)
			if err != nil {
				t.Fatal(err)
			}
			if err := send(clientCert); err == nil || len(inbox.list()) != 0 {
				t.Fatal("accepted an invalid sender certificate")
			}
		})
	}
}
