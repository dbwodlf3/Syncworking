package handoff

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/process"
)

//go:embed blender_session.py
var blenderBridge []byte

type appCall struct {
	Verb string `json:"verb"`
	Args []any  `json:"args"`
	Line int    `json:"-"`
}

func parseAppScript(script string) ([]appCall, int, error) {
	var calls []appCall
	for i, raw := range strings.Split(script, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, rest, ok := strings.Cut(line, "(")
		args, closed := strings.CutSuffix(rest, ")")
		c := appCall{Verb: strings.TrimSpace(name), Line: i + 1}
		if !ok || !closed || !verbName.MatchString(c.Verb) || json.Unmarshal([]byte("["+args+"]"), &c.Args) != nil {
			return nil, i + 1, errors.New("expected command(JSON literal arguments)")
		}
		if len(calls) >= 32 || len(c.Args) > 8 {
			return nil, i + 1, errors.New("a script supports up to 32 commands and 8 arguments per command")
		}
		for _, arg := range c.Args {
			switch arg.(type) {
			case float64, string:
			default:
				return nil, i + 1, errors.New("arguments must be numbers or quoted strings")
			}
		}
		calls = append(calls, c)
	}
	if len(calls) == 0 {
		return nil, 1, errors.New("the script contains no commands")
	}
	return calls, 0, nil
}

// appLog keeps the end of a program's output, where it explains a failure. The
// program may write any amount.
type appLog struct {
	data []byte
	cut  bool
}

func (b *appLog) Write(p []byte) (int, error) {
	const limit = 4000
	tail := p[max(0, len(p)-limit):]
	drop := max(0, len(b.data)+len(tail)-limit)
	b.cut = b.cut || drop > 0 || len(tail) < len(p)
	b.data = append(b.data[:0], append(b.data[drop:], tail...)...)
	return len(p), nil
}

func (b *appLog) String() string {
	if !b.cut {
		return strings.TrimSpace(process.ConsoleText(b.data))
	}
	_, data, whole := bytes.Cut(b.data, []byte("\n"))
	if !whole || len(bytes.TrimSpace(data)) == 0 {
		data = b.data
	}
	return "[earlier output omitted]\n" + strings.TrimSpace(process.ConsoleText(data))
}

type appRuntime struct {
	profile   *Program
	dir       string
	authorize func() error
	stdin     io.WriteCloser
	done      chan struct{} // Closed when the app and its helpers have ended.
	next      int
}

type bridgeReply struct {
	Log   string `json:"log"`
	Error string `json:"error"`
}

func (a *appRuntime) start(ctx context.Context) error {
	if a.profile.Adapter != "blender" {
		return nil
	}
	bridge := filepath.Join(a.dir, "bridge.local.py")
	if err := os.WriteFile(bridge, blenderBridge, 0600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, a.profile.Executable, "--background", "--factory-startup", "--disable-autoexec", "--python-exit-code", "1", "--python", bridge, "--", a.profile.Device)
	cmd.Dir = a.dir
	process.HideWindow(cmd)
	var output appLog
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &output, &output, 2*time.Second
	var err error
	if a.stdin, err = cmd.StdinPipe(); err != nil {
		return err
	}
	wait, err := process.StartOwned(cmd)
	if err != nil {
		a.stdin.Close()
		log.Printf("app %s: %v", a.profile.Name, err)
		return startFailed
	}
	a.done = make(chan struct{})
	go func() {
		defer close(a.done)
		if err := wait(); err != nil && ctx.Err() == nil {
			log.Printf("app %s: %v\n%s", a.profile.Name, err, output.String())
		}
	}()
	return nil
}

// waitReply reads the answer to one command. Each has its own file, which the
// bridge writes in place. Until it is complete, or while a virus scanner holds
// it, reading fails and is tried again.
func (a *appRuntime) waitReply(ctx context.Context, index int) (string, error) {
	tick := time.NewTicker(75 * time.Millisecond)
	defer tick.Stop()
	file := filepath.Join(a.dir, fmt.Sprintf("reply.%d.local.json", index))
	for ended := false; ; {
		var reply bridgeReply
		if found, err := manifest.Read(file, &reply); found && err == nil {
			if reply.Error != "" {
				return "", errors.New(reply.Error)
			}
			return reply.Log, nil
		}
		if ended {
			return "", errors.New("Blender exited before returning a result")
		}
		select {
		case <-ctx.Done():
			return "", context.Cause(ctx)
		case <-a.done:
			ended = true // The last reply can arrive just before the exit.
		case <-tick.C:
		}
	}
}

func (a *appRuntime) call(ctx context.Context, c appCall) (log string, outputs []string, err error) {
	if err := a.authorize(); err != nil {
		return "", nil, err
	}
	if a.profile.Adapter == "actions" {
		action, ok := a.profile.Actions[c.Verb]
		if !ok || len(c.Args) != 0 {
			return "", nil, errors.New("use a registered action name with empty parentheses")
		}
		cmd := exec.CommandContext(ctx, a.profile.Executable, action.Args...)
		cmd.Dir = a.dir
		process.HideWindow(cmd)
		var out appLog
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := process.RunOwned(cmd); err != nil {
			if cmd.ProcessState != nil {
				return out.String(), nil, fmt.Errorf("action exited with code %d", cmd.ProcessState.ExitCode())
			}
			return "", nil, errors.New("the receiving PC could not run the registered action")
		}
		return out.String(), action.Outputs, nil
	}
	if !slices.ContainsFunc(blenderCommands, func(signature string) bool { return strings.HasPrefix(signature, c.Verb+"(") }) {
		return "", nil, errors.New("unknown Blender command. See this worker's advertised commands")
	}
	a.next++
	if err := json.NewEncoder(a.stdin).Encode(c); err != nil {
		return "", nil, errors.New("the Blender session closed its input")
	}
	log, err = a.waitReply(ctx, a.next)
	if err == nil {
		switch c.Verb {
		case "render":
			outputs = []string{"preview.png"}
		case "export_scene":
			outputs = []string{"edited.blend"}
		}
	}
	return log, outputs, err
}

func (a *appRuntime) run(ctx context.Context, script string) (AppResult, []string) {
	var log appLog
	var outputs []string
	result := AppResult{Status: "ok"}
	calls, line, err := parseAppScript(script)
	for _, c := range calls {
		var msg string
		var names []string
		if err = ctx.Err(); err != nil {
			line = c.Line
			break
		}
		msg, names, err = a.call(ctx, c)
		if msg != "" {
			fmt.Fprintf(&log, "%d %s: %s\n", c.Line, c.Verb, msg)
		}
		if err != nil {
			line = c.Line
			break
		}
		for _, name := range names {
			if !slices.Contains(outputs, name) {
				outputs = append(outputs, name)
			}
		}
	}
	result.Log = log.String()
	if err != nil {
		result.Status, result.Line, result.Error = "error", line, publicAppError(err)
	}
	slices.Sort(outputs)
	return result, outputs
}

// publicAppError is the text that other participants see. The path in a file
// error names this PC's user.
func publicAppError(err error) string {
	var fileErr *os.PathError
	if errors.As(err, &fileErr) {
		return "The receiving PC could not access the session files."
	}
	return clip(err.Error(), 1024)
}

// clip shortens foreign text, so that a record or a report note can hold it.
func clip(text string, limit int) string {
	text = strings.ToValidUTF8(text, string(utf8.RuneError))
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}
