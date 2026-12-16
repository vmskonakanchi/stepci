package engine

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CreateWorkspaceTar builds an in-memory tar archive of rootDir to stream into /github/workspace.
// Inside a Git repo, it uses `git ls-files --cached --others --exclude-standard` so tracked files
// and uncommitted non-ignored edits are included while .gitignore is respected (not .dockerignore).
func CreateWorkspaceTar(rootDir string) (*bytes.Buffer, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace path: %w", err)
	}

	relFiles, isGit, err := collectWorkspaceFiles(absRoot)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)

	for _, rel := range relFiles {
		fullPath := filepath.Join(absRoot, rel)
		info, err := os.Lstat(fullPath)
		if err != nil {
			// Skip files deleted in working tree but still in git index.
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("stat %s: %w", rel, err)
		}

		var linkTarget string
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err = os.Readlink(fullPath)
			if err != nil {
				return nil, fmt.Errorf("readlink %s: %w", rel, err)
			}
		}

		hdr, err := tar.FileInfoHeader(info, linkTarget)
		if err != nil {
			return nil, fmt.Errorf("tar header %s: %w", rel, err)
		}
		normalizeTarHeader(hdr, filepath.ToSlash(rel))

		if err := tw.WriteHeader(hdr); err != nil {
			return nil, fmt.Errorf("write tar header %s: %w", rel, err)
		}

		if info.Mode().IsRegular() {
			f, err := os.Open(fullPath)
			if err != nil {
				return nil, fmt.Errorf("open %s: %w", rel, err)
			}
			_, copyErr := io.Copy(tw, f)
			closeErr := f.Close()
			if copyErr != nil {
				return nil, fmt.Errorf("copy %s to tar: %w", rel, copyErr)
			}
			if closeErr != nil {
				return nil, fmt.Errorf("close %s: %w", rel, closeErr)
			}
		}
	}

	// Include .git directory when inside a Git repository (and small enough) so commands like
	// `git rev-parse` or `git status` inside CI steps work properly.
	if isGit {
		gitDir := filepath.Join(absRoot, ".git")
		if info, err := os.Stat(gitDir); err == nil && info.IsDir() {
			if err := addDirToTar(tw, absRoot, ".git"); err != nil {
				return nil, err
			}
		}
	}

	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("close workspace tar: %w", err)
	}
	return &buf, nil
}

func collectWorkspaceFiles(absRoot string) ([]string, bool, error) {
	if _, err := os.Stat(filepath.Join(absRoot, ".git")); err == nil {
		if _, lookErr := exec.LookPath("git"); lookErr == nil {
			cmd := exec.Command("git", "-C", absRoot, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
			out, err := cmd.Output()
			if err == nil {
				parts := bytes.Split(out, []byte{0})
				files := make([]string, 0, len(parts))
				for _, p := range parts {
					if len(p) > 0 {
						files = append(files, string(p))
					}
				}
				return files, true, nil
			}
		}
	}

	// Fallback when not in a Git repo: walk files, skipping common heavy directories.
	skipDirs := map[string]bool{
		".git":         true,
		"node_modules": true,
		"target":       true,
		".stepci":      true,
	}
	var files []string
	err := filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == absRoot {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if skipDirs[name] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(absRoot, p)
		if err != nil {
			return err
		}
		files = append(files, rel)
		return nil
	})
	return files, false, err
}

func addDirToTar(tw *tar.Writer, absRoot, relDir string) error {
	start := filepath.Join(absRoot, relDir)
	return filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(absRoot, p)
		if err != nil {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		var linkTarget string
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err = os.Readlink(p)
			if err != nil {
				return err
			}
		}
		hdr, err := tar.FileInfoHeader(info, linkTarget)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if info.IsDir() && !strings.HasSuffix(name, "/") {
			name += "/"
		}
		normalizeTarHeader(hdr, name)
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(tw, f)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
		return nil
	})
}

// CreateSingleFileTar builds an in-memory tar containing a single file at `name`.
func CreateSingleFileTar(name string, content []byte, mode int64) (*bytes.Buffer, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	hdr := &tar.Header{
		Name: strings.TrimPrefix(filepath.ToSlash(name), "/"),
		Mode: mode,
		Size: int64(len(content)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return nil, err
	}
	if _, err := tw.Write(content); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return &buf, nil
}

// normalizeTarHeader resets host UID/GID ownership to root (0:0) so Git and build tools
// inside root containers do not hit `dubious ownership` errors on copied workspaces.
func normalizeTarHeader(hdr *tar.Header, name string) {
	hdr.Name = name
	hdr.Uid = 0
	hdr.Gid = 0
	hdr.Uname = ""
	hdr.Gname = ""
}
