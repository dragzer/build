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

// BackendKind names the resolved docker daemon type. "env" means the
// endpoint comes from the environment (or the platform default); "desktop"
// and "wsl" are the two Windows-native daemon placements; "wsl-cli" runs
// the docker CLI inside WSL via wsl.exe (no Windows docker CLI needed).
type BackendKind string

const (
	BackendEnv     BackendKind = "env"
	BackendDesktop BackendKind = "desktop"
	BackendWSL     BackendKind = "wsl"
	BackendWSLCLI  BackendKind = "wsl-cli"
)

// wslDaemonRelayAddr is the TCP endpoint of the user-level socat relay inside
// WSL (systemd user unit docker-tcp-relay.service) that forwards to the WSL
// docker engine's unix socket.
const wslDaemonRelayAddr = "tcp://127.0.0.1:2375"

// dockerDesktopPipe is Docker Desktop's default Windows named pipe. It is
// only probed on Windows.
const dockerDesktopPipe = "npipe:////./pipe/docker_engine"

// Backend is one resolved docker daemon endpoint plus the host path
// semantics its daemon expects for bind mounts.
type Backend struct {
	Kind     BackendKind
	Endpoint string // DOCKER_HOST value for the docker CLI; empty = CLI default
	// TranslatePaths maps Windows host paths into the daemon filesystem via
	// wslpath: WSL daemons only understand Linux paths, Docker Desktop
	// accepts Windows paths directly.
	TranslatePaths bool
}

// dockerDesktopBackend returns the Docker Desktop backend descriptor.
func dockerDesktopBackend() Backend {
	return Backend{Kind: BackendDesktop, Endpoint: dockerDesktopPipe}
}

// wslRelayBackend returns the WSL relay backend descriptor.
func wslRelayBackend() Backend {
	return Backend{Kind: BackendWSL, Endpoint: wslDaemonRelayAddr, TranslatePaths: true}
}

// wslCliBackend returns the wsl-cli backend descriptor: docker runs inside
// WSL through wsl.exe, so no Windows docker CLI and no relay are needed.
func wslCliBackend() Backend {
	return Backend{Kind: BackendWSLCLI, TranslatePaths: true}
}

// probeWslDocker checks that the docker CLI answers inside WSL.
func probeWslDocker() error {
	if _, err := exec.LookPath("wsl.exe"); err != nil {
		return errors.New("wsl.exe not found; WSL-mode docker is unavailable")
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

// envBackend honours a caller-provided DOCKER_HOST verbatim. The WSL relay
// address keeps the path translation semantics; every other endpoint is
// assumed to accept host paths as-is (Docker Desktop does; remote Linux
// daemons are the user's responsibility).
func envBackend() Backend {
	host := os.Getenv("DOCKER_HOST")
	if host == wslDaemonRelayAddr {
		return Backend{Kind: BackendWSL, Endpoint: host, TranslatePaths: true}
	}
	return Backend{Kind: BackendEnv, Endpoint: host}
}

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
//  1. explicit override via the DZB_DOCKER_BACKEND environment variable
//  2. DOCKER_HOST set in the environment: used verbatim
//  3. cached detection from app.conf (unless fresh), probed first
//  4. Docker Desktop named pipe
//  5. WSL socat relay
//  6. docker CLI inside WSL via wsl.exe (wsl-cli; no Windows CLI needed)
//
// Non-Windows hosts use the docker CLI default.
func resolveBackend(conf AppConf, fresh bool, probe func(endpoint string) error) (Backend, error) {
	if runtime.GOOS != "windows" {
		return Backend{Kind: BackendEnv}, nil
	}
	return resolveBackendWindows(conf, fresh, probe)
}

// resolveBackendWindows is the testable Windows core of resolveBackend.
func resolveBackendWindows(conf AppConf, fresh bool, probe func(endpoint string) error) (Backend, error) {
	if override := strings.TrimSpace(os.Getenv("DZB_DOCKER_BACKEND")); override != "" {
		return backendFromOverride(override, probe)
	}
	if _, set := os.LookupEnv("DOCKER_HOST"); set {
		return envBackend(), nil
	}
	var candidates []Backend
	if !fresh && conf.DockerBackendDetected != "" {
		switch BackendKind(conf.DockerBackendDetected) {
		case BackendDesktop:
			candidates = append(candidates, dockerDesktopBackend())
		case BackendWSL:
			candidates = append(candidates, wslRelayBackend())
		case BackendWSLCLI:
			candidates = append(candidates, wslCliBackend())
		}
	}
	candidates = append(candidates, dockerDesktopBackend(), wslRelayBackend())
	var probed []string
	for _, b := range candidates {
		var perr error
		if b.Kind == BackendWSLCLI {
			// No endpoint to probe: wsl-cli viability is the WSL docker probe.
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
	// Last resort: nothing answered on Windows (often because no docker CLI
	// is on PATH at all) but docker works inside WSL — run the CLI there
	// through wsl.exe. No relay and no PATH entry required.
	wslErr := wslDockerProbeFn()
	if wslErr == nil {
		return wslCliBackend(), nil
	}
	return Backend{}, fmt.Errorf(
		"no reachable docker daemon (probed %s and %s; wsl-cli probe: %v)\n"+
			"  install either Docker Desktop, or Docker Engine inside WSL with the\n"+
			"  user-level relay (inside WSL check: systemctl --user status docker-tcp-relay);\n"+
			"  dev also runs docker inside WSL automatically when the Windows docker\n"+
			"  CLI is missing (wsl-cli mode; inside WSL check: docker info);\n"+
			"  force a backend with: DZB_DOCKER_BACKEND=desktop|wsl|wsl-cli",
		dockerDesktopPipe, wslDaemonRelayAddr, wslErr)
}

// backendFromOverride resolves an explicit desktop|wsl|wsl-cli selection and
// fails fast with a precise message when that daemon is not reachable.
func backendFromOverride(name string, probe func(endpoint string) error) (Backend, error) {
	var b Backend
	probeFn := probe
	switch BackendKind(strings.TrimSpace(name)) {
	case BackendDesktop:
		b = dockerDesktopBackend()
	case BackendWSL:
		b = wslRelayBackend()
	case BackendWSLCLI:
		b = wslCliBackend()
		probeFn = func(string) error { return wslDockerProbeFn() }
	default:
		return Backend{}, fmt.Errorf("unknown docker backend %q (want desktop, wsl, wsl-cli or auto)", name)
	}
	if err := probeFn(b.Endpoint); err != nil {
		return Backend{}, fmt.Errorf("docker backend %s (%s) is not reachable: %w",
			b.Kind, displayEndpoint(b.Endpoint), err)
	}
	return b, nil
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
