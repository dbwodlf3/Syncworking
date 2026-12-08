package handoff

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// Always drain native output. The cap applies to stored bytes, never to the
// number of bytes the child is allowed to write to its pipe.
type appLog struct{ data []byte }

func (b *appLog) Write(p []byte) (int, error) {
	const limit = 4096
	b.data = append(b.data, p[:min(len(p), limit-len(b.data))]...)
	return len(p), nil
}
func (b *appLog) String() string {
	return strings.TrimSpace(strings.ToValidUTF8(string(b.data), "�"))
}

type appRuntime struct {
	profile   *Program
	dir       string
	authorize func() error
	stdin     io.WriteCloser
	done      chan struct{}
	next      int
}

type bridgeReply struct {
	Index int    `json:"index"`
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
	var err error
	if a.stdin, err = cmd.StdinPipe(); err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		a.stdin.Close()
		return errors.New("the receiving PC could not start Blender")
	}
	a.done = make(chan struct{})
	go func() { cmd.Wait(); close(a.done) }()
	return nil
}

func (a *appRuntime) waitReply(ctx context.Context, index int) (string, error) {
	tick := time.NewTicker(75 * time.Millisecond)
	defer tick.Stop()
	file := filepath.Join(a.dir, "reply.local.json")
	for {
		var reply bridgeReply
		found, err := manifest.Read(file, &reply)
		if err != nil || (found && reply.Index != index) {
			return "", errors.New("invalid Blender session reply")
		}
		if found {
			if err := os.Remove(file); err != nil {
				return "", err
			}
			if reply.Error != "" {
				return "", errors.New(reply.Error)
			}
			return reply.Log, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-a.done:
			// A startup error reply can land between the failed read and exit.
			if _, err := os.Stat(file); err == nil {
				continue
			}
			return "", errors.New("Blender exited before returning a result")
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
		cmd.WaitDelay = 2 * time.Second
		if err := cmd.Run(); err != nil {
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
		message := []rune(err.Error())
		result.Status, result.Line, result.Error = "error", line, string(message[:min(len(message), 512)])
	}
	slices.Sort(outputs)
	return result, outputs
}

func publicAppError(err error) string {
	var fileErr *os.PathError
	if errors.As(err, &fileErr) {
		return "The receiving PC could not access the session files."
	}
	msg := []rune(strings.ToValidUTF8(err.Error(), string(utf8.RuneError)))
	return string(msg[:min(len(msg), 300)])
}
