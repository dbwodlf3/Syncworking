package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/taskmcp"
)

// runSubcommand handles the commands for agents and scripts. It reports false
// for a normal start.
func runSubcommand() bool {
	if len(os.Args) < 2 {
		return false
	}
	ctx, name, args := context.Background(), os.Args[1], os.Args[2:]
	help := slices.Contains([]string{"-h", "-help", "--help", "help"}, name)
	if !help && strings.HasPrefix(name, "-") {
		return false // Installers, Windows and services start the app with options.
	}
	process.RestoreOutput()
	var code int
	var err error
	switch {
	case help:
		printUsage(os.Stdout)
	case name == "mcp":
		// Its errors never use exit code 2, which refuses the action of a hook.
		err = taskmcp.Run(ctx, args, releaseVersion)
	case name == "ssh":
		code, err = taskmcp.RunPeerSSH(ctx, args, os.Stdout, os.Stderr)
	default:
		printUsage(os.Stderr)
		code, err = 2, fmt.Errorf("unknown command %q", name)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = max(code, 1)
	}
	if code != 0 {
		os.Exit(code)
	}
	return true
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `Commands for agents and scripts:
  mcp   serve the tools for coding agents on standard input and output,
        "mcp -h" lists its options`)
	if runtime.GOOS == "windows" {
		fmt.Fprintln(w, `  ssh list | check <device> | request <device> | git-status <device>
        use the devices of the project that shares the current folder
In PowerShell, append "| Out-Host" to wait for the output and to set $LASTEXITCODE.`)
	}
	flag.CommandLine.SetOutput(w)
	flag.PrintDefaults() // The headless agent has options.
}
