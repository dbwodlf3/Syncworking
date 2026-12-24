package desktop

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func testDiscovery(t *testing.T) *nearbyDiscovery {
	t.Helper()
	discovery, err := newNearbyDiscovery(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return discovery
}

func openTestInbox(t *testing.T, discovery *nearbyDiscovery) *directInbox {
	t.Helper()
	if err := discovery.openInbox("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	inbox := discovery.direct.Load()
	t.Cleanup(func() { inbox.server.Close() })
	return inbox
}

// discover delivers an announcement of sender, whose test inbox has its own port.
func discover(receiver, sender *nearbyDiscovery) {
	now := time.Now()
	lan.ReadPresence(sender.announcement(now, directCapability), func(fields []string) { receiver.acceptFrom(fields, now, "127.0.0.1") })
	receiver.mu.Lock()
	defer receiver.mu.Unlock()
	if inbox := sender.direct.Load(); inbox != nil {
		presence := receiver.online[sender.self.ID]
		presence.inbox = inbox.server.Addr
		receiver.online[sender.self.ID] = presence
	}
}

// invitingPCs returns a Manager and a recipient that see each other nearby.
func invitingPCs(t *testing.T) (*Desktop, *App, *Desktop) {
	t.Helper()
	host, recipient := testManager(t), testDesktop(t)
	host.engine.nearby, recipient.nearby = testDiscovery(t), testDiscovery(t)
	manager := &Desktop{nearby: host.engine.nearby, sessions: map[string]*App{host.active.ID: host}}
	openTestInbox(t, manager.nearby)
	openTestInbox(t, recipient.nearby)
	discover(manager.nearby, recipient.nearby)
	discover(recipient.nearby, manager.nearby)
	return manager, host, recipient
}

func TestDirectOfferFitsReleasedInboxDeadline(t *testing.T) {
	host := testManager(t)
	issued := time.Now()
	sent := &SentInvitation{}
	entry, err := host.newInvitation("127.0.0.1", sent)
	if err != nil {
		t.Fatal(err)
	}
	code, err := parseCode(entry.code.String())
	if err != nil || code != entry.code || code.DeviceID != testDeviceID("A") || !code.VerifyGuest || code.Expires != sent.Expires || code.Expires != entry.expires.Unix() {
		t.Fatalf("inconsistent direct invitation: %v", err)
	}
	// Released inboxes compare this timestamp with their own ten-minute deadline.
	earliest := issued.Add(codeLifetime - lan.PresenceLifetime).Unix()
	latest := time.Now().Add(-lan.PresenceLifetime).Add(codeLifetime).Unix()
	if code.Expires < earliest || code.Expires > latest {
		t.Fatal("offer falls outside the released inbox's acceptance window")
	}
}

func TestDirectInvitationOutcomes(t *testing.T) {
	manager, host, recipient := invitingPCs(t)
	id, peer := host.active.ID, recipient.nearby.self.ID
	send := func() DirectInvitation {
		t.Helper()
		if err := manager.SendDirectInvitation(id, peer); err != nil {
			t.Fatal(err)
		}
		offers := recipient.Nearby().Invitations
		if len(offers) != 1 || offers[0].Ended != "" || offers[0].Project != "Example" || offers[0].SenderID != manager.nearby.self.ID {
			t.Fatalf("received invitations: %+v", offers)
		}
		if sent := host.invite.sent(); sent == nil || sent.Outcome != "" || sent.DeviceID != peer {
			t.Fatalf("sent invitation: %+v", sent)
		}
		return offers[0]
	}
	outcome := func(want string) {
		t.Helper()
		awaitPeerFor(t, 5*time.Second, "the outcome "+want, func() bool {
			sent := host.invite.sent()
			return sent != nil && sent.Outcome == want && sent.DeviceID == peer
		})
	}

	offer := send()
	if _, err := host.CreateCode("127.0.0.1"); !errors.Is(err, errInvitationPending) {
		t.Fatal("a code replaced an open invitation", err)
	}
	if err := manager.SendDirectInvitation(id, peer); !errors.Is(err, errInvitationPending) {
		t.Fatal("sent a second invitation", err)
	}
	if err := manager.CancelDirectInvitation(id); err != nil || host.invite.sent() != nil {
		t.Fatal("cancelled invitation is still shown", err)
	}
	awaitPeerFor(t, 5*time.Second, "the withdrawal", func() bool {
		offers := recipient.Nearby().Invitations
		return len(offers) == 1 && offers[0].Ended == "withdrawn"
	})
	if _, err := recipient.RespondDirectInvitation(offer.ID, true, ""); err == nil || !strings.Contains(err.Error(), "취소") {
		t.Fatal("accepted a withdrawn invitation", err)
	}

	received := func() connectionCode {
		t.Helper()
		code, err := parseCode(recipient.nearby.direct.Load().offers[0].code)
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	for _, asked := range []bool{false, true} {
		offer = send() // It takes the place of the one that ended.
		if asked {
			// The recipient accepted first, but the reply got lost.
			if _, err := received().requestJoin(testDeviceID("B"), "Studio", 22001); err != nil || host.invite.pending() == nil {
				t.Fatal("no request", err)
			}
		}
		if _, err := recipient.RespondDirectInvitation(offer.ID, false, ""); err != nil || len(recipient.Nearby().Invitations) != 0 {
			t.Fatal("declined invitation is still listed", err)
		}
		outcome("declined")
	}
	code := createTestCode(t, host) // Only an open invitation has to be settled first.
	if host.invite.sent() != nil {
		t.Fatal("a new code left the old outcome")
	}
	presence := manager.nearby.online[peer]
	reachable := presence.inbox
	presence.inbox = "127.0.0.1:1"
	manager.nearby.online[peer] = presence
	if err := manager.SendDirectInvitation(id, peer); err == nil {
		t.Fatal("delivered to a PC that does not answer")
	}
	if _, err := code.requestJoin(testDeviceID("B"), "Studio", 22001); err != nil {
		t.Fatal("a failed delivery ended the code on display", err)
	}
	if _, err := host.DecideGuest(testDeviceID("B"), false); err != nil {
		t.Fatal(err)
	}

	// Another PC can use the code on display while an invitation is on its way.
	presence.inbox = reachable
	manager.nearby.online[peer] = presence
	code = createTestCode(t, host)
	inbox := recipient.nearby.direct.Load().server
	deliver := inbox.Handler
	ask := sync.OnceValue(func() error {
		_, err := code.requestJoin(testDeviceID("B"), "Studio", 22001)
		return err
	})
	inbox.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := ask(); err != nil {
			t.Error(err)
		}
		deliver.ServeHTTP(w, r)
	})
	if err := manager.SendDirectInvitation(id, peer); !errors.Is(err, errInvitationPending) {
		t.Fatal("replaced a request that needs an answer", err)
	}
	if request := host.invite.pending(); request == nil || request.DeviceID != testDeviceID("B") {
		t.Fatalf("the request is gone: %+v", request)
	}
	awaitPeerFor(t, 5*time.Second, "the withdrawal of the invitation", func() bool {
		offers := recipient.Nearby().Invitations
		return len(offers) == 1 && offers[0].Ended == "withdrawn"
	})
	if _, err := host.DecideGuest(testDeviceID("B"), false); err != nil {
		t.Fatal(err)
	}

	offer = send()
	host.invite.expireCode(received())
	outcome("expired")
	if err := manager.CancelDirectInvitation(id); err != nil || host.invite.sent() != nil {
		t.Fatal("could not dismiss the outcome", err)
	}
}

// Somebody accepted, and nobody at this PC answered. That is not a missing reply.
func TestUnansweredRequestLeavesATrace(t *testing.T) {
	manager, host, recipient := invitingPCs(t)
	id := host.active.ID
	if err := manager.SendDirectInvitation(id, recipient.nearby.self.ID); err != nil {
		t.Fatal(err)
	}
	direct, err := parseCode(recipient.nearby.direct.Load().offers[0].code)
	if err != nil {
		t.Fatal(err)
	}
	ignore := func(code connectionCode, nearbyID string) {
		t.Helper()
		if _, err := code.requestJoin(testDeviceID("B"), "Studio", 22001); err != nil {
			t.Fatal(err)
		}
		if sent := host.invite.sent(); sent != nil || host.invite.pending() == nil {
			t.Fatalf("a request that waits is shown as %+v", sent)
		}
		host.invite.expireCode(code)
		if sent := host.invite.sent(); sent == nil || sent.Outcome != "unanswered" || sent.Name != "Studio" || sent.DeviceID != nearbyID || host.invite.pending() != nil {
			t.Fatalf("a request that nobody answered is shown as %+v", sent)
		}
		if err := manager.CancelDirectInvitation(id); err != nil || host.invite.sent() != nil {
			t.Fatal("could not dismiss the outcome", err)
		}
	}
	ignore(direct, recipient.nearby.self.ID)
	ignore(createTestCode(t, host), "")
}

func TestInvitedDeviceProvesItsScreen(t *testing.T) {
	manager, host, recipient := invitingPCs(t)
	id := host.active.ID
	// The recipient already has the project, for example after its access ended.
	project := host.active.Project.ForSharing()
	project.Folders[0].Path = t.TempDir()
	member := projects.Entry{ID: guestEntryID(connectionCode{ProjectID: id, DeviceID: testDeviceID("A")}), Project: project, Role: "guest", HostID: testDeviceID("A")}
	if err := recipient.registry().Save(member); err != nil {
		t.Fatal(err)
	}
	member, err := recipient.registry().Read(member.ID)
	if err != nil {
		t.Fatal(err)
	}
	openMember(t, recipient, member, testDeviceID("B"))
	if err := manager.SendDirectInvitation(id, recipient.nearby.self.ID); err != nil {
		t.Fatal(err)
	}
	joined, err := recipient.RespondDirectInvitation(recipient.Nearby().Invitations[0].ID, true, "")
	if err != nil || joined != member.ID || len(recipient.Nearby().Invitations) != 0 {
		t.Fatal("could not accept the invitation", err)
	}
	waiting, err := recipient.Status(joined)
	if err != nil || len(waiting.ApprovalCode) != 2 {
		t.Fatalf("no approval code: %+v, %v", waiting, err)
	}
	state, err := manager.Status(id)
	if err != nil || state.Sent != nil || state.Pending == nil || !state.Pending.RequiresCode || state.Pending.NearbyID != recipient.nearby.self.ID {
		t.Fatalf("unexpected request: %+v, %v", state, err)
	}
	if err := manager.CancelDirectInvitation(id); err == nil {
		t.Fatal("cancelled an invitation after the guest had accepted")
	}
	if _, err := manager.DecideGuest(id, testDeviceID("B"), true); err == nil {
		t.Fatal("approved without the code on the other screen")
	}
	if _, err := manager.ApproveGuestWithCode(id, testDeviceID("B"), waiting.ApprovalCode); err != nil {
		t.Fatal(err)
	}
}

func TestDirectAdmissionRequiresGuestApprovalCode(t *testing.T) {
	entry := &invitation{
		expires: time.Now().Add(time.Minute), direct: &SentInvitation{},
		request: &AdmissionRequest{DeviceID: "guest"}, code: connectionCode{Token: "test token"},
	}
	admissions := &admissions{current: entry}
	decide := func(supplied string) error { return admissions.decide(&syncEngine{}, "guest", true, supplied) }
	valid := guestApprovalCode(entry.code.Token, "guest")
	if len(valid) != 2 {
		t.Fatalf("expected a two-digit approval code, got %q", valid)
	}
	wrong := "99"
	if valid == wrong {
		wrong = "00"
	}
	for _, invalid := range []string{"", "7", "123456"} {
		if err := decide(invalid); err == nil || !strings.Contains(err.Error(), "두 자리") {
			t.Fatalf("approval with invalid format %q reached pairing: %v", invalid, err)
		}
	}
	if err := decide(wrong); err == nil || !strings.Contains(err.Error(), "일치하지") {
		t.Fatalf("wrong code reached pairing: %v", err)
	}
	if err := decide(valid); !errors.Is(err, errSyncStopped) {
		t.Fatalf("correct code did not reach pairing: %v", err)
	}
	for range 4 {
		_ = decide(wrong)
	}
	if entry.decision != "denied" || admissions.pending() != nil {
		t.Fatal("request was not closed after five incorrect attempts")
	}
}

func TestDirectInviteDeliversOnlyToDiscoveredIdentity(t *testing.T) {
	recipient, sender := testDiscovery(t), testDiscovery(t)
	inbox := openTestInbox(t, recipient)
	cert, _, err := issueCertificate(sender.key, x509.ExtKeyUsageClientAuth)
	if err != nil {
		t.Fatal(err)
	}
	address := inbox.server.Addr
	if conn, err := dialDirectInbox(address, sender.self.ID, cert); err == nil {
		conn.Close()
		t.Fatal("connected despite a mismatched recipient ID")
	}
	code := connectionCode{
		Host: "127.0.0.1", InvitePort: 22257, SyncPort: 22001, DeviceID: testDeviceID("A"),
		ProjectID: strings.Repeat("a", 32), Fingerprint: strings.Repeat("b", 64),
		Token: base64.RawURLEncoding.EncodeToString(make([]byte, 24)), Expires: time.Now().Add(5 * time.Minute).Unix(),
		VerifyGuest: true,
	}
	send := func(clientCert tls.Certificate) error {
		conn, err := dialDirectInbox(address, recipient.self.ID, clientCert)
		if err != nil {
			return err
		}
		defer conn.Close()
		return deliverDirectOffer(conn, "invite", directOffer{Project: "프로젝트", Code: code.String()})
	}
	if err := send(cert); err == nil || !strings.Contains(err.Error(), "표시되면 다시 초대") || len(inbox.list()) != 0 {
		t.Fatal("accepted an undiscovered sender or did not say what to do", err)
	}
	discover(recipient, sender)
	if peer, address := recipient.directPeer(sender.self.ID); !peer.CanInvite || address != net.JoinHostPort("127.0.0.1", strconv.Itoa(directInvitePort)) {
		t.Fatal("signed direct invitation capability was not discovered")
	}
	code.Host = "127.0.0.2"
	if err := send(cert); err == nil || len(inbox.list()) != 0 {
		t.Fatal("accepted a code for a different host")
	}
	code.Host = "127.0.0.1"
	// The time on the sender's clock does not matter, as long as the code is new.
	for _, difference := range []time.Duration{-24 * time.Hour, 24 * time.Hour} {
		code.Expires = time.Now().Add(difference).Unix()
		arrived := time.Now()
		for range 2 {
			if err := send(cert); err != nil {
				t.Fatalf("a clock difference of %v prevents invitations: %v", difference, err)
			}
		}
		offers := inbox.list()
		if len(offers) != 1 || offers[0].Project != "프로젝트" || offers[0].SenderID != sender.self.ID || offers[0].Ended != "" {
			t.Fatalf("unexpected inbox contents: %+v", offers)
		}
		lifetime := codeLifetime - lan.PresenceLifetime
		if expires := offers[0].Expires; expires < arrived.Add(lifetime).Unix() || expires > time.Now().Add(lifetime).Unix() {
			t.Fatalf("invitation expires at %v", time.Unix(expires, 0))
		}
		raw, err := json.Marshal(offers)
		if err != nil || strings.Contains(string(raw), codePrefix) {
			t.Fatal("inbox exposed the invitation code")
		}
	}
	inbox.dismiss(inbox.list()[0].ID)
	serverOnly, _, err := issueCertificate(sender.key, x509.ExtKeyUsageServerAuth)
	if err != nil {
		t.Fatal(err)
	}
	if err := send(serverOnly); err == nil || len(inbox.list()) != 0 {
		t.Fatal("accepted a certificate that is not meant for a sender")
	}
}

func TestInboxKeepsRoomForEverySender(t *testing.T) {
	inbox := &directInbox{discovery: testDiscovery(t)}
	add := func(sender, source, project string) bool {
		return inbox.add(DirectInvitation{
			ID: sender + source + project + strconv.Itoa(len(inbox.offers)), SenderID: sender, source: source, projectID: project,
			Expires: time.Now().Add(time.Minute).Unix(),
		})
	}
	for _, project := range []string{"1", "2", "3", "3"} {
		if !add("eager", "192.0.2.1", project) {
			t.Fatal("refused an invitation to project", project)
		}
	}
	if len(inbox.list()) != 3 {
		t.Fatalf("a repeated invitation did not replace the previous one: %+v", inbox.list())
	}
	if add("eager", "192.0.2.1", "4") || add("another identity", "192.0.2.1", "4") || add("eager", "192.0.2.2", "4") {
		t.Fatal("one device filled the inbox")
	}
	inbox.markWithdrawn(inbox.offers[0].ID)
	if !add("eager", "192.0.2.1", "4") || len(inbox.list()) != 3 {
		t.Fatal("an invitation that ended still takes room")
	}
	for i := range 13 {
		if !add("colleague "+strconv.Itoa(i), "192.0.2.1"+strconv.Itoa(i), "1") {
			t.Fatal("no room for colleague", i)
		}
	}
	if add("late", "192.0.2.200", "1") {
		t.Fatal("the inbox has no limit")
	}
}

func TestInboxExplainsAnExpiredInvitation(t *testing.T) {
	d := testDesktop(t)
	d.nearby = testDiscovery(t)
	inbox := openTestInbox(t, d.nearby)
	inbox.add(DirectInvitation{ID: "old", SenderID: "sender", Expires: time.Now().Add(-time.Second).Unix()})
	if offers := d.Nearby().Invitations; len(offers) != 1 || offers[0].Ended != "expired" {
		t.Fatalf("expired invitation: %+v", offers)
	}
	if _, err := d.RespondDirectInvitation("old", true, ""); err == nil || err.Error() != "초대가 만료됐습니다" {
		t.Fatal("accepted an expired invitation", err)
	}
	if _, err := d.RespondDirectInvitation("old", false, ""); err != nil || len(d.Nearby().Invitations) != 0 {
		t.Fatal("could not dismiss it", err)
	}
	inbox.add(DirectInvitation{ID: "older", SenderID: "sender", Expires: time.Now().Add(-codeLifetime).Unix()})
	if offers := d.Nearby().Invitations; len(offers) != 0 {
		t.Fatalf("an invitation stays listed long after its end: %+v", offers)
	}
}
