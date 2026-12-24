//go:build !headless

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/desktop"
)

func TestSingleDesktopInstance(t *testing.T) {
	const childRoot = "SYNCWORKING_TEST_DESKTOP_INSTANCE_DIR"
	const childShow = "SYNCWORKING_TEST_DESKTOP_INSTANCE_SHOW"
	const started = 23 // The child reached desktop startup and exited without running defers.
	const unanswered = 24
	if root := os.Getenv(childRoot); root != "" {
		show := func(string) error {
			if os.Getenv(childShow) == "1" {
				return nil
			}
			return errors.New("the running app did not answer")
		}
		err := runSingleDesktopInstance(root, func(string) error {
			os.Exit(started)
			return nil
		}, show, 500*time.Millisecond)
		if errors.Is(err, desktop.ErrNotResponding) {
			os.Exit(unanswered)
		}
		if err != nil {
			t.Fatal(err)
		}
		return
	}

	root := filepath.Join(t.TempDir(), "Syncworking")
	child := func(show string) *exec.Cmd {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSingleDesktopInstance$")
		cmd.Env = append(os.Environ(), childRoot+"="+root, childShow+"="+show)
		return cmd
	}
	launch := func(show string, wantExit int) {
		t.Helper()
		cmd := child(show)
		output, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantExit {
			t.Fatalf("child %v, want exit %d: %v\n%s", cmd.ProcessState, wantExit, err, output)
		}
	}
	showSelf := func(string) error { t.Fatal("the first launch looked for another app"); return nil }

	if err := runSingleDesktopInstance(root, func(string) error {
		launch("1", 0)          // The running app shows its window and the duplicate exits.
		launch("0", unanswered) // A stuck app is reported instead of ending silently.
		return nil
	}, showSelf, 0); err != nil {
		t.Fatal(err)
	}
	launch("0", started) // Relaunch after normal shutdown.
	launch("0", started) // Relaunch after abrupt exit.
}

func TestLaunchNamesARunningEarlierVersion(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Syncworking")
	if err := runSingleDesktopInstance(root, func(string) error {
		started := time.Now()
		err := runSingleDesktopInstance(root, nil, func(string) error { return agentapi.ErrEarlierVersion }, 6*time.Second)
		if waited := time.Since(started); !errors.Is(err, agentapi.ErrEarlierVersion) || errors.Is(err, desktop.ErrNotResponding) || waited > 5500*time.Millisecond {
			t.Errorf("an earlier version still runs: %v after %s", err, waited)
		}
		return nil
	}, nil, 0); err != nil {
		t.Fatal(err)
	}
}

func TestLaunchWaitsForClosingApp(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Syncworking")
	running, closing, closed := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		closed <- runSingleDesktopInstance(root, func(string) error { close(running); <-closing; return nil }, nil, 0)
	}()
	select {
	case <-running:
	case err := <-closed:
		t.Fatal(err)
	}
	attempts, ran := 0, false
	err := runSingleDesktopInstance(root, func(string) error { ran = true; return nil }, func(string) error {
		if attempts++; attempts == 2 {
			close(closing)
		}
		return errors.New("the app has stopped answering")
	}, 10*time.Second)
	if err != nil || !ran || <-closed != nil {
		t.Fatalf("relaunch during shutdown: %v, started %t after %d attempts", err, ran, attempts)
	}
}
