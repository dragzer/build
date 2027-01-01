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

func TestResolveBackendWindowsOverride(t *testing.T) {
	var probed []string
	probe := fakeProbe(&probed, nil)

	t.Setenv("DZB_DOCKER_BACKEND", "desktop")
	t.Setenv("DOCKER_HOST", wslDaemonRelayAddr) // override wins over DOCKER_HOST
	b, err := resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendDesktop || b.Endpoint != dockerDesktopPipe || b.TranslatePaths {
		t.Fatalf("backend = %+v, want desktop/pipe/no-translation", b)
	}

	t.Setenv("DZB_DOCKER_BACKEND", "wsl")
	b, err = resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendWSL || b.Endpoint != wslDaemonRelayAddr || !b.TranslatePaths {
		t.Fatalf("backend = %+v, want wsl/relay/translation", b)
	}

	t.Setenv("DZB_DOCKER_BACKEND", "bogus")
	if _, err := resolveBackendWindows(AppConf{}, false, probe); err == nil ||
		!strings.Contains(err.Error(), "unknown docker backend") {
		t.Fatalf("bogus override err = %v, want unknown backend", err)
	}

	t.Setenv("DZB_DOCKER_BACKEND", "desktop")
	probe = fakeProbe(&probed, map[string]bool{dockerDesktopPipe: true})
	if _, err := resolveBackendWindows(AppConf{}, false, probe); err == nil ||
		!strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("unreachable override err = %v, want reachability error", err)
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
	if b.Kind != BackendWSL || !b.TranslatePaths || b.Endpoint != wslDaemonRelayAddr {
		t.Fatalf("relay DOCKER_HOST = %+v, want wsl with translation", b)
	}

	t.Setenv("DOCKER_HOST", "tcp://1.2.3.4:9999")
	b, err = resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendEnv || b.TranslatePaths || b.Endpoint != "tcp://1.2.3.4:9999" {
		t.Fatalf("custom DOCKER_HOST = %+v, want env without translation", b)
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

	// Docker Desktop present: wins.
	var probed []string
	probe := fakeProbe(&probed, nil)
	b, err := resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendDesktop {
		t.Fatalf("backend = %s, want desktop", b.Kind)
	}

	// Only the WSL relay answers: falls through to wsl with translation.
	probe = fakeProbe(&probed, map[string]bool{dockerDesktopPipe: true})
	b, err = resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendWSL || !b.TranslatePaths {
		t.Fatalf("backend = %+v, want wsl with translation", b.Kind)
	}

	// Nothing answers (and WSL docker is unavailable): error carries repair guidance.
	probe = fakeProbe(&probed, map[string]bool{dockerDesktopPipe: true, wslDaemonRelayAddr: true})
	stubWslProbe(t, true)
	_, err = resolveBackendWindows(AppConf{}, false, probe)
	if err == nil || !strings.Contains(err.Error(), "no reachable docker daemon") ||
		!strings.Contains(err.Error(), "docker-tcp-relay") {
		t.Fatalf("all-down err = %v, want guidance", err)
	}

	// Nothing answers on Windows but docker works inside WSL: wsl-cli mode.
	stubWslProbe(t, false)
	b, err = resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendWSLCLI || !b.TranslatePaths || b.Endpoint != "" {
		t.Fatalf("backend = %+v, want wsl-cli with translation", b)
	}
}

func TestResolveBackendWindowsCacheOrder(t *testing.T) {
	t.Setenv("DZB_DOCKER_BACKEND", "")
	if err := os.Unsetenv("DOCKER_HOST"); err != nil {
		t.Fatal(err)
	}

	// Cached wsl detection is probed before desktop.
	var probed []string
	probe := fakeProbe(&probed, nil)
	b, err := resolveBackendWindows(AppConf{DockerBackendDetected: "wsl"}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendWSL || len(probed) != 1 || probed[0] != wslDaemonRelayAddr {
		t.Fatalf("cached wsl: backend=%s probed=%v, want relay first", b.Kind, probed)
	}

	// Cached wsl-cli detection probes the WSL docker CLI first.
	probed = nil
	stubWslProbe(t, false)
	b, err = resolveBackendWindows(AppConf{DockerBackendDetected: "wsl-cli"}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendWSLCLI || len(probed) != 0 {
		t.Fatalf("cached wsl-cli: backend=%s probed=%v, want wsl-cli without endpoint probes", b.Kind, probed)
	}

	// Stale cache (relay down) falls back to desktop.
	probe = fakeProbe(&probed, map[string]bool{wslDaemonRelayAddr: true})
	b, err = resolveBackendWindows(AppConf{DockerBackendDetected: "wsl"}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendDesktop {
		t.Fatalf("stale cache backend = %s, want desktop fallback", b.Kind)
	}

	// fresh=true ignores the cache entirely.
	probed = nil
	probe = fakeProbe(&probed, nil)
	if _, err = resolveBackendWindows(AppConf{DockerBackendDetected: "wsl"}, true, probe); err != nil {
		t.Fatal(err)
	}
	if len(probed) == 0 || probed[0] != dockerDesktopPipe {
		t.Fatalf("fresh probe order = %v, want desktop first", probed)
	}
}

func TestResolveBackendWindowsWslCliOverride(t *testing.T) {
	var probed []string
	probe := fakeProbe(&probed, nil)
	t.Setenv("DOCKER_HOST", wslDaemonRelayAddr) // override wins over env

	t.Setenv("DZB_DOCKER_BACKEND", "wsl-cli")
	stubWslProbe(t, false)
	b, err := resolveBackendWindows(AppConf{}, false, probe)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BackendWSLCLI || b.Endpoint != "" || !b.TranslatePaths {
		t.Fatalf("backend = %+v, want wsl-cli with translation", b)
	}

	// Unreachable WSL docker fails the override with a precise message.
	stubWslProbe(t, true)
	if _, err := resolveBackendWindows(AppConf{}, false, probe); err == nil ||
		!strings.Contains(err.Error(), "wsl-cli") {
		t.Fatalf("unreachable wsl-cli err = %v, want reachability error", err)
	}

	t.Setenv("DZB_DOCKER_BACKEND", "bogus")
	if _, err := resolveBackendWindows(AppConf{}, false, probe); err == nil ||
		!strings.Contains(err.Error(), "wsl-cli or auto") {
		t.Fatalf("bogus override err = %v, want unknown backend", err)
	}
}

func TestAppConfDockerBackendRoundTrip(t *testing.T) {
	paths := Paths{Build: t.TempDir()}
	if err := SaveAppConf(paths, AppConf{DockerBackendDetected: "wsl"}); err != nil {
		t.Fatal(err)
	}
	conf := LoadAppConf(paths)
	if conf.DockerBackendDetected != "wsl" {
		t.Fatalf("conf = %+v", conf)
	}
	// Invalid values are dropped on load.
	if err := os.WriteFile(paths.AppConfPath(), []byte("docker_backend=bogus\ndocker_backend_detected=auto\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conf = LoadAppConf(paths)
	if conf.DockerBackendDetected != "" {
		t.Fatalf("invalid values kept: %+v", conf)
	}
	// wsl-cli is a valid cached detection.
	if err := os.WriteFile(paths.AppConfPath(), []byte("docker_backend_detected=wsl-cli\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if conf = LoadAppConf(paths); conf.DockerBackendDetected != "wsl-cli" {
		t.Fatalf("wsl-cli detection dropped: %+v", conf)
	}
	// auto override clears the key.
	if err := SaveAppConf(paths, AppConf{Plugins: nil}); err != nil {
		t.Fatal(err)
	}
	conf = LoadAppConf(paths)
	if conf.DockerBackendDetected != "" {
		t.Fatalf("override not cleared: %+v", conf)
	}
}
