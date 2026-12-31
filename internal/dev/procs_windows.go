//go:build windows

package dev

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

const createNewConsole = 0x0000_0010

// spawnAttr gives detached services their own hidden console. A plain
// CREATE_NO_WINDOW child runs console-less, and every cmd.exe air spawns
// (the build command) must then auto-create a console; in sandboxed sessions
// that auto-creation fails with a silent exit status 5 once the original
// ancestor chain (bash -> dzb) is gone. A dedicated console is created once,
// inherited by all descendants, and survives its parents.
func spawnAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNewConsole}
}

// PIDAlive reports whether the process still exists.
func PIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	// tasklist exits 0 even when no task matches; inspect the CSV output.
	out, err := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/NH", "/FO", "CSV").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), strconv.Itoa(pid))
}

// KillTree terminates the process tree rooted at pid.
func KillTree(pid int) error {
	if pid <= 0 {
		return nil
	}
	return exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run()
}
