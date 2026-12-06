package main

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

func TestWindowsTaskbarIcon(t *testing.T) {
	// The Wails window loads icon group 3 from the running executable.
	if w32.LoadIconWithResourceID(w32.GetModuleHandle(""), 3) == 0 {
		t.Fatal("Windows could not load the embedded SyncWorking icon")
	}
}
