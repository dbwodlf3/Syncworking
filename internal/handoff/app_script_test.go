package handoff

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The test executable also stands for Blender. It is started with Blender's
// arguments, which the testing package does not know.
func init() {
	if slices.Contains(os.Args, "--factory-startup") {
		fakeBlender()
		os.Exit(0)
	}
}

func fakeBlender() {
	reply := func(index int, text string) {
		data, _ := json.Marshal(bridgeReply{Log: text})
		if message, failed := strings.CutPrefix(text, "error: "); failed {
			data, _ = json.Marshal(bridgeReply{Error: message})
		}
		file, err := os.Create(fmt.Sprintf("reply.%d.local.json", index))
		if err != nil {
			os.Exit(1)
		}
		if index == 0 {
			file.Write(data[:len(data)/2])
			time.Sleep(100 * time.Millisecond) // The receiver finds half of the reply.
			data = data[len(data)/2:]
		}
		file.Write(data)
		file.Close()
	}
	reply(0, "the scene")
	lines := bufio.NewScanner(os.Stdin)
	for index := 1; lines.Scan(); index++ {
		var call appCall
		json.Unmarshal(lines.Bytes(), &call)
		switch call.Verb {
		case "render":
			os.Stdout.Write(make([]byte, 100<<10)) // A renderer writes much progress.
			reply(index, "preview.png")
		case "samples":
			reply(index, "error: expected an integer between 1 and 65536")
		case "export_scene":
			os.Exit(3)
		default:
			reply(index, call.Verb+" done")
		}
	}
}

func TestBlenderSessionAnswersEachCommand(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	app := appRuntime{profile: &Program{Name: "scene", Adapter: "blender", Device: "CPU", Executable: exe}, dir: t.TempDir(), authorize: func() error { return nil }}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := app.start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); <-app.done }()
	if opened, err := app.waitReply(ctx, 0); err != nil || opened != "the scene" {
		t.Fatal(opened, err)
	}
	result, outputs := app.run(ctx, "inspect()\nrender()\nframe(2)")
	if result.Status != "ok" || result.Log != "1 inspect: inspect done\n2 render: preview.png\n3 frame: frame done" || !slices.Equal(outputs, []string{"preview.png"}) {
		t.Fatal(result, outputs)
	}
	result, outputs = app.run(ctx, "samples(0)\nrender()")
	if result.Status != "error" || result.Line != 1 || !strings.Contains(result.Error, "expected an integer") || len(outputs) != 0 {
		t.Fatal(result, outputs)
	}
	if result, _ = app.run(ctx, "inspect()"); result.Status != "ok" {
		t.Fatal("a mistake in one step broke the session", result)
	}
	if result, _ = app.run(ctx, "inspect()\nexport_scene()"); result.Line != 2 || !strings.Contains(result.Error, "Blender exited") {
		t.Fatal(result)
	}
}

// The bridge runs inside Blender only. Compare what both sides agree on.
func TestBlenderBridgeServesTheOfferedCommands(t *testing.T) {
	bridge := strings.ReplaceAll(string(blenderBridge), "\r\n", "\n")
	for _, signature := range blenderCommands {
		name, parameters, _ := strings.Cut(signature, "(")
		if !strings.Contains(bridge, `"`+name+`": `) || (parameters != ")" && !strings.Contains(bridge, "\ndef "+signature+":\n")) {
			t.Errorf("the bridge does not implement %s", signature)
		}
	}
	if !strings.Contains(bridge, `f"reply.{index}.local.json"`) {
		t.Error("the bridge does not answer in the expected file")
	}
}

func TestAppLogKeepsTheEnd(t *testing.T) {
	var log appLog
	for i := range 2000 {
		fmt.Fprintf(&log, "line %d\n", i)
	}
	lines := strings.Split(log.String(), "\n")
	if first := lines[1]; lines[0] != "[earlier output omitted]" || !strings.HasPrefix(first, "line 1") || lines[len(lines)-1] != "line 1999" || len(log.data) > 4000 {
		t.Fatalf("kept %q to %q", first, lines[len(lines)-1])
	}
	log = appLog{}
	log.Write(append(bytes.Repeat([]byte("."), 10000), "the reason"...))
	if text := log.String(); !strings.HasSuffix(text, ".the reason") || len(text) > 4100 {
		t.Fatalf("kept %d bytes of one long line", len(text))
	}
	log.Write([]byte("\r\n"))
	if text := log.String(); !strings.HasSuffix(text, ".the reason") {
		t.Fatal("lost the final line when the program terminated it with a newline")
	}
	log = appLog{}
	log.Write([]byte("short\noutput\n"))
	if text := log.String(); text != "short\noutput" {
		t.Fatalf("changed a short output to %q", text)
	}
}
