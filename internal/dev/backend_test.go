package dev

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func fakeProbe(log *[]string, fail map[string]bool) func(string) error {
	return func(endpoint string) error {
		*log = append(*log, endpoint)
		if fail[endpoint] {
			return errors.New("no daemon")
		}
		return nil
	}
}

// stubWslProbe replaces the real WSL docker probe for the test's lifetime.
func stubWslProbe(t *testing.T, fail bool) {
	t.Helper()
	old := wslDockerProbeFn
	wslDockerProbeFn = func() error {
		if fail {
			return errors.New("no wsl docker")
		}
		return nil
	}
	t.Cleanup(func() { wslDockerProbeFn = old })
}

func TestResolveBackendWindowsEnvOverride(t *testing.T) {
	var probed []string
	probe := fakeProbe(&probed, nil)

	t.Setenv("DZB_DOCKER_BACKEND", "host")
	t.Setenv("DOCKER_HOST", wslDaemonRelayAddr) // override wins over DOCKER_HOST
	b, err := resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendHost || b.Endpoint != dockerDesktopPipe || b.TranslatePaths {
		t.Fatalf("backend = %+v, want host/desktop pipe/no-translation", b)
	}

	// Desktop pipe down: host falls through to the relay with translation.
	probe = fakeProbe(&probed, map[string]bool{dockerDesktopPipe: true})
	b, err = resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendHost || b.Endpoint != wslDaemonRelayAddr || !b.TranslatePaths {
		t.Fatalf("backend = %+v, want host/relay/translation", b)
	}

	// Both host endpoints down: precise error.
	probe = fakeProbe(&probed, map[string]bool{dockerDesktopPipe: true, wslDaemonRelayAddr: true})
	if _, err := resolveBackendWindows(AppConf{}, false, probe); err == nil ||
		!strings.Contains(err.Error(), "docker backend host is not reachable") {
		t.Fatalf("unreachable host override err = %v, want reachability error", err)
	}

	// Legacy spellings keep working.
	probe = fakeProbe(&probed, nil)
	t.Setenv("DZB_DOCKER_BACKEND", "desktop")
	b, err = resolveBackendWindows(AppConf{}, false, probe)
	if err != nil || b.Kind != BackendHost {
		t.Fatalf("legacy desktop: backend=%s err=%v, want host", b.Kind, err)
	}
	t.Setenv("DZB_DOCKER_BACKEND", "wsl-cli")
	stubWslProbe(t, false)
	b, err = resolveBackendWindows(AppConf{}, false, probe)
	if err != nil || b.Kind != BackendWSL {
		t.Fatalf("legacy wsl-cli: backend=%s err=%v, want wsl", b.Kind, err)
	}

	// The wsl override probes the WSL docker CLI.
	t.Setenv("DZB_DOCKER_BACKEND", "wsl")
	stubWslProbe(t, false)
	b, err = resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendWSL || b.Endpoint != "" || !b.TranslatePaths {
		t.Fatalf("backend = %+v, want wsl with translation", b)
	}
	stubWslProbe(t, true)
	if _, err := resolveBackendWindows(AppConf{}, false, probe); err == nil ||
		!strings.Contains(err.Error(), "docker backend wsl is not reachable") {
		t.Fatalf("unreachable wsl override err = %v, want reachability error", err)
	}

	t.Setenv("DZB_DOCKER_BACKEND", "bogus")
	if _, err := resolveBackendWindows(AppConf{}, false, probe); err == nil ||
		!strings.Contains(err.Error(), "unknown docker backend") {
		t.Fatalf("bogus override err = %v, want unknown backend", err)
	}
}

func TestResolveBackendWindowsEnvHost(t *testing.T) {
	t.Setenv("DZB_DOCKER_BACKEND", "")
	var probed []string
	probe := fakeProbe(&probed, nil)

	t.Setenv("DOCKER_HOST", wslDaemonRelayAddr)
	b, err := resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendHost || !b.TranslatePaths || b.Endpoint != wslDaemonRelayAddr {
		t.Fatalf("relay DOCKER_HOST = %+v, want host with translation", b)
	}

	t.Setenv("DOCKER_HOST", "tcp://1.2.3.4:9999")
	b, err = resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendHost || b.TranslatePaths || b.Endpoint != "tcp://1.2.3.4:9999" {
		t.Fatalf("custom DOCKER_HOST = %+v, want host without translation", b)
	}
	if len(probed) != 0 {
		t.Errorf("env path must not probe, probed %v", probed)
	}
}

func TestResolveBackendWindowsAutoDetect(t *testing.T) {
	t.Setenv("DZB_DOCKER_BACKEND", "")
	if err := os.Unsetenv("DOCKER_HOST"); err != nil {
		t.Fatal(err)
	}

	// Docker Desktop present: host backend with the pipe endpoint.
	var probed []string
	probe := fakeProbe(&probed, nil)
	b, err := resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendHost || b.Endpoint != dockerDesktopPipe {
		t.Fatalf("backend = %+v, want host/desktop pipe", b)
	}

	// Only the WSL relay answers: host backend with translation.
	probe = fakeProbe(&probed, map[string]bool{dockerDesktopPipe: true})
	b, err = resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendHost || !b.TranslatePaths || b.Endpoint != wslDaemonRelayAddr {
		t.Fatalf("backend = %+v, want host/relay/translation", b)
	}

	// Nothing answers anywhere: error carries repair guidance.
	probe = fakeProbe(&probed, map[string]bool{dockerDesktopPipe: true, wslDaemonRelayAddr: true})
	stubWslProbe(t, true)
	_, err = resolveBackendWindows(AppConf{}, false, probe)
	if err == nil || !strings.Contains(err.Error(), "no reachable docker daemon") ||
		!strings.Contains(err.Error(), "docker-tcp-relay") {
		t.Fatalf("all-down err = %v, want guidance", err)
	}

	// Nothing on Windows but docker works inside WSL: wsl backend.
	stubWslProbe(t, false)
	b, err = resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendWSL || !b.TranslatePaths || b.Endpoint != "" {
		t.Fatalf("backend = %+v, want wsl with translation", b)
	}
}

func TestResolveBackendWindowsCacheOrder(t *testing.T) {
	t.Setenv("DZB_DOCKER_BACKEND", "")
	if err := os.Unsetenv("DOCKER_HOST"); err != nil {
		t.Fatal(err)
	}

	// Cached host detection probes desktop before relay.
	var probed []string
	probe := fakeProbe(&probed, nil)
	b, err := resolveBackendWindows(AppConf{DockerBackendDetected: "host"}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendHost || len(probed) != 1 || probed[0] != dockerDesktopPipe {
		t.Fatalf("cached host: backend=%s probed=%v, want desktop pipe first", b.Kind, probed)
	}

	// Cached wsl detection probes the WSL docker CLI first, no endpoints.
	probed = nil
	stubWslProbe(t, false)
	b, err = resolveBackendWindows(AppConf{DockerBackendDetected: "wsl"}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendWSL || len(probed) != 0 {
		t.Fatalf("cached wsl: backend=%s probed=%v, want wsl without endpoint probes", b.Kind, probed)
	}

	// fresh=true ignores the cache entirely.
	probed = nil
	probe = fakeProbe(&probed, nil)
	if _, err = resolveBackendWindows(AppConf{DockerBackendDetected: "wsl"}, true, probe); err != nil {
		t.Fatal(err)
	}
	if len(probed) == 0 || probed[0] != dockerDesktopPipe {
		t.Fatalf("fresh probe order = %v, want desktop pipe first", probed)
	}
}

func TestResolveBackendWindowsConfOverride(t *testing.T) {
	t.Setenv("DZB_DOCKER_BACKEND", "")
	if err := os.Unsetenv("DOCKER_HOST"); err != nil {
		t.Fatal(err)
	}
	var probed []string
	probe := fakeProbe(&probed, nil)

	// The persisted selection (dev docker host|wsl) wins over auto-detection.
	b, err := resolveBackendWindows(AppConf{DockerBackend: "host"}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendHost || b.Endpoint != dockerDesktopPipe {
		t.Fatalf("conf host override = %+v, want desktop pipe", b)
	}

	stubWslProbe(t, false)
	b, err = resolveBackendWindows(AppConf{DockerBackend: "wsl"}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendWSL {
		t.Fatalf("conf wsl override = %s, want wsl", b.Kind)
	}
	if _, err := resolveBackendWindows(AppConf{DockerBackend: "bogus"}, false, probe); err == nil ||
		!strings.Contains(err.Error(), "unknown docker backend") {
		t.Fatalf("bogus conf override err = %v, want unknown backend", err)
	}
}

func TestAppConfDockerBackendRoundTrip(t *testing.T) {
	paths := Paths{Build: t.TempDir()}
	if err := SaveAppConf(paths, AppConf{DockerBackend: "wsl", DockerBackendDetected: "wsl"}); err != nil {
		t.Fatal(err)
	}
	conf := LoadAppConf(paths)
	if conf.DockerBackend != "wsl" || conf.DockerBackendDetected != "wsl" {
		t.Fatalf("conf = %+v", conf)
	}
	// Legacy cached kinds are normalized on load.
	if err := os.WriteFile(paths.AppConfPath(), []byte(
		"docker_backend=desktop\ndocker_backend_detected=wsl-cli\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conf = LoadAppConf(paths)
	if conf.DockerBackend != "host" || conf.DockerBackendDetected != "wsl" {
		t.Fatalf("legacy normalization: %+v", conf)
	}
	// Bogus values are dropped on load.
	if err := os.WriteFile(paths.AppConfPath(), []byte(
		"docker_backend=bogus\ndocker_backend_detected=auto\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conf = LoadAppConf(paths)
	if conf.DockerBackend != "" || conf.DockerBackendDetected != "" {
		t.Fatalf("invalid values kept: %+v", conf)
	}
	// Saving an empty selection clears the override key.
	if err := SaveAppConf(paths, AppConf{Plugins: nil}); err != nil {
		t.Fatal(err)
	}
	conf = LoadAppConf(paths)
	if conf.DockerBackend != "" || conf.DockerBackendDetected != "" {
		t.Fatalf("override not cleared: %+v", conf)
	}
}
