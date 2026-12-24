package desktop

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

var errPeerMismatch = errors.New("연결 대상의 인증서를 확인할 수 없습니다")

func verifyPinnedPeer(usage x509.ExtKeyUsage, matchesPin func(*x509.Certificate) bool) func(tls.ConnectionState) error {
	return func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 || !matchesPin(state.PeerCertificates[0]) {
			return errPeerMismatch
		}
		// The exact pinned leaf establishes identity even without a DNS name.
		// X.509 still checks its usage and extensions. Its dates are skipped,
		// because they would compare the clocks of two PCs.
		leaf := state.PeerCertificates[0]
		roots := x509.NewCertPool()
		roots.AddCert(leaf)
		_, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}, CurrentTime: leaf.NotBefore})
		return err
	}
}

func syncthingClient(profile string) *http.Client {
	// Load the private profile's current trust anchor on each new connection.
	// Syncthing can generate or renew it after the client is constructed.
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(address)
		ip, parseErr := netip.ParseAddr(host)
		if err != nil || parseErr != nil || !ip.IsLoopback() {
			return nil, errors.New("the Syncthing control address must be loopback")
		}
		config, err := syncthingTLSConfig(profile, host)
		if err != nil {
			return nil, err
		}
		dialer := tls.Dialer{Config: config}
		return dialer.DialContext(ctx, network, address)
	}
	return &http.Client{
		Transport:     &http.Transport{DialTLSContext: dial},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func syncthingTLSConfig(profile, host string) (*tls.Config, error) {
	data, err := atomicfile.ReadRegular(filepath.Join(profile, "https-cert.pem"), 64<<10)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("invalid Syncthing control certificate")
	}
	pin, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	// The generated GUI certificate names the machine. Use the name from
	// the trusted profile for TLS and dial only the original loopback IP.
	serverName := host
	if pin.VerifyHostname(host) != nil {
		switch {
		case len(pin.DNSNames) > 0:
			serverName = strings.Replace(pin.DNSNames[0], "*.", "syncworking.", 1)
		case len(pin.IPAddresses) > 0:
			serverName = pin.IPAddresses[0].String()
		}
	}
	roots := x509.NewCertPool()
	roots.AddCert(pin)
	return &tls.Config{
		RootCAs: roots, ServerName: serverName, MinVersion: tls.VersionTLS13,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || !pin.Equal(state.PeerCertificates[0]) {
				return errors.New("the Syncthing control certificate changed")
			}
			return nil
		},
	}, nil
}
