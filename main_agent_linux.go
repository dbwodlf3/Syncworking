//go:build headless

package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/dbwodlf3/Syncworking/internal/desktop"
)

func main() {
	home, _ := os.UserHomeDir()
	stateHome := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(stateHome) && filepath.IsAbs(home) {
		stateHome = filepath.Join(home, ".local", "state")
	}
	var options desktop.AgentOptions
	version := flag.Bool("version", false, "print the agent version and exit")
	flag.StringVar(&options.StateDir, "state-dir", filepath.Join(stateHome, "syncworking-agent"), "persistent, private directory for this agent's identity and project")
	flag.StringVar(&options.Workspace, "workspace", filepath.Join(home, "Syncworking"), "directory for received project folders")
	flag.StringVar(&options.InviteFile, "invite-file", "", "file containing a Manager connection code, for the first start, to move to another Manager or to return to one that revoked this agent")
	flag.StringVar(&options.Name, "name", "", "device name shown to the Manager (defaults to the hostname)")
	flag.StringVar(&options.Syncthing, "syncthing", "", "Syncthing 2.x executable (defaults to bundled executable or PATH)")
	flag.IntVar(&options.SyncPort, "sync-port", 22001, "stable IPv4 TCP sync port for this agent")
	flag.IntVar(&options.APIPort, "api-port", -1, "loopback TCP port for the local agent API (automatic by default, 0 disables it)")
	if runSubcommand() {
		return
	}
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if *version {
		if releaseVersion == "" {
			releaseVersion = "dev"
		}
		fmt.Println("syncworking-agent", releaseVersion)
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := desktop.RunAgent(ctx, options, ignoreTemplate, log.Default()); err != nil {
		log.Fatal(err)
	}
}
