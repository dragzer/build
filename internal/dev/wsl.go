package dev

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// RunWSL implements `dzb wsl ...` on Windows: cross-compile the Linux dzb,
// copy it into the default WSL distro and forward the command there, running
// the same `local` implementation inside WSL. The TTY is inherited, so the
// TUI renders in the Windows terminal.
func RunWSL(args []string, out io.Writer) error {
	if runtime.GOOS != "windows" {
		return errors.New("the wsl mode is only available on Windows")
	}
	distro := os.Getenv("WSL_DISTRO_NAME")
	var rest []string
	force := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--distro":
			if i+1 >= len(args) {
				return errors.New("--distro requires a value")
			}
			i++
			distro = args[i]
		case "--force":
			force = true
		default:
			rest = append(rest, args[i])
		}
	}
	paths, err := ResolvePaths()
	if err != nil {
		return err
	}
	rootWsl, err := wslPath(paths.Root)
	if err != nil {
		return err
	}
	if !force && strings.HasPrefix(rootWsl, "/mnt/") {
		return fmt.Errorf(
			"the repository is on a Windows drive (%s): WSL cannot watch edits made from Windows (no inotify); move the checkout into the WSL filesystem (e.g. ~/code) and retry, or pass --force",
			paths.Root)
	}

	linuxBin, err := buildLinuxDzb(paths, out)
	if err != nil {
		return err
	}
	// Seed the staged dzb with the cross-compiled binary so the WSL-side
	// `local` flow finds it fresh and never needs a Go toolchain (air
	// rebuilds invoke the staged binary).
	staged := filepath.Join(paths.Build, "bin", "dzb")
	if err := seedStagedDzb(linuxBin, staged); err != nil {
		return fmt.Errorf("seed staged dzb: %w", err)
	}
	linuxBinWsl, err := wslPath(linuxBin)
	if err != nil {
		return err
	}
	airBin, err := buildLinuxAir(paths, out)
	if err != nil {
		return err
	}
	airBinWsl, err := wslPath(airBin)
	if err != nil {
		return err
	}
	buildWsl, err := wslPath(paths.Build)
	if err != nil {
		return err
	}
	quoted := make([]string, len(rest))
	for i, a := range rest {
		quoted[i] = shellQuote(a)
	}
	// Inside WSL the dzb binary lives in ~/bin, so path discovery by walking
	// up from the executable cannot find the build repository; export
	// DRAGZ_BUILD_DIR explicitly. ~/bin is prepended to PATH so the WSL side
	// finds the seeded air binary without a Go toolchain.
	// rm before cp: replacing a running binary (air from a previous run) with
	// cp alone fails with ETXTBSY, while unlink+create is allowed.
	cmdline := fmt.Sprintf(
		"mkdir -p ~/bin && rm -f ~/bin/dzb ~/bin/air && cp %s ~/bin/dzb && chmod +x ~/bin/dzb && cp %s ~/bin/air && chmod +x ~/bin/air && export PATH=\"$HOME/bin:$PATH\" && export DRAGZ_BUILD_DIR=%s && cd %s && exec ~/bin/dzb local %s",
		linuxBinWsl, airBinWsl, shellQuote(buildWsl), shellQuote(rootWsl), strings.Join(quoted, " "))
	return runWSLCommand(out, distro, cmdline)
}

// runWSLCommand executes a shell command inside WSL with an inherited TTY.
func runWSLCommand(out io.Writer, distro, cmdline string) error {
	wslArgs := []string{}
	if distro != "" {
		wslArgs = append(wslArgs, "-d", distro)
	}
	// Login shell so provisioned toolchains (nvm, ~/.local/node, apt) are on
	// PATH. --exec passes argv verbatim; the plain `--` relay mangles complex
	// commands (quotes, redirects, &&) through the default shell.
	wslArgs = append(wslArgs, "--exec", "bash", "-lc", cmdline)
	cmd := exec.Command("wsl.exe", wslArgs...)
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("wsl: %w", err)
	}
	return nil
}

// wslPath maps a Windows path into the WSL filesystem via wslpath.
// wsl.exe relays the arguments after "--" through the Linux default shell,
// which swallows backslashes as escape characters ("C:\a\b" arrives as
// "C:ab"). Converting to forward slashes keeps the path intact; wslpath
// accepts forward-slash Windows paths.
func wslPath(winPath string) (string, error) {
	out, err := exec.Command("wsl.exe", "--exec", "wslpath", "-a", "-u", filepath.ToSlash(winPath)).Output()
	if err != nil {
		return "", fmt.Errorf("wslpath %s: %w", winPath, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// buildLinuxDzb cross-compiles the Linux dzb into bin/dev when stale.
func buildLinuxDzb(paths Paths, out io.Writer) (string, error) {
	target := filepath.Join(paths.DevDir(), "dzb-linux")
	info, err := os.Stat(target)
	stale := err != nil
	if !stale {
		exeTime := info.ModTime()
		for _, dir := range []string{
			filepath.Join(paths.Build, "cmd", "dzb"),
			filepath.Join(paths.Build, "internal"),
		} {
			if hasNewerFile(dir, exeTime) {
				stale = true
				break
			}
		}
		if !stale {
			for _, name := range []string{"go.mod", "go.sum"} {
				if fi, err := os.Stat(filepath.Join(paths.Build, name)); err == nil && fi.ModTime().After(exeTime) {
					stale = true
					break
				}
			}
		}
	}
	if !stale {
		return target, nil
	}
	if _, err := os.Stat(target); err == nil && sameFile(mustExecutable(), target) {
		// Never happens (we are a Windows exe), kept for safety.
		return target, nil
	}
	if out != nil {
		fmt.Fprintln(out, "==> cross-compiling dzb for WSL (linux/amd64)")
	}
	cmd := exec.Command("go", "build", "-o", target, "./cmd/dzb")
	cmd.Dir = paths.Build
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64")
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("dzb linux build failed: %w", err)
	}
	return target, nil
}

// airVersion is the pinned air-verse/air version used for hot reload.
const airVersion = "v1.61.7"

// buildLinuxAir cross-compiles the pinned air binary into bin/dev when missing
// so the WSL side needs no Go toolchain.
func buildLinuxAir(paths Paths, out io.Writer) (string, error) {
	target := filepath.Join(paths.DevDir(), "air-linux")
	if _, err := os.Stat(target); err == nil {
		return target, nil
	}
	if out != nil {
		fmt.Fprintln(out, "==> cross-compiling air for WSL (linux/amd64)")
	}
	// Cross-compiled installs refuse GOBIN and land in $GOPATH/bin/$GOOS_$GOARCH;
	// use a throwaway GOPATH but keep the shared module cache for downloads.
	modcache, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		return "", fmt.Errorf("go env GOMODCACHE: %w", err)
	}
	tmp := filepath.Join(paths.DevDir(), "air-install")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return "", err
	}
	cmd := exec.Command("go", "install", "github.com/air-verse/air@"+airVersion)
	cmd.Dir = paths.Build
	cmd.Env = append(os.Environ(),
		"CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64",
		"GOPATH="+tmp, "GOMODCACHE="+strings.TrimSpace(string(modcache)))
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		os.RemoveAll(tmp)
		return "", fmt.Errorf("air linux build failed: %w", err)
	}
	bin, err := findAirBin(tmp)
	if err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	if err := os.Rename(bin, target); err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	os.RemoveAll(tmp)
	return target, nil
}

// findAirBin locates the air binary inside the install directory.
func findAirBin(dir string) (string, error) {
	for _, name := range []string{
		"air",
		filepath.Join("linux_amd64", "air"),
		filepath.Join("bin", "linux_amd64", "air"),
	} {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("go install produced no air binary in %s", dir)
}

func mustExecutable() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return ""
}

// seedStagedDzb copies the cross-compiled Linux dzb to the staged path on the
// shared filesystem.
func seedStagedDzb(linuxBin, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	src, err := os.Open(linuxBin)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	defer dst.Close()
	if _, err := io.Copy(dst, src); err != nil {
		return err
	}
	return nil
}

// shellQuote quotes a value for POSIX shell single-quoted form.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
