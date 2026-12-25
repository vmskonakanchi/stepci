package engine

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/vmskonakanchi/stepci/internal/workflow"
)

const (
	githubEnvFilePath    = "/github/workflow/_env"
	githubPathFilePath   = "/github/workflow/_path"
	githubOutputFilePath = "/github/workflow/_output"
	stepScriptPath       = "/tmp/.stepci_step.sh"
)

// DockerEngine wraps the Docker/Moby Engine API and tracks created resources for cleanup.
type DockerEngine struct {
	cli *client.Client

	mu         sync.Mutex
	containers []string
	images     []string
}

// NewDockerEngine initializes a Docker client from environment variables.
func NewDockerEngine() (*DockerEngine, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, fmt.Errorf("initialize Docker client: %w", err)
	}
	return &DockerEngine{cli: cli}, nil
}

// Ping verifies that the Docker daemon is reachable.
func (d *DockerEngine) Ping(ctx context.Context) error {
	if _, err := d.cli.Info(ctx, client.InfoOptions{}); err != nil {
		return fmt.Errorf("connect to Docker daemon (is Docker running?): %w", err)
	}
	return nil
}

// Close closes the underlying HTTP client.
func (d *DockerEngine) Close() error {
	return d.cli.Close()
}

// EnsureImage checks if an image exists locally and pulls it if missing.
func (d *DockerEngine) EnsureImage(ctx context.Context, image string, logOut io.Writer) error {
	_, err := d.cli.ImageInspect(ctx, image)
	if err == nil {
		return nil
	}

	if logOut != nil {
		fmt.Fprintf(logOut, "Pulling image %s...\n", image)
	}
	resp, err := d.cli.ImagePull(ctx, image, client.ImagePullOptions{})
	if err != nil {
		return fmt.Errorf("pull image %s: %w", image, err)
	}
	defer resp.Close()

	if err := resp.Wait(ctx); err != nil {
		return fmt.Errorf("wait for image pull %s: %w", image, err)
	}
	return nil
}

// StartContainer creates and starts an idle container from `image` ready for `Exec` steps.
func (d *DockerEngine) StartContainer(ctx context.Context, image, workDir string, env []string) (string, error) {
	cfg := &container.Config{
		Image:      image,
		WorkingDir: workDir,
		Env:        env,
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd:        []string{"trap 'exit 0' TERM INT; while true; do sleep 3600 & wait $!; done"},
		Labels: map[string]string{
			"stepci.managed": "true",
		},
	}

	created, err := d.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: cfg,
	})
	if err != nil {
		return "", fmt.Errorf("create container from %s: %w", image, err)
	}

	d.trackContainer(created.ID)

	if _, err := d.cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return "", fmt.Errorf("start container %s: %w", shortID(created.ID), err)
	}
	return created.ID, nil
}

// CopyWorkspace copies the local workspace into destDir and initializes GitHub runner files.
func (d *DockerEngine) CopyWorkspace(ctx context.Context, containerID, srcDir, destDir string) error {
	prepCmd := fmt.Sprintf("mkdir -p %q /github/workflow && : > %q && : > %q && : > %q", destDir, githubEnvFilePath, githubPathFilePath, githubOutputFilePath)
	exitCode, err := d.ExecCommand(ctx, containerID, []string{"/bin/sh", "-c", prepCmd}, "/", nil, io.Discard, io.Discard)
	if err != nil || exitCode != 0 {
		return fmt.Errorf("prepare workspace dirs (exit %d): %w", exitCode, err)
	}

	tarBuf, err := CreateWorkspaceTar(srcDir)
	if err != nil {
		return err
	}

	_, err = d.cli.CopyToContainer(ctx, containerID, client.CopyToContainerOptions{
		DestinationPath:           destDir,
		Content:                   bytes.NewReader(tarBuf.Bytes()),
		AllowOverwriteDirWithFile: true,
	})
	if err != nil {
		return fmt.Errorf("copy workspace to container: %w", err)
	}

	// Also mark destDir safe for Git in case the container runs as a non-root user.
	safeGitCmd := fmt.Sprintf("if command -v git >/dev/null 2>&1; then git config --global --add safe.directory %q || true; fi", destDir)
	_, _ = d.ExecCommand(ctx, containerID, []string{"/bin/sh", "-c", safeGitCmd}, "/", nil, io.Discard, io.Discard)
	return nil
}

// ExecStep writes the step script into the container and executes it with the configured shell.
func (d *DockerEngine) ExecStep(
	ctx context.Context,
	containerID string,
	script string,
	shellSpec string,
	workDir string,
	env []string,
	stdout io.Writer,
	stderr io.Writer,
) (int, error) {
	// Ensure working directory exists only if default workspace; custom working-directory is expected to exist.
	tarBuf, err := CreateSingleFileTar(path.Base(stepScriptPath), []byte(script), 0o755)
	if err != nil {
		return -1, fmt.Errorf("package step script: %w", err)
	}
	if _, err := d.cli.CopyToContainer(ctx, containerID, client.CopyToContainerOptions{
		DestinationPath:           path.Dir(stepScriptPath),
		Content:                   bytes.NewReader(tarBuf.Bytes()),
		AllowOverwriteDirWithFile: true,
	}); err != nil {
		return -1, fmt.Errorf("copy step script into container: %w", err)
	}

	cmd := buildShellCommand(shellSpec, stepScriptPath)
	return d.ExecCommand(ctx, containerID, cmd, workDir, env, stdout, stderr)
}

func buildShellCommand(shellSpec, scriptPath string) []string {
	trimmed := strings.TrimSpace(shellSpec)
	switch trimmed {
	case "":
		// GitHub Actions Linux default: bash -eo pipefail, falling back to sh -e if bash is absent.
		return []string{"/bin/sh", "-c", fmt.Sprintf(
			"if command -v bash >/dev/null 2>&1; then exec bash --noprofile --norc -eo pipefail %s; else exec sh -e %s; fi",
			scriptPath, scriptPath,
		)}
	case "bash":
		return []string{"bash", "--noprofile", "--norc", "-eo", "pipefail", scriptPath}
	case "sh":
		return []string{"sh", "-e", scriptPath}
	case "python":
		return []string{"/bin/sh", "-c", fmt.Sprintf(
			"if command -v python3 >/dev/null 2>&1; then exec python3 %s; else exec python %s; fi",
			scriptPath, scriptPath,
		)}
	default:
		if strings.Contains(trimmed, "{0}") {
			expanded := strings.ReplaceAll(trimmed, "{0}", scriptPath)
			return []string{"/bin/sh", "-c", expanded}
		}
		return []string{"/bin/sh", "-c", fmt.Sprintf("%s %s", trimmed, scriptPath)}
	}
}

// ExecCommand executes a command inside a running container and streams demultiplexed stdout/stderr.
func (d *DockerEngine) ExecCommand(
	ctx context.Context,
	containerID string,
	cmd []string,
	workDir string,
	env []string,
	stdout io.Writer,
	stderr io.Writer,
) (int, error) {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	created, err := d.cli.ExecCreate(ctx, containerID, client.ExecCreateOptions{
		AttachStdout: true,
		AttachStderr: true,
		WorkingDir:   workDir,
		Env:          env,
		Cmd:          cmd,
	})
	if err != nil {
		return -1, fmt.Errorf("exec create: %w", err)
	}

	attached, err := d.cli.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return -1, fmt.Errorf("exec attach: %w", err)
	}
	defer attached.Close()

	if _, err := stdcopy.StdCopy(stdout, stderr, attached.Reader); err != nil {
		return -1, fmt.Errorf("stream exec output: %w", err)
	}

	inspected, err := d.cli.ExecInspect(ctx, created.ID, client.ExecInspectOptions{})
	if err != nil {
		return -1, fmt.Errorf("exec inspect: %w", err)
	}
	return inspected.ExitCode, nil
}

// ReadAndResetGitHubFiles reads $GITHUB_ENV, $GITHUB_PATH, and $GITHUB_OUTPUT, then truncates them.
func (d *DockerEngine) ReadAndResetGitHubFiles(ctx context.Context, containerID string) (GitHubFiles, error) {
	envBytes, err := d.readContainerFile(ctx, containerID, githubEnvFilePath)
	if err != nil {
		return GitHubFiles{}, err
	}
	pathBytes, err := d.readContainerFile(ctx, containerID, githubPathFilePath)
	if err != nil {
		return GitHubFiles{}, err
	}
	outBytes, err := d.readContainerFile(ctx, containerID, githubOutputFilePath)
	if err != nil {
		return GitHubFiles{}, err
	}
	files := GitHubFiles{
		Env:    parseGitHubEnv(envBytes),
		Path:   parseGitHubPath(pathBytes),
		Output: workflow.ParseGitHubOutput(outBytes),
	}
	if len(envBytes) > 0 || len(pathBytes) > 0 || len(outBytes) > 0 {
		clearCmd := fmt.Sprintf(": > %q && : > %q && : > %q", githubEnvFilePath, githubPathFilePath, githubOutputFilePath)
		_, _ = d.ExecCommand(ctx, containerID, []string{"/bin/sh", "-c", clearCmd}, "/", nil, io.Discard, io.Discard)
	}
	return files, nil
}

func (d *DockerEngine) readContainerFile(ctx context.Context, containerID, containerPath string) ([]byte, error) {
	res, err := d.cli.CopyFromContainer(ctx, containerID, client.CopyFromContainerOptions{
		SourcePath: containerPath,
	})
	if err != nil {
		// File may not exist in custom containers that haven't created it yet.
		return nil, nil
	}
	defer res.Content.Close()

	tr := tar.NewReader(res.Content)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeReg {
			return io.ReadAll(tr)
		}
	}
}

func parseGitHubEnv(data []byte) map[string]string {
	out := make(map[string]string)
	if len(data) == 0 {
		return out
	}

	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			continue
		}
		if idx := strings.Index(line, "<<"); idx > 0 {
			key := strings.TrimSpace(line[:idx])
			delim := line[idx+2:]
			var valLines []string
			for scanner.Scan() {
				nextLine := strings.TrimRight(scanner.Text(), "\r")
				if nextLine == delim {
					break
				}
				valLines = append(valLines, nextLine)
			}
			out[key] = strings.Join(valLines, "\n")
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			out[strings.TrimSpace(k)] = v
		}
	}
	return out
}

func parseGitHubPath(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	var paths []string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimRight(scanner.Text(), "\r"))
		if line != "" {
			paths = append(paths, line)
		}
	}
	return paths
}

// CommitSnapshot commits a container's current filesystem into a snapshot image.
func (d *DockerEngine) CommitSnapshot(ctx context.Context, containerID, comment string) (string, error) {
	res, err := d.cli.ContainerCommit(ctx, containerID, client.ContainerCommitOptions{
		Comment: comment,
	})
	if err != nil {
		return "", fmt.Errorf("commit snapshot from container %s: %w", shortID(containerID), err)
	}
	d.trackImage(res.ID)
	return res.ID, nil
}

// RemoveContainer force-removes a container and drops it from tracking if successful.
func (d *DockerEngine) RemoveContainer(ctx context.Context, containerID string) error {
	if containerID == "" {
		return nil
	}
	_, err := d.cli.ContainerRemove(ctx, containerID, client.ContainerRemoveOptions{
		Force:         true,
		RemoveVolumes: true,
	})
	return err
}

// Cleanup removes all tracked containers and snapshot images unless keep is true.
func (d *DockerEngine) Cleanup(ctx context.Context, keep bool, out io.Writer) {
	if keep {
		if out != nil {
			fmt.Fprintln(out, "Preserving temporary containers and snapshot images (--keep).")
		}
		return
	}

	d.mu.Lock()
	containers := append([]string(nil), d.containers...)
	images := append([]string(nil), d.images...)
	d.containers = nil
	d.images = nil
	d.mu.Unlock()

	for i := len(containers) - 1; i >= 0; i-- {
		_, _ = d.cli.ContainerRemove(ctx, containers[i], client.ContainerRemoveOptions{
			Force:         true,
			RemoveVolumes: true,
		})
	}
	for i := len(images) - 1; i >= 0; i-- {
		_, _ = d.cli.ImageRemove(ctx, images[i], client.ImageRemoveOptions{
			Force:         true,
			PruneChildren: true,
		})
	}
}

func (d *DockerEngine) trackContainer(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.containers = append(d.containers, id)
}

func (d *DockerEngine) trackImage(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.images = append(d.images, id)
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
