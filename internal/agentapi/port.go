package agentapi

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

const DefaultPort = 22255
const portFile = "agent-api-port"

// DefaultState is the state directory of a desktop instance.
func DefaultState() (string, error) {
	config, err := os.UserConfigDir()
	return filepath.Join(config, "Syncworking"), err
}

func Port(state string) (int, error) {
	b, err := atomicfile.ReadRegular(filepath.Join(state, portFile), 64)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultPort, nil
	}
	if err != nil {
		return 0, err
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New("invalid local agent API port")
	}
	return port, nil
}

func SavePort(state string, port int) error {
	return atomicfile.Replace(filepath.Join(state, portFile), state, []byte(strconv.Itoa(port)+"\n"))
}
