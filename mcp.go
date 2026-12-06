package main

import (
	"context"
	"log"
	"os"

	"github.com/dbwodlf3/Syncworking/internal/taskmcp"
)

func runMCP() bool {
	if len(os.Args) < 2 || os.Args[1] != "mcp" {
		return false
	}
	if err := taskmcp.Run(context.Background(), os.Args[2:], releaseVersion); err != nil {
		log.Fatal(err)
	}
	return true
}
