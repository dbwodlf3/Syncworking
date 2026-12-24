package agentapi

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConcurrentTokenCreation(t *testing.T) {
	dir := t.TempDir()
	start := make(chan struct{})
	type result struct {
		token string
		err   error
	}
	const callers = 16
	results := make(chan result, callers)
	for range callers {
		go func() {
			<-start
			token, err := LoadOrCreateToken(dir, TaskTokenFile)
			results <- result{token, err}
		}()
	}
	close(start)
	var winner string
	for range callers {
		got := <-results
		if got.err != nil || got.token == "" || (winner != "" && got.token != winner) {
			t.Fatal("concurrent callers did not get one complete credential", got.err)
		}
		winner = got.token
	}
}

func TestAPITokenLifecycle(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadToken(dir, TaskTokenFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a client must wait for the server to create its token", err)
	}
	task, err := LoadOrCreateToken(dir, TaskTokenFile)
	if err != nil {
		t.Fatal(err)
	}
	management, err := LoadOrCreateToken(dir, ManagementTokenFile)
	if err != nil || task == management {
		t.Fatal("expected distinct credentials", err)
	}
	if restarted, err := LoadOrCreateToken(dir, TaskTokenFile); err != nil || restarted != task {
		t.Fatal("server did not reuse the existing token", err)
	}
	renewed, err := RenewToken(dir, ManagementTokenFile)
	if err != nil || renewed == management {
		t.Fatal("did not renew the token", err)
	}
	if current, err := ReadToken(dir, ManagementTokenFile); err != nil || current != renewed {
		t.Fatal("clients do not get the renewed token", err)
	}
	path := filepath.Join(dir, TaskTokenFile)
	for _, invalid := range []string{"", task[:32], strings.Repeat("z", 64)} {
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadToken(dir, TaskTokenFile); err == nil {
			t.Fatal("client accepted a malformed token")
		}
		if _, err := LoadOrCreateToken(dir, TaskTokenFile); err == nil {
			t.Fatal("server accepted a malformed token")
		}
		if contents, err := os.ReadFile(path); err != nil || string(contents) != invalid {
			t.Fatal("malformed credential was replaced", err)
		}
	}
}
