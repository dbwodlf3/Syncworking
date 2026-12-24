//go:build !windows

package peerrun

import (
	"context"
	"errors"
	"io"
)

func Execute(context.Context, Command, uint64, io.Writer) (Exit, error) {
	return Exit{}, errors.New("this PC does not run commands for others")
}
