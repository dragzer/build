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
	cmd := exec.Command("git", "-C", systemDir, "archive", "--format=tar", ref)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("staging: git archive %s: %w", ref, err)
	}
	tr := tar.NewReader(stdout)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = cmd.Wait()
			return fmt.Errorf("staging: read git archive: %w", err)
		}
		name := filepath.Clean(filepath.FromSlash(hdr.Name))
		if name == "." {
			continue
		}
		if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(os.PathSeparator)) {
			_ = cmd.Wait()
			return fmt.Errorf("staging: unsafe archive path %q", hdr.Name)
		}
		target := filepath.Join(dest, name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				_ = cmd.Wait()
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				_ = cmd.Wait()
				return err
			}
			mode := os.FileMode(hdr.Mode).Perm()
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				_ = cmd.Wait()
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				_ = cmd.Wait()
				return err
			}
			if err := out.Close(); err != nil {
				_ = cmd.Wait()
				return err
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				_ = cmd.Wait()
				return err
			}
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				_ = cmd.Wait()
				return fmt.Errorf("staging: symlink %s: %w", hdr.Name, err)
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("staging: git archive %s: %w: %s", ref, err, msg)
		}
		return fmt.Errorf("staging: git archive %s: %w", ref, err)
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

// PrepareBuildAssets copies non-source build assets (nginx configs, etc.) from
// the build repository into <staging>/.build-assets/<target>/ so Dockerfiles
// living outside the staging context can COPY them.
func PrepareBuildAssets(stagingRoot, buildDir string) error {
	if strings.TrimSpace(stagingRoot) == "" || strings.TrimSpace(buildDir) == "" {
		return nil
	}
	targetsDir := filepath.Join(buildDir, "targets")
	entries, err := os.ReadDir(targetsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var dirs []string
	var walk func(dir string)
	walk = func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			p := filepath.Join(dir, e.Name())
			if _, err := os.Stat(filepath.Join(p, "Dockerfile")); err == nil {
				dirs = append(dirs, p)
			}
			walk(p)
		}
	}
	for _, e := range entries {
		if e.IsDir() {
			p := filepath.Join(targetsDir, e.Name())
			if _, err := os.Stat(filepath.Join(p, "Dockerfile")); err == nil {
				dirs = append(dirs, p)
			}
			walk(p)
		}
	}
	for _, targetDir := range dirs {
		rel, err := filepath.Rel(targetsDir, targetDir)
		if err != nil {
			continue
		}
		dst := filepath.Join(stagingRoot, ".build-assets", rel)
		// Copy nginx*.conf and any assets/ subtree next to the Dockerfile.
		if matches, _ := filepath.Glob(filepath.Join(targetDir, "*.conf")); len(matches) > 0 {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return err
			}
			for _, m := range matches {
				if err := copyFile(m, filepath.Join(dst, filepath.Base(m))); err != nil {
					return err
				}
			}
		}
		if info, err := os.Stat(filepath.Join(targetDir, "assets")); err == nil && info.IsDir() {
			if err := copyDirWithOptions(filepath.Join(targetDir, "assets"), dst, true); err != nil {
				return err
			}
		}
	}
	return nil
}
