package taskmcp

import (
	"errors"
	"net/http"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
)

func TestShowWindowNamesAnEarlierVersion(t *testing.T) {
	state := t.TempDir()
	startApp(t, state, http.NewServeMux()) // v1.0.13 has no route for this request and answers a plain 404.
	if err := ShowWindow(t.Context(), state, nil); !errors.Is(err, agentapi.ErrEarlierVersion) {
		t.Fatal(err)
	}
}
