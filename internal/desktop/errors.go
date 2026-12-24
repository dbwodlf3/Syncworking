package desktop

import (
	"encoding/json"
	"errors"
)

// errSyncStopped is the answer of every action that needs the running sync of a
// project.
var errSyncStopped = errors.New("먼저 프로젝트 동기화를 시작하세요")

// codedError lets the page react to a failure without reading its text.
type codedError struct{ code, message string }

func (err codedError) Error() string { return err.message }

// MarshalError adds the code to an error that crosses to the page. Wails sends
// the message on its own.
func MarshalError(err error) []byte {
	var coded codedError
	if !errors.As(err, &coded) {
		return nil
	}
	data, _ := json.Marshal(struct {
		Code string `json:"code"`
	}{coded.code})
	return data
}
