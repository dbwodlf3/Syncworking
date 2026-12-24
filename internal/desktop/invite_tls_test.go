package desktop

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestInvitationServerCertificates(t *testing.T) {
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, tc := range []struct {
		name         string
		from, until  time.Duration
		usage        x509.ExtKeyUsage
		critical     bool
		wantAccepted bool
	}{
		{"valid without a hostname", -time.Hour, time.Hour, x509.ExtKeyUsageServerAuth, false, true},
		{"expired on this clock", -2 * time.Hour, -time.Hour, x509.ExtKeyUsageServerAuth, false, true},
		{"not yet valid on this clock", time.Hour, 2 * time.Hour, x509.ExtKeyUsageServerAuth, false, true},
		{"client use only", -time.Hour, time.Hour, x509.ExtKeyUsageClientAuth, false, false},
		{"unknown critical extension", -time.Hour, time.Hour, x509.ExtKeyUsageServerAuth, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			template := &x509.Certificate{
				SerialNumber: big.NewInt(1), NotBefore: now.Add(tc.from), NotAfter: now.Add(tc.until),
				KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{tc.usage},
			}
			if tc.critical {
				template.ExtraExtensions = []pkix.Extension{{Id: []int{1, 2, 3, 4}, Critical: true, Value: []byte{5, 0}}}
			}
			der, err := x509.CreateCertificate(rand.Reader, template, template, public, key)
			if err != nil {
				t.Fatal(err)
			}
			cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
			var received atomic.Bool
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				received.Store(true)
				w.WriteHeader(http.StatusAccepted)
			}))
			server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
			server.StartTLS()
			t.Cleanup(server.Close)
			address := server.Listener.Addr().(*net.TCPAddr)

			code := connectionCode{Host: address.IP.String(), InvitePort: address.Port, Fingerprint: fmt.Sprintf("%x", sha256.Sum256(der))}
			resp, err := code.postAdmission("join", joinRequest{})
			if resp != nil {
				resp.Body.Close()
			}
			if (err == nil) != tc.wantAccepted || received.Load() != tc.wantAccepted {
				t.Errorf("code admission: received %t, error %v", received.Load(), err)
			}

			conn, err := dialDirectInbox(address.String(), nearbyID(public), tls.Certificate{})
			if conn != nil {
				conn.Close()
			}
			if (err == nil) != tc.wantAccepted {
				t.Errorf("direct invitation: handshake error %v", err)
			}
		})
	}
}
