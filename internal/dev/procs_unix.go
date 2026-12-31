//go:build !windows

package dev

import (
	"strconv"
	"syscall"
	"time"
)

func spawnAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// PIDAlive reports whether the process still exists.
func PIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

// KillTree terminates the process group rooted at pid (children are spawned
// with Setpgid so pgid == pid).
func KillTree(pid int) error {
	if pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-pid, syscall.SIGTERM); err == nil {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if syscall.Kill(-pid, 0) != nil {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	return nil
}
