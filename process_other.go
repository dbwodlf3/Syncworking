//go:build !windows

package main

import "os/exec"

func prepareProcess(*exec.Cmd) {}
