package engine

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/moby/moby/client"
	"golang.org/x/term"
)

// OpenInteractiveShell attaches an interactive bash/sh TTY session inside the running container.
func (d *DockerEngine) OpenInteractiveShell(ctx context.Context, containerID, workDir string, env []string) error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return fmt.Errorf("cannot open interactive shell: stdin is not a terminal")
	}

	width, height, err := term.GetSize(fd)
	if err != nil {
		width, height = 80, 24
	}

	created, err := d.cli.ExecCreate(ctx, containerID, client.ExecCreateOptions{
		TTY:          true,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		ConsoleSize:  client.ConsoleSize{Height: uint(height), Width: uint(width)},
		WorkingDir:   workDir,
		Env:          env,
		Cmd: []string{
			"/bin/sh", "-c",
			"if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi",
		},
	})
	if err != nil {
		return fmt.Errorf("create shell exec: %w", err)
	}

	attached, err := d.cli.ExecAttach(ctx, created.ID, client.ExecAttachOptions{
		TTY:         true,
		ConsoleSize: client.ConsoleSize{Height: uint(height), Width: uint(width)},
	})
	if err != nil {
		return fmt.Errorf("attach shell exec: %w", err)
	}
	defer attached.Close()

	oldState, err := term.MakeRaw(fd)
	if err != nil {
		return fmt.Errorf("set raw terminal: %w", err)
	}
	defer func() {
		_ = term.Restore(fd, oldState)
	}()

	stopResize := watchTerminalResize(ctx, fd, func(w, h uint) {
		_, _ = d.cli.ExecResize(ctx, created.ID, client.ExecResizeOptions{
			Width:  w,
			Height: h,
		})
	})
	defer stopResize()

	errCh := make(chan error, 2)
	go func() {
		_, copyErr := io.Copy(os.Stdout, attached.Reader)
		errCh <- copyErr
	}()
	go func() {
		_, _ = io.Copy(attached.Conn, os.Stdin)
		_ = attached.CloseWrite()
	}()

	select {
	case copyErr := <-errCh:
		return copyErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
