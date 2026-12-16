package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/moby/moby/client"
	"github.com/vmskonakanchi/stepci/internal/workflow"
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
		WorkingDir:   "/",
		Env:          env,
		Cmd:          buildInteractiveShellCmd(workDir),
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

func buildInteractiveShellCmd(workDir string) []string {
	target := strings.TrimSpace(workDir)
	if target == "" {
		target = workflow.DefaultWorkspaceDir
	}
	script := fmt.Sprintf(
		`if ! cd %s 2>/dev/null; then printf '[stepci] working-directory %%s does not exist; falling back to %s\r\n' %s; cd %s 2>/dev/null || cd /; fi; if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi`,
		shellQuote(target),
		workflow.DefaultWorkspaceDir,
		shellQuote(target),
		shellQuote(workflow.DefaultWorkspaceDir),
	)
	return []string{"/bin/sh", "-c", script}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}
