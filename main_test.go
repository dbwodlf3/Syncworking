//go:build !headless

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSingleDesktopInstance(t *testing.T) {
	const childRoot = "SYNCWORKING_TEST_DESKTOP_INSTANCE_DIR"
	const started = 23 // The child reached desktop startup and exited without running defers.
	if root := os.Getenv(childRoot); root != "" {
		if err := runSingleDesktopInstance(root, func(string) error {
			os.Exit(started)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return
	}

	root := filepath.Join(t.TempDir(), "Syncworking")
	launch := func(wantExit int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSingleDesktopInstance$")
		cmd.Env = append(os.Environ(), childRoot+"="+root)
		output, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantExit {
			t.Fatalf("child %v, want exit %d: %v\n%s", cmd.ProcessState, wantExit, err, output)
		}
	}

	if err := runSingleDesktopInstance(root, func(string) error {
		launch(0) // A duplicate exits successfully before startup.
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	launch(started) // Relaunch after normal shutdown.
	launch(started) // Relaunch after abrupt exit.
}
