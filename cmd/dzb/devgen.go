package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/dragzer/build/internal/pluginpkg"
)

// devbuild is invoked by both air instances (admin-api and jobs-runner) when
// the same Go source changes. Serializing the `go build` step lets the second
// invocation reuse the packages the first one compiled in the shared Go build
// cache, instead of both compiling the same dependency graph at once.
const (
	devBuildLockDir     = ".devbuild.lock"
	devBuildLockStale   = 15 * time.Minute
	devBuildLockTimeout = 10 * time.Minute
)

func acquireDevBuildLock(genDir string) (func(), error) {
	if err := os.MkdirAll(genDir, 0o755); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(genDir, devBuildLockDir)
	deadline := time.Now().Add(devBuildLockTimeout)
	for {
		err := os.Mkdir(lockPath, 0o755)
		if err == nil {
			return func() { _ = os.RemoveAll(lockPath) }, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("devbuild: lock %s: %w", lockPath, err)
		}
		if info, statErr := os.Stat(lockPath); statErr == nil && time.Since(info.ModTime()) > devBuildLockStale {
			_ = os.RemoveAll(lockPath)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("devbuild: timed out waiting for lock %s", lockPath)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func cmdDevGen(args []string) error {
	fs := newFlagSet("devgen")
	system := fs.String("system", ".", "system checkout root (contains server/ and admin/)")
	gen := fs.String("gen", "", "generated output directory (required)")
	pluginFlags := multiFlag{}
	fs.Var(&pluginFlags, "plugin", "id=dir local plugin repository (repeatable, in dependency order)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb devgen -system SYSTEM_DIR -gen GEN_DIR -plugin id=dir [-plugin id=dir]...")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*gen) == "" {
		return errors.New("-gen is required")
	}
	plugins, err := parseDevGenPlugins(pluginFlags)
	if err != nil {
		return err
	}
	res, err := pluginpkg.DevGen(pluginpkg.DevGenOptions{
		SystemDir: *system,
		GenDir:    *gen,
		Plugins:   plugins,
	})
	if err != nil {
		return err
	}
	fmt.Printf(
		"devgen: %d plugin(s) %s, %d overlay entries, %d file(s) updated -> %s\n",
		len(res.Plugins),
		strings.Join(res.Plugins, ","),
		res.OverlayEntries,
		res.UpdatedFiles,
		res.GenDir,
	)
	return nil
}

// cmdDevBuild refreshes the generated tree from devgen.json, then runs
// `go build -overlay` from the host server/ directory. It is the build command
// air invokes on every change, so the overlay always lists the current files
// (including newly added or deleted plugin files).
func cmdDevBuild(args []string) error {
	fs := newFlagSet("devbuild")
	gen := fs.String("gen", "", "generated dir created by `dzb devgen` (required)")
	pkg := fs.String("pkg", "./cmd/admin-api", "Go package to build (relative to server/)")
	out := fs.String("out", "", "output binary path (required; relative to the current directory)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb devbuild -gen GEN_DIR -pkg ./cmd/admin-api -out BIN")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*gen) == "" || strings.TrimSpace(*out) == "" {
		return errors.New("-gen and -out are required")
	}
	absGen, err := filepath.Abs(*gen)
	if err != nil {
		return err
	}
	meta, err := pluginpkg.ReadDevGenMeta(absGen)
	if err != nil {
		return err
	}
	opts := pluginpkg.DevGenOptions{SystemDir: meta.SystemDir, GenDir: absGen}
	for _, p := range meta.Plugins {
		opts.Plugins = append(opts.Plugins, pluginpkg.DevGenPlugin{ID: p.ID, Dir: p.Dir})
	}
	if _, err := pluginpkg.DevGen(opts); err != nil {
		return err
	}
	absOut, err := filepath.Abs(*out)
	if err != nil {
		return err
	}
	unlock, err := acquireDevBuildLock(absGen)
	if err != nil {
		return err
	}
	defer unlock()
	goArgs := []string{
		"build",
		"-buildvcs=false",
		"-overlay", filepath.Join(absGen, "overlay.json"),
		"-o", absOut,
		*pkg,
	}
	cmd := exec.Command("go", goArgs...)
	cmd.Dir = filepath.Join(meta.SystemDir, "server")
	cmd.Env = os.Environ()
	cmd.Stdout = os.Stdout
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			fmt.Fprintln(os.Stderr, msg)
		}
		return fmt.Errorf("go build %s failed: %w", *pkg, err)
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
	}
	fmt.Printf("devbuild: built %s -> %s\n", *pkg, absOut)
	return nil
}

func parseDevGenPlugins(items []string) ([]pluginpkg.DevGenPlugin, error) {
	out := make([]pluginpkg.DevGenPlugin, 0, len(items))
	for _, item := range items {
		id, dir, ok := strings.Cut(item, "=")
		if !ok || strings.TrimSpace(id) == "" || strings.TrimSpace(dir) == "" {
			return nil, fmt.Errorf("invalid -plugin %q (want id=dir)", item)
		}
		out = append(out, pluginpkg.DevGenPlugin{
			ID:  strings.TrimSpace(id),
			Dir: strings.TrimSpace(dir),
		})
	}
	return out, nil
}
