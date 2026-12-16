//go:build !windows

package engine

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func watchTerminalResize(ctx context.Context, fd int, onResize func(w, h uint)) func() {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGWINCH)

	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-sigCh:
				if w, h, err := term.GetSize(fd); err == nil {
					onResize(uint(w), uint(h))
				}
			case <-done:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	return func() {
		signal.Stop(sigCh)
		close(done)
	}
}

// forwardStdinToConn polls stdin with a short timeout so the goroutine exits cleanly
// when the container shell ends, without stealing the next REPL keystroke.
func forwardStdinToConn(ctx context.Context, fd int, stdin *os.File, dst io.Writer, closeWrite func() error, done <-chan struct{}) {
	buf := make([]byte, 1024)
	pfd := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}

	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		default:
		}

		n, err := unix.Poll(pfd, 40)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return
		}
		if n == 0 {
			continue
		}
		if pfd[0].Revents&(unix.POLLERR|unix.POLLNVAL) != 0 {
			return
		}
		if pfd[0].Revents&(unix.POLLIN|unix.POLLHUP) != 0 {
			nr, rerr := stdin.Read(buf)
			if nr > 0 {
				if _, werr := dst.Write(buf[:nr]); werr != nil {
					return
				}
			}
			if rerr != nil {
				_ = closeWrite()
				return
			}
		}
	}
}
