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
	var key [tokenBytes]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	path := filepath.Join(dir, filename)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return ReadToken(dir, filename)
	}
	if err != nil {
		return "", err
	}
	token = hex.EncodeToString(key[:])
	_, writeErr := file.WriteString(token + "\n")
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return token, nil
}
