package dev

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// BackendKind names the resolved docker daemon type. "host" runs the docker
// CLI on the host (endpoint: Docker Desktop named pipe, DOCKER_HOST from the
// environment, or the WSL socat relay); "wsl" runs the docker CLI inside WSL
// through wsl.exe, needing no Windows docker CLI at all.
type BackendKind string

const (
	BackendHost BackendKind = "host"
	BackendWSL  BackendKind = "wsl"
)

// normalizeBackendKind maps legacy kind spellings (desktop, env, wsl-cli and
// the old relay-only "wsl") onto the current host|wsl pair. It returns ""
// for unknown values.
func normalizeBackendKind(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "host":
		return string(BackendHost)
	case "wsl":
		return string(BackendWSL)
	case "desktop", "env":
		// Legacy host-side kinds: Docker Desktop pipe / plain DOCKER_HOST.
		return string(BackendHost)
	case "wsl-cli":
		// Legacy name of the wsl backend (same daemon as the old relay).
		return string(BackendWSL)
	}
	return ""
}

// wslDaemonRelayAddr is the TCP endpoint of the user-level socat relay inside
// WSL (systemd user unit docker-tcp-relay.service) that forwards to the WSL
// docker engine's unix socket. It is one of the host backend's endpoints.
const wslDaemonRelayAddr = "tcp://127.0.0.1:2375"

// dockerDesktopPipe is Docker Desktop's default Windows named pipe. It is
// only probed on Windows.
const dockerDesktopPipe = "npipe:////./pipe/docker_engine"

// Backend is one resolved docker daemon endpoint plus the host path
// semantics its daemon expects for bind mounts.
type Backend struct {
	Kind     BackendKind
	Endpoint string // DOCKER_HOST value for the host docker CLI; empty = CLI default
	// TranslatePaths maps Windows host paths into the daemon filesystem via
	// wslpath: WSL daemons only understand Linux paths, Docker Desktop
	// accepts Windows paths directly.
	TranslatePaths bool
}

// hostDesktopBackend returns the host backend talking to Docker Desktop's
// named pipe.
func hostDesktopBackend() Backend {
	return Backend{Kind: BackendHost, Endpoint: dockerDesktopPipe}
}

// hostRelayBackend returns the host backend talking to the WSL engine through
// the socat relay.
func hostRelayBackend() Backend {
	return Backend{Kind: BackendHost, Endpoint: wslDaemonRelayAddr, TranslatePaths: true}
}

// hostEnvBackend honours a caller-provided DOCKER_HOST verbatim. The WSL
// relay address keeps the path translation semantics; every other endpoint is
// assumed to accept host paths as-is (Docker Desktop does; remote Linux
// daemons are the user's responsibility).
func hostEnvBackend() Backend {
	host := os.Getenv("DOCKER_HOST")
	return Backend{Kind: BackendHost, Endpoint: host, TranslatePaths: host == wslDaemonRelayAddr}
}

// wslBackend returns the wsl backend descriptor: docker runs inside WSL
// through wsl.exe, so no Windows docker CLI and no relay are needed.
func wslBackend() Backend {
	return Backend{Kind: BackendWSL, TranslatePaths: true}
}

// probeWslDocker checks that the docker CLI answers inside WSL.
func probeWslDocker() error {
	if _, err := exec.LookPath("wsl.exe"); err != nil {
		return errors.New("wsl.exe not found; the wsl backend is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe", "--exec", "docker", "info")
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := firstLine(strings.TrimSpace(string(out)))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("docker inside WSL did not answer: %s", msg)
	}
	return nil
}

// wslDockerProbeFn is indirected so tests can stub the WSL probe.
var wslDockerProbeFn = probeWslDocker

// probeDocker checks whether a docker daemon answers on the endpoint.
func probeDocker(endpoint string) error {
	if _, err := exec.LookPath("docker"); err != nil {
		return errors.New("docker CLI not found; install Docker Desktop (Windows/macOS) or Docker Engine (Linux/WSL)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "info")
	if endpoint != "" {
		cmd.Env = append(os.Environ(), "DOCKER_HOST="+endpoint)
	} else {
		cmd.Env = os.Environ()
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := firstLine(strings.TrimSpace(string(out)))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("docker daemon did not answer on %s: %s", displayEndpoint(endpoint), msg)
	}
	return nil
}

func displayEndpoint(endpoint string) string {
	if endpoint == "" {
		return "the platform default"
	}
	return endpoint
}

// DisplayEndpoint renders a docker endpoint for user-facing output.
func DisplayEndpoint(endpoint string) string { return displayEndpoint(endpoint) }

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// resolveBackend picks the docker backend for this machine.
//
// Windows resolution order:
//  1. explicit override: DZB_DOCKER_BACKEND env var, then the app.conf
//     docker_backend value persisted by `dev docker host|wsl`
//  2. DOCKER_HOST set in the environment: used verbatim (host backend)
//  3. cached detection from app.conf (unless fresh), probed first
//  4. Docker Desktop named pipe (host)
//  5. WSL socat relay (host)
//  6. docker CLI inside WSL via wsl.exe (wsl; no Windows CLI needed)
//
// Non-Windows hosts use the docker CLI default.
func resolveBackend(conf AppConf, fresh bool, probe func(endpoint string) error) (Backend, error) {
	if runtime.GOOS != "windows" {
		return Backend{Kind: BackendHost}, nil
	}
	return resolveBackendWindows(conf, fresh, probe)
}

// resolveBackendWindows is the testable Windows core of resolveBackend.
func resolveBackendWindows(conf AppConf, fresh bool, probe func(endpoint string) error) (Backend, error) {
	if override := strings.TrimSpace(os.Getenv("DZB_DOCKER_BACKEND")); override != "" && !strings.EqualFold(override, "auto") {
		return backendFromOverride(override, probe)
	}
	if conf.DockerBackend != "" {
		return backendFromOverride(conf.DockerBackend, probe)
	}
	if _, set := os.LookupEnv("DOCKER_HOST"); set {
		return hostEnvBackend(), nil
	}
	var candidates []Backend
	if !fresh {
		switch normalizeBackendKind(conf.DockerBackendDetected) {
		case string(BackendHost):
			candidates = append(candidates, hostDesktopBackend(), hostRelayBackend())
		case string(BackendWSL):
			candidates = append(candidates, wslBackend())
		}
	}
	candidates = append(candidates, hostDesktopBackend(), hostRelayBackend(), wslBackend())
	var probed []string
	for _, b := range candidates {
		var perr error
		if b.Kind == BackendWSL {
			// No endpoint to probe: wsl viability is the WSL docker probe.
			perr = wslDockerProbeFn()
		} else {
			perr = probe(b.Endpoint)
		}
		if perr == nil {
			return b, nil
		}
		if b.Endpoint != "" {
			probed = append(probed, b.Endpoint)
		}
	}
	return Backend{}, fmt.Errorf(
		"no reachable docker daemon (probed %s, %s and docker inside WSL)\n"+
			"  install either Docker Desktop (host backend), or Docker Engine inside\n"+
			"  WSL (wsl backend; inside WSL check: docker info); the host relay variant\n"+
			"  additionally needs the relay: systemctl --user status docker-tcp-relay;\n"+
			"  force a backend with: DZB_DOCKER_BACKEND=host|wsl  or  dev docker host|wsl",
		dockerDesktopPipe, wslDaemonRelayAddr)
}

// backendFromOverride resolves an explicit host|wsl selection (legacy
// spellings accepted) and fails fast with a precise message when that daemon
// is not reachable.
func backendFromOverride(name string, probe func(endpoint string) error) (Backend, error) {
	switch BackendKind(normalizeBackendKind(name)) {
	case BackendHost:
		for _, b := range []Backend{hostDesktopBackend(), hostRelayBackend()} {
			if err := probe(b.Endpoint); err == nil {
				return b, nil
			}
		}
		return Backend{}, fmt.Errorf("docker backend host is not reachable (probed %s and %s)",
			dockerDesktopPipe, wslDaemonRelayAddr)
	case BackendWSL:
		if err := wslDockerProbeFn(); err != nil {
			return Backend{}, fmt.Errorf("docker backend wsl is not reachable: %w", err)
		}
		return wslBackend(), nil
	default:
		return Backend{}, fmt.Errorf("unknown docker backend %q (want host, wsl or auto)", name)
	}
}

// backendMemo caches the resolved backend per deploy dir for the lifetime of
// the process (the TUI re-resolves on every poll tick).
var (
	backendMu    sync.Mutex
	backendCache = map[string]Backend{}
)

// ResolveBackend resolves (and remembers for this process) the docker
// backend for the given paths. fresh=true bypasses both the in-process memo
// and the app.conf detection cache; the fresh result is persisted as the
// new detection cache.
func ResolveBackend(paths Paths, fresh bool) (Backend, error) {
	backendMu.Lock()
	defer backendMu.Unlock()
	if !fresh {
		if b, ok := backendCache[paths.Deploy]; ok {
			return b, nil
		}
	}
	conf := LoadAppConf(paths)
	b, err := resolveBackend(conf, fresh, probeDocker)
	if err != nil {
		return Backend{}, err
	}
	backendCache[paths.Deploy] = b
	if runtime.GOOS == "windows" && conf.DockerBackendDetected != string(b.Kind) {
		conf.DockerBackendDetected = string(b.Kind)
		if saveErr := SaveAppConf(paths, conf); saveErr != nil {
			_ = saveErr // cache persistence is best-effort
		}
	}
	return b, nil
}
