package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/dbwodlf3/Syncworking/internal/taskmcp"
)

func runSubcommand() bool {
	if len(os.Args) < 2 {
		return false
	}
	ctx, args := context.Background(), os.Args[2:]
	switch os.Args[1] {
	case "mcp":
		if err := taskmcp.Run(ctx, args, releaseVersion); err != nil {
			log.Fatal(err)
		}
	case "ssh":
		code, err := taskmcp.RunPeerSSH(ctx, args, os.Stdout, os.Stderr)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			if code == 0 {
				code = 1
			}
		}
		os.Exit(code)
	default:
		return false
	}
	return true
}
