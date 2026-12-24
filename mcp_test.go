package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestOnlyANormalStartOpensTheApp(t *testing.T) {
	const childArgs = "SYNCWORKING_TEST_COMMAND_LINE"
	const opens = 23 // The caller goes on to start the app.
	if line, ok := os.LookupEnv(childArgs); ok {
		os.Args = append(os.Args[:1], strings.Fields(line)...)
		if runSubcommand() {
			os.Exit(0)
		}
		os.Exit(opens)
	}
	for line, want := range map[string]struct {
		code           int
		stdout, stderr string
	}{
		"":                {code: opens},
		"--windows-login": {code: opens},
		"--install-Moonlight= --setup-ssh-server=1": {code: opens},
		"--help":       {stdout: "mcp -h"},
		"help":         {stdout: "mcp -h"},
		"shh list":     {code: 2, stderr: `unknown command "shh"`},
		"ssh":          {code: 2, stderr: "usage: ssh list"},
		"ssh --help":   {stdout: "usage: ssh list"},
		"mcp -h":       {stderr: "-task-hook"},
		"mcp -unknown": {code: 1, stderr: "not defined: -unknown"},
	} {
		t.Run(line, func(t *testing.T) {
			var stdout, stderr strings.Builder
			cmd := exec.Command(os.Args[0], "-test.run=^TestOnlyANormalStartOpensTheApp$")
			cmd.Env = append(os.Environ(), childArgs+"="+line)
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			var exit *exec.ExitError
			if err != nil && !errors.As(err, &exit) {
				t.Fatal(err)
			}
			if code := cmd.ProcessState.ExitCode(); code != want.code {
				t.Fatalf("exit code %d, want %d\n%s%s", code, want.code, &stdout, &stderr)
			}
			if !strings.Contains(stdout.String(), want.stdout) || !strings.Contains(stderr.String(), want.stderr) {
				t.Fatalf("stdout %q\nstderr %q", &stdout, &stderr)
			}
		})
	}
}
