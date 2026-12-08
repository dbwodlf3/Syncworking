package desktop

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

func verifyPinnedPeer(usage x509.ExtKeyUsage, matchesPin func(*x509.Certificate) bool) func(tls.ConnectionState) error {
	return func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 || !matchesPin(state.PeerCertificates[0]) {
			return errors.New("연결 대상의 인증서를 확인할 수 없습니다")
		}
		// The exact pinned leaf establishes identity even without a DNS name.
		// X.509 still checks its validity period, usage and extensions.
		leaf := state.PeerCertificates[0]
		roots := x509.NewCertPool()
		roots.AddCert(leaf)
		_, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}})
		return err
	}
}

func syncthingClient(profile string, timeout time.Duration) *http.Client {
	if timeout == 0 {
		timeout = 1500 * time.Millisecond
	}
	// Syncthing creates or renews this certificate in its private profile
	// during startup. Authenticate each new connection before sending a key.
	matchesProfile := func(leaf *x509.Certificate) bool {
		data, err := atomicfile.ReadRegular(filepath.Join(profile, "https-cert.pem"), 64<<10)
		if err != nil {
			return false
		}
		cert, _ := pem.Decode(data)
		return cert != nil && cert.Type == "CERTIFICATE" && bytes.Equal(cert.Bytes, leaf.Raw)
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS13,
			// The private profile supplies the trust anchor for the loopback endpoint.
			InsecureSkipVerify: true,
			VerifyConnection:   verifyPinnedPeer(x509.ExtKeyUsageServerAuth, matchesProfile),
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
