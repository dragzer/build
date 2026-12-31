package dev

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// SpawnDetached starts exe detached, appending stdout/stderr to logFile.
func SpawnDetached(exe string, args []string, cwd string, env []string, logFile string) (int, error) {
	if err := os.MkdirAll(filepathDir(logFile), 0o755); err != nil {
		return 0, err
	}
	log, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	defer log.Close()
	cmd := exec.Command(exe, args...)
	cmd.Dir = cwd
	cmd.Stdout = log
	cmd.Stderr = log
	cmd.SysProcAttr = spawnAttr()
	if env != nil {
		cmd.Env = env
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	go func() { _ = cmd.Wait() }()
	return cmd.Process.Pid, nil
}

func filepathDir(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[:i]
	}
	if i := strings.LastIndexByte(path, '\\'); i >= 0 {
		return path[:i]
	}
	return "."
}

// KillPort kills whatever listens on 127.0.0.1:port (best effort).
func KillPort(port int) error {
	pid := PortPID(port)
	if pid == 0 {
		return errors.New("no listener")
	}
	return KillTree(pid)
}

// PortPID returns the PID of the process listening on 127.0.0.1:port, or 0.
func PortPID(port int) int {
	if runtime.GOOS == "windows" {
		out, err := exec.Command("netstat", "-ano", "-p", "TCP").Output()
		if err != nil {
			return 0
		}
		suffix := fmt.Sprintf(":%d ", port)
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(strings.TrimSpace(line))
			if len(fields) >= 5 && strings.EqualFold(fields[2], "LISTENING") &&
				strings.HasSuffix(fields[1], suffix) {
				pid, _ := strconv.Atoi(fields[4])
				return pid
			}
		}
		return 0
	}
	out, err := exec.Command("lsof", "-t", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN").Output()
	if err != nil {
		return 0
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	pid, _ := strconv.Atoi(line)
	return pid
}
