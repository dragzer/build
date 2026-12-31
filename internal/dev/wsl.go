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
	linuxBinWsl, err := wslPath(linuxBin)
	if err != nil {
		return err
	}
	quoted := make([]string, len(rest))
	for i, a := range rest {
		quoted[i] = shellQuote(a)
	}
	cmdline := fmt.Sprintf("mkdir -p ~/bin && cp %s ~/bin/dzb && chmod +x ~/bin/dzb && cd %s && exec ~/bin/dzb local %s",
		linuxBinWsl, shellQuote(rootWsl), strings.Join(quoted, " "))
	return runWSLCommand(out, distro, cmdline)
}

// runWSLCommand executes a shell command inside WSL with an inherited TTY.
func runWSLCommand(out io.Writer, distro, cmdline string) error {
	wslArgs := []string{}
	if distro != "" {
		wslArgs = append(wslArgs, "-d", distro)
	}
	wslArgs = append(wslArgs, "--", "bash", "-c", cmdline)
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
func wslPath(winPath string) (string, error) {
	out, err := exec.Command("wsl.exe", "--", "wslpath", "-a", "-u", winPath).Output()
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

func mustExecutable() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return ""
}

// shellQuote quotes a value for POSIX shell single-quoted form.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
