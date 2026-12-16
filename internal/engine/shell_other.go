//go:build windows

package engine

import (
	"context"
	"io"
	"os"
)

func watchTerminalResize(_ context.Context, _ int, _ func(w, h uint)) func() {
	return func() {}
}

func forwardStdinToConn(_ context.Context, _ int, stdin *os.File, dst io.Writer, closeWrite func() error, _ <-chan struct{}) {
	_, _ = io.Copy(dst, stdin)
	_ = closeWrite()
}
