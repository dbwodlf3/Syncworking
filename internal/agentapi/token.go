package agentapi

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

const (
	TaskTokenFile       = "agent-api-token"
	ManagementTokenFile = "agent-api-management-token"
	tokenBytes          = 32
)

func ReadToken(dir, filename string) (string, error) {
	data, err := atomicfile.ReadRegular(filepath.Join(dir, filename), 256)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	var key [tokenBytes]byte
	if len(token) == hex.EncodedLen(len(key)) {
		if _, err := hex.Decode(key[:], []byte(token)); err == nil {
			return token, nil
		}
	}
	return "", errors.New("invalid local agent API token")
}

// LoadOrCreateToken is used only by the server. A malformed credential must
// be reported so that restarting the server cannot silently change access.
func LoadOrCreateToken(dir, filename string) (string, error) {
	token, err := ReadToken(dir, filename)
	if !errors.Is(err, os.ErrNotExist) {
		return token, err
	}
	token = newToken()
	if err := atomicfile.Create(filepath.Join(dir, filename), []byte(token+"\n")); errors.Is(err, os.ErrExist) {
		return ReadToken(dir, filename)
	} else if err != nil {
		return "", err
	}
	return token, nil
}

// RenewToken replaces a token, so that the earlier one no longer works.
func RenewToken(dir, filename string) (string, error) {
	token := newToken()
	if err := atomicfile.Replace(filepath.Join(dir, filename), dir, []byte(token+"\n")); err != nil {
		return "", err
	}
	return token, nil
}

func newToken() string {
	var key [tokenBytes]byte
	_, _ = rand.Read(key[:]) // It never fails.
	return hex.EncodeToString(key[:])
}
