package desktop

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base32"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
)

type activityBatch struct {
	ProjectContributor
	Certificate []byte `json:",omitempty"`
	Signature   []byte `json:",omitempty"`
}

// Limit the number of decoded objects as well as the bytes read from a peer.
func (b *activityBatch) UnmarshalJSON(data []byte) error {
	var wire struct {
		DeviceID, Name         string
		Files                  json.RawMessage
		Certificate, Signature []byte
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	reader := json.NewDecoder(bytes.NewReader(wire.Files))
	if token, err := reader.Token(); err != nil || token != json.Delim('[') {
		return errors.New("invalid activity file list")
	}
	*b = activityBatch{ProjectContributor: ProjectContributor{DeviceID: wire.DeviceID, Name: wire.Name}, Certificate: wire.Certificate, Signature: wire.Signature}
	for reader.More() {
		if len(b.Files) == activityBatchSize {
			return errors.New("activity batch exceeds record limit")
		}
		var f ActivityFile
		if err := reader.Decode(&f); err != nil {
			return err
		}
		b.Files = append(b.Files, f)
	}
	_, err := reader.Token()
	return err
}

// A Syncthing device ID encodes the SHA-256 fingerprint of its DER
// certificate, with a base32 check digit after each 13 fingerprint digits.
func activityDeviceID(cert []byte) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	hash := sha256.Sum256(cert)
	digits := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(hash[:])
	var groups []string
	for start := 0; start < len(digits); start += 13 {
		block := digits[start : start+13]
		sum := 0
		for i := range block {
			value := strings.IndexByte(alphabet, block[i]) * (1 + i%2)
			sum += value/32 + value%32
		}
		groups = append(groups, block[:7], block[7:]+string(alphabet[(32-sum%32)%32]))
	}
	return strings.Join(groups, "-")
}

func (b *activityBatch) signingBytes(project, filename string) ([]byte, error) {
	return json.Marshal(struct {
		Domain, Project, Filename string
		Batch                     ProjectContributor
	}{"Syncworking file activity v1", project, filename, b.ProjectContributor})
}

func activitySigningAlgorithm(key any) (crypto.Hash, x509.SignatureAlgorithm) {
	switch key.(type) {
	case *ecdsa.PublicKey:
		return crypto.SHA256, x509.ECDSAWithSHA256
	case *rsa.PublicKey:
		return crypto.SHA256, x509.SHA256WithRSA
	case ed25519.PublicKey:
		return 0, x509.PureEd25519
	default:
		return 0, x509.UnknownSignatureAlgorithm
	}
}

func (b *activityBatch) sign(profile, project, filename string) error {
	identity, err := tls.LoadX509KeyPair(filepath.Join(profile, "cert.pem"), filepath.Join(profile, "key.pem"))
	if err != nil {
		return err
	}
	key, ok := identity.PrivateKey.(crypto.Signer)
	if !ok || activityDeviceID(identity.Certificate[0]) != b.DeviceID {
		return errors.New("activity signer does not match the Syncthing device")
	}
	data, err := b.signingBytes(project, filename)
	if err != nil {
		return err
	}
	hash, algorithm := activitySigningAlgorithm(key.Public())
	if algorithm == x509.UnknownSignatureAlgorithm {
		return errors.New("unsupported activity signing key")
	}
	if hash != 0 {
		sum := sha256.Sum256(data)
		data = sum[:]
	}
	b.Certificate = identity.Certificate[0]
	b.Signature, err = key.Sign(rand.Reader, data, hash)
	return err
}

// Legacy batches are explicitly unverified. An invalid signed batch is
// rejected. Historical verification binds a signature to a device fingerprint
// and does not depend on today's TLS certificate validity period.
func (b *activityBatch) verify(project, filename string) (verified, acceptable bool) {
	if b.Signature == nil && b.Certificate == nil {
		return false, true
	}
	if len(b.Certificate) > 16<<10 || len(b.Signature) > 1024 || activityDeviceID(b.Certificate) != b.DeviceID {
		return false, false
	}
	cert, err := x509.ParseCertificate(b.Certificate)
	if err != nil {
		return false, false
	}
	_, algorithm := activitySigningAlgorithm(cert.PublicKey)
	data, err := b.signingBytes(project, filename)
	valid := err == nil && algorithm != x509.UnknownSignatureAlgorithm && cert.CheckSignature(algorithm, data, b.Signature) == nil
	return valid, valid
}
