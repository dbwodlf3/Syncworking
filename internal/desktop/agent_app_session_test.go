package desktop

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPeerAppChild(t *testing.T) {
	switch os.Args[len(os.Args)-1] {
	case "fail-fixture":
		fmt.Fprintln(os.Stderr, "fixture refused this step")
		os.Exit(3)
	case "append-fixture":
		f, err := os.OpenFile("count.txt", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteString("x"); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// The sender uses only the public folder MCP, even to recover from an error.
func exerciseAppSession(t *testing.T, client *mcp.ClientSession, root string, p handoff.Program, desktopStop func(string) error, logReceiver func(string)) {
	t.Helper()
	service := "app." + p.Name
	awaitPeerFor(t, 2*time.Minute, service+" offer", func() bool {
		var list handoff.Workers
		mcpCall(t, client, "list_workers", handoff.WorkerFilter{ReadyRemoteOnly: true, NoRemoteAI: true}, &list)
		return slices.ContainsFunc(list.Workers, func(w handoff.WorkerStatus) bool {
			return !w.Local && w.DeviceID != "" && w.Service == service && w.App != nil && w.App.Adapter == p.Adapter && len(w.App.Commands) > 0
		})
	})
	var nonce [16]byte
	rand.Read(nonce[:])
	key := hex.EncodeToString(nonce[:])
	open := handoff.OpenApp{SessionKey: key, Service: service, IfReady: true, Title: "Iterate on a preview", Agent: "Editor", InputPaths: []string{}}
	if p.Adapter == "blender" {
		open.InputPaths = []string{"scene.blend"}
	}
	var initial handoff.AppState
	mcpCall(t, client, "open_app_session", open, &initial)
	t.Cleanup(func() {
		if t.Failed() {
			logReceiver(initial.ID)
			_ = desktopStop(initial.ID)
		}
	})
	wait := func(seq uint64) handoff.AppResult {
		t.Helper()
		deadline := time.Now().Add(2 * time.Minute)
		for {
			var state handoff.AppState
			mcpCall(t, client, "get_app_session", handoff.AppLookup{ID: initial.ID, Sequence: &seq, Verify: true}, &state)
			if state.State == "declined" {
				t.Fatalf("step %d: %+v", seq, state)
			}
			if state.Result != nil && state.Verification.AllReady {
				return *state.Result
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out at step %d: %+v", seq, state)
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	ready := wait(0)
	if ready.Status != "ready" || (p.Adapter == "blender" && !strings.Contains(ready.Log, p.Device)) {
		t.Fatal(ready)
	}
	run := func(after uint64, source string) handoff.AppResult {
		t.Helper()
		submit := handoff.AppScript{SessionKey: key, After: after, Script: source}
		mcpCall(t, client, "run_app_script", submit, nil)
		mcpCall(t, client, "run_app_script", submit, nil)
		submit.Script = "another_action()"
		rejectedTool(t, client, "run_app_script", submit)
		return wait(after + 1)
	}
	var first, failure, final handoff.AppResult
	if p.Adapter == "blender" {
		first = run(0, "resolution(40, 32)\nsamples(2)\nrender()")
		failure = run(1, "samples(3)\ncamera(\"missing camera\")\nframe(99)")
		final = run(2, "inspect()\nrender()\nexport_scene()")
		if !strings.Contains(final.Log, `"samples": 3`) || !strings.Contains(final.Log, `"frame": 1`) || len(first.Outputs) != 1 || len(final.Outputs) != 2 {
			t.Fatal("lost scene state after a step error", final)
		}
		for _, f := range []handoff.File{first.Outputs[0], final.Outputs[1]} {
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.Path)))
			img, decodeErr := png.Decode(bytes.NewReader(data))
			if err != nil || decodeErr != nil || img.Bounds().Dx() != 40 || img.Bounds().Dy() != 32 || img.At(0, 0) == img.At(20, 16) {
				t.Fatal("invalid delivered Blender render", err, decodeErr)
			}
		}
		t.Logf("Blender %s, recovered after line %d, received two renders and an edited scene", p.Device, failure.Line)
	} else {
		first = run(0, "append()")
		failure = run(1, "append()\nfail()")
		final = run(2, "append()")
		if !strings.Contains(failure.Log, "fixture refused") || !strings.Contains(failure.Error, "3") || len(final.Outputs) != 1 {
			t.Fatal(failure, final)
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(final.Outputs[0].Path)))
		if err != nil || string(data) != "xxx" {
			t.Fatal("workspace or retry semantics", string(data), err)
		}
	}
	if first.Status != "ok" || len(first.Outputs) == 0 || failure.Status != "error" || failure.Line != 2 || final.Status != "ok" ||
		first.Outputs[0].Path == final.Outputs[len(final.Outputs)-1].Path || wait(1).Outputs[0] != first.Outputs[0] {
		t.Fatal(first, failure, final)
	}
	if p.Adapter == "actions" {
		if err := desktopStop(initial.ID); err != nil {
			t.Fatal("receiver desktop stop", err)
		}
	} else {
		mcpCall(t, client, "stop_app_session", handoff.AppStop{SessionKey: key}, nil)
	}
	awaitPeerFor(t, 2*time.Minute, "receiver releasing the app", func() bool {
		var state handoff.AppState
		mcpCall(t, client, "get_app_session", handoff.AppLookup{ID: initial.ID}, &state)
		return state.State == "completed"
	})
	rejectedTool(t, client, "run_app_script", handoff.AppScript{SessionKey: key, After: 3, Script: "inspect()"})
}
