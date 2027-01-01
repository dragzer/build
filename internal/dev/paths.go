package dev

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Paths locates the workspace layout: root/ contains system/ and sibling
// plugin checkouts, build/ is the build repository, deploy/ its deploy dir.
type Paths struct {
	Root   string
	Build  string
	Deploy string
}

// ResolvePaths locates the build directory via DRAGZ_BUILD_DIR /
// DRAGZ_DEPLOY_DIR / DRAGZ_ROOT_DIR, or by walking up from the executable and
// cwd until a directory containing deploy/compose/compose.yaml is found.
func ResolvePaths() (Paths, error) {
	if b, buildSet := os.LookupEnv("DRAGZ_BUILD_DIR"); buildSet {
		d := os.Getenv("DRAGZ_DEPLOY_DIR")
		if d == "" {
			d = filepath.Join(b, "deploy")
		}
		r := os.Getenv("DRAGZ_ROOT_DIR")
		if r == "" {
			r = filepath.Dir(b)
		}
		return Paths{Root: r, Build: b, Deploy: d}, nil
	}
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Dir(exe))
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, cwd)
	}
	for _, start := range candidates {
		if b := findBuildDir(start); b != "" {
			return Paths{Root: filepath.Dir(b), Build: b, Deploy: filepath.Join(b, "deploy")}, nil
		}
	}
	return Paths{}, fmt.Errorf("could not locate the build repository (set DRAGZ_BUILD_DIR)")
}

func findBuildDir(start string) string {
	cur := start
	for {
		if fileExists(filepath.Join(cur, "deploy", "compose", "compose.yaml")) &&
			dirExists(filepath.Join(cur, "cmd", "dzb")) {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

// SystemDir is the host system checkout.
func (p Paths) SystemDir() string { return filepath.Join(p.Root, "system") }

// SystemServerDir is the host server checkout (air cwd).
func (p Paths) SystemServerDir() string { return filepath.Join(p.Root, "system", "server") }

// AdminDir is the host admin checkout.
func (p Paths) AdminDir() string { return filepath.Join(p.Root, "system", "admin") }

// BinDir is build/bin (dzb exe staging).
func (p Paths) BinDir() string { return filepath.Join(p.Build, "bin") }

// DevDir is the gitignored runtime root build/.dev (kept out of bin/ so the
// Linux binary bin/dev never collides with the runtime state directory).
func (p Paths) DevDir() string { return filepath.Join(p.Build, ".dev") }

// GenRoot keeps zero-copy generated trees per plugin selection.
func (p Paths) GenRoot() string { return filepath.Join(p.DevDir(), "state", ".gen") }

// GenDir is the per-selection generated tree.
func (p Paths) GenDir(plugins []string) string {
	return filepath.Join(p.GenRoot(), GenDirName(plugins))
}

// RunDir holds per-target PID files.
func (p Paths) RunDir() string { return filepath.Join(p.DevDir(), "run") }

// LogsDir holds per-target log files.
func (p Paths) LogsDir() string { return filepath.Join(p.DevDir(), "logs") }

// BackupsDir holds pg_dump backups.
func (p Paths) BackupsDir() string { return filepath.Join(p.DevDir(), "backups", "pg") }

// DzbPath is the staged dzb executable (air rebuilds invoke it).
func (p Paths) DzbPath() string {
	name := "dzb"
	if exeSuffix != "" {
		name += exeSuffix
	}
	return filepath.Join(p.BinDir(), name)
}

// AppConfPath is the persisted dev selection (plugins, no_migrate, lang).
func (p Paths) AppConfPath() string { return filepath.Join(p.DevDir(), "app.conf") }

// AppConf is the persisted selection.
type AppConf struct {
	Plugins   []string // nil means "no saved file yet" -> select every discovered plugin
	NoMigrate bool
	LangZH    bool
	// DockerBackend is the explicit docker backend override: "desktop" or
	// "wsl"; empty means auto-detect.
	DockerBackend string
	// DockerBackendDetected caches the last auto-detection result so later
	// runs probe the known-good endpoint first.
	DockerBackendDetected string
}

// LoadAppConf reads .dev/app.conf, ignoring unknown keys.
func LoadAppConf(p Paths) AppConf {
	conf := AppConf{LangZH: true}
	data, err := os.ReadFile(p.AppConfPath())
	if err != nil {
		return conf
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		switch key {
		case "plugins":
			var ids []string
			for _, id := range strings.Split(val, ",") {
				if id = strings.TrimSpace(id); id != "" {
					ids = append(ids, id)
				}
			}
			conf.Plugins = ids
		case "no_migrate":
			conf.NoMigrate = val == "true" || val == "1"
		case "lang":
			conf.LangZH = val != "en"
		case "docker_backend":
			if validBackendKind(val) {
				conf.DockerBackend = val
			}
		case "docker_backend_detected":
			if validBackendKind(val) {
				conf.DockerBackendDetected = val
			}
		}
	}
	return conf
}

// SaveAppConf rewrites .dev/app.conf, preserving unknown lines.
func SaveAppConf(p Paths, conf AppConf) error {
	file := p.AppConfPath()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	updates := map[string]string{
		"no_migrate":             boolStr(conf.NoMigrate),
		"lang":                   boolStr2(conf.LangZH, "zh", "en"),
		"plugins":                strings.Join(conf.Plugins, ","),
		"docker_backend":         conf.DockerBackend,
		"docker_backend_detected": conf.DockerBackendDetected,
	}
	var lines []string
	seen := map[string]bool{}
	data, _ := os.ReadFile(file)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			if key, _, ok := strings.Cut(trimmed, "="); ok {
				key = strings.TrimSpace(key)
				if _, hit := updates[key]; hit && !seen[key] {
					seen[key] = true
					lines = append(lines, key+"="+updates[key])
					continue
				}
			}
		}
		lines = append(lines, line)
	}
	for key, val := range updates {
		if !seen[key] {
			lines = append(lines, key+"="+val)
		}
	}
	out := strings.Join(lines, "\n")
	out = strings.TrimRight(out, "\n") + "\n"
	return os.WriteFile(file, []byte(out), 0o644)
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// validBackendKind accepts every resolvable docker backend kind, including
// the cached wsl-cli detection.
func validBackendKind(v string) bool {
	return v == "desktop" || v == "wsl" || v == "wsl-cli"
}

func boolStr2(b bool, yes, no string) string {
	if b {
		return yes
	}
	return no
}
