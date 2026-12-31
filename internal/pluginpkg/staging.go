package pluginpkg

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// StagingOptions controls CreateStaging.
type StagingOptions struct {
	SystemDir string
	Ref       string // git ref (commit/tag/branch); empty exports the working tree
	Dest      string
	Force     bool
}

// CreateStaging builds a clean staging tree from a system checkout. With Ref
// set it exports the exact commit through `git archive` (no uncommitted or
// untracked files); without Ref it copies the working tree while excluding
// VCS metadata, dependency trees and build outputs.
func CreateStaging(opts StagingOptions) error {
	if strings.TrimSpace(opts.SystemDir) == "" || strings.TrimSpace(opts.Dest) == "" {
		return fmt.Errorf("staging: system dir and dest are required")
	}
	dest, err := filepath.Abs(opts.Dest)
	if err != nil {
		return err
	}
	if info, err := os.Stat(dest); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("staging: dest %s is not a directory", dest)
		}
		entries, err := os.ReadDir(dest)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			if !opts.Force {
				return fmt.Errorf("staging: dest %s is not empty (pass -force to replace it)", dest)
			}
			if err := os.RemoveAll(dest); err != nil {
				return err
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	if strings.TrimSpace(opts.Ref) != "" {
		if err := exportGitArchive(opts.SystemDir, opts.Ref, dest); err != nil {
			return err
		}
	} else if err := copyTreeClean(opts.SystemDir, dest); err != nil {
		return err
	}
	return initStagingManifest(dest)
}

// initStagingManifest seeds an empty staging manifest so every staged tree,
// including plugin-less editions such as core, has a manifest to inspect.
func initStagingManifest(dest string) error {
	sm := StagingManifest{SchemaVersion: 1, Plugins: []StagingPlugin{}}
	data, err := json.MarshalIndent(sm, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dest, StagingManifestFile), append(data, '\n'), 0o644)
}

func exportGitArchive(systemDir, ref, dest string) error {
	// Write the archive to a temp file instead of streaming the pipe: on
	// Windows a child git.exe can deadlock writing a large tar stream into a
	// pipe that the parent fills slowly, so a self-contained file keeps the
	// extraction independent of child-process pipe scheduling.
	tmpTar, err := os.CreateTemp("", "dragz-archive-*.tar")
	if err != nil {
		return err
	}
	tmpName := tmpTar.Name()
	defer os.Remove(tmpName)
	tmpTar.Close()

	var stderr bytes.Buffer
	cmd := exec.Command("git", "-C", systemDir, "archive", "--format=tar", "-o", tmpName, ref)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("staging: git archive %s: %w: %s", ref, err, msg)
		}
		return fmt.Errorf("staging: git archive %s: %w", ref, err)
	}
	f, err := os.Open(tmpName)
	if err != nil {
		return err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("staging: read git archive: %w", err)
		}
		name := filepath.Clean(filepath.FromSlash(hdr.Name))
		if name == "." {
			continue
		}
		if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("staging: unsafe archive path %q", hdr.Name)
		}
		target := filepath.Join(dest, name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode).Perm()
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return fmt.Errorf("staging: symlink %s: %w", hdr.Name, err)
			}
		}
	}
	return nil
}

// copyTreeClean copies a working tree, skipping noise dirs and build outputs.
func copyTreeClean(src, dst string) error {
	extraSkip := map[string]bool{
		"docs/developer/build": true,
		".screenshots":         true,
	}
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			if noiseDirs[d.Name()] || extraSkip[relSlash] {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if strings.HasSuffix(d.Name(), ".log") {
			return nil
		}
		return copyFile(path, filepath.Join(dst, rel))
	})
}

// PrepareBuildAssets copies the non-source deploy assets from the build
// repository into <staging>/.build-assets/deploy/ so the Dockerfiles in
// deploy/docker can COPY context-relative files when the assembled staging
// root is the Docker build context:
//
//	<staging>/.build-assets/deploy/docker/   Dockerfile.server, Dockerfile.admin, nginx.conf
//	<staging>/.build-assets/deploy/config/   server/*.yaml, postgres/postgres-init.sql
//
// The build repository's root .dockerignore is seeded as <staging>/.dockerignore
// when the staging root does not have one yet. Scripts, compose files and
// .env.example stay in the build repository: they run from there, not from the
// build context.
func PrepareBuildAssets(stagingRoot, buildDir string) error {
	if strings.TrimSpace(stagingRoot) == "" || strings.TrimSpace(buildDir) == "" {
		return nil
	}
	deployDir := filepath.Join(buildDir, "deploy")
	info, err := os.Stat(deployDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return nil
	}
	dst := filepath.Join(stagingRoot, ".build-assets", "deploy")
	for _, sub := range []string{"docker", "config"} {
		src := filepath.Join(deployDir, sub)
		if _, err := os.Stat(src); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		target := filepath.Join(dst, sub)
		if err := os.RemoveAll(target); err != nil {
			return err
		}
		if err := copyDirWithOptions(src, target, false); err != nil {
			return err
		}
	}
	ignore := filepath.Join(buildDir, ".dockerignore")
	if _, err := os.Stat(ignore); err == nil {
		target := filepath.Join(stagingRoot, ".dockerignore")
		if _, err := os.Stat(target); os.IsNotExist(err) {
			return copyFile(ignore, target)
		}
	}
	return nil
}
