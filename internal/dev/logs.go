package dev

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// TailAll interleaves several log files, prefixing each line with its source;
// with follow it keeps polling until interrupted.
func TailAll(paths []string, out io.Writer) error {
	sources := make([]*os.File, 0, len(paths))
	names := make([]string, 0, len(paths))
	offsets := make([]int64, 0, len(paths))
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			continue
		}
		sources = append(sources, f)
		names = append(names, DisplayService(filepath.Base(strings.TrimSuffix(p, ".log"))))
		offsets = append(offsets, info.Size())
		f.Close()
	}
	if len(sources) == 0 {
		return fmt.Errorf("no logs yet")
	}
	deadline := time.Now().Add(time.Hour * 24)
	for time.Now().Before(deadline) {
		progress := false
		for i, p := range paths {
			f, err := os.Open(p)
			if err != nil {
				continue
			}
			data, _ := io.ReadAll(f)
			f.Close()
			if int64(len(data)) < offsets[i] {
				offsets[i] = 0 // truncated (rotated)
			}
			if int64(len(data)) > offsets[i] {
				for _, line := range strings.Split(string(data[offsets[i]:]), "\n") {
					if line != "" {
						fmt.Fprintf(out, "[%s] %s\n", names[i], line)
					}
				}
				offsets[i] = int64(len(data))
				progress = true
			}
		}
		if !progress {
			time.Sleep(300 * time.Millisecond)
		}
	}
	return nil
}

// TailLogs prints the last lines of a log file; with follow it keeps
// streaming appended lines until interrupted.
func TailLogs(path string, follow bool, tailLines int, out io.Writer) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("no log for this target yet: %s", path)
	}
	defer file.Close()
	var lines []string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
		if len(lines) > tailLines {
			lines = lines[len(lines)-tailLines:]
		}
	}
	for _, line := range lines {
		fmt.Fprintln(out, line)
	}
	if !follow {
		return nil
	}
	offset, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	buf := make([]byte, 0, 64*1024)
	tmp := make([]byte, 4096)
	for {
		n, err := file.ReadAt(tmp, offset)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			offset += int64(n)
			// flush complete lines
			for {
				idx := -1
				for i, b := range buf {
					if b == '\n' {
						idx = i
						break
					}
				}
				if idx < 0 {
					break
				}
				_, _ = out.Write(buf[:idx+1])
				buf = buf[idx+1:]
			}
		}
		if err != nil && err != io.EOF {
			return err
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// ContainerLogsText captures recent container logs for TUI display.
func (in *Infra) ContainerLogsText(service string, tail int) (string, error) {
	args := []string{"logs", "--tail", fmt.Sprint(tail), service}
	cmd := exec.Command("docker", in.composeArgs(args...)...)
	cmd.Env = in.composeEnv()
	out, err := cmd.Output()
	return string(out), err
}

// ContainerLogs tails docker compose logs for an infra service.
func (in *Infra) ContainerLogs(service string, follow bool, tailLines int) error {
	args := []string{"logs", "--tail", fmt.Sprint(tailLines)}
	if follow {
		args = append(args, "-f")
	}
	args = append(args, service)
	cmd := exec.Command("docker", in.composeArgs(args...)...)
	cmd.Env = in.composeEnv()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}
