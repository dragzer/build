package dev

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/dragzer/build/internal/pluginpkg"
)

//go:embed assets/vite-plugin.mjs
var vitePluginFS embed.FS

// airVersion is the pinned air-verse/air version used for hot reload.
const airVersion = "v1.61.7"

// Stack is one resolved dev environment (a mode + plugin selection).
type Stack struct {
	Paths     Paths
	Conf      AppConf
	Plugins   []string // canonical: system first + external
	NoMigrate bool
	Out       io.Writer
}

// NewStack resolves paths, loads deploy/.env and resolves the plugin
// selection: without explicitPlugins every discovered plugin is loaded;
// with them, the given ids apply (the system core is always included by
// CanonicalPlugins).
func NewStack(explicitPlugins []string, noMigrate bool, out io.Writer) (*Stack, error) {
	paths, err := ResolvePaths()
	if err != nil {
		return nil, err
	}
	conf := LoadAppConf(paths)
	discovered := DiscoverPlugins(paths.Root)
	plugins := discovered
	if len(explicitPlugins) > 0 {
		plugins = explicitPlugins
	}
	// Keep only plugins that exist locally.
	known := map[string]bool{}
	for _, id := range discovered {
		known[strings.ToLower(id)] = true
	}
	var valid []string
	var unknown []string
	for _, id := range plugins {
		if known[strings.ToLower(id)] {
			valid = append(valid, id)
		} else if IsRequiredPlugin(id) {
			valid = append(valid, id)
		} else {
			unknown = append(unknown, id)
		}
	}
	if len(unknown) > 0 && len(explicitPlugins) > 0 {
		// With an explicit selection, a dropped id is almost certainly a
		// typo: surface it instead of silently running with fewer plugins.
		fmt.Fprintf(out, "  !! unknown plugin(s) skipped (no local checkout discovered): %s\n",
			strings.Join(unknown, ", "))
	}
	stack := &Stack{
		Paths:     paths,
		Conf:      conf,
		Plugins:   CanonicalPlugins(valid),
		NoMigrate: noMigrate || conf.NoMigrate,
		Out:       out,
	}
	if stack.Out == nil {
		stack.Out = os.Stdout
	}
	return stack, nil
}

func (s *Stack) logf(format string, args ...any) {
	fmt.Fprintf(s.Out, format+"\n", args...)
}

func (s *Stack) saveConf() error {
	conf := s.Conf
	conf.NoMigrate = s.NoMigrate
	return SaveAppConf(s.Paths, conf)
}

// InfraDriver builds the docker infra driver for this stack.
func (s *Stack) InfraDriver() *Infra {
	return NewInfra(s.Paths, s.Paths.SystemDir())
}

// ---- generation (zero-copy devgen + air/vite configs) ----

// Generate runs the zero-copy devgen and writes the air/vite configs.
func (s *Stack) Generate() (string, error) {
	if err := s.ensureJobsDzb(); err != nil {
		return "", fmt.Errorf("ensure jobs dzb: %w", err)
	}
	external := ExternalPlugins(s.Plugins)
	mapped := LoadWorkspacePlugins(s.Paths.Root)
	var repos []pluginpkg.DevGenPlugin
	for _, id := range external {
		dir, ok := mapped[strings.ToLower(id)]
		if !ok {
			dir = filepath.Join(s.Paths.Root, id)
		}
		if !dirExists(dir) {
			return "", fmt.Errorf("plugin repo %s is not a local checkout", id)
		}
		if !fileExists(filepath.Join(dir, "manifest.json")) {
			return "", fmt.Errorf("plugin repo %s has no manifest.json", id)
		}
		repos = append(repos, pluginpkg.DevGenPlugin{ID: id, Dir: dir})
	}
	gen := s.Paths.GenDir(s.Plugins)
	if _, err := pluginpkg.DevGen(pluginpkg.DevGenOptions{
		SystemDir: s.Paths.SystemDir(),
		GenDir:    gen,
		Plugins:   repos,
	}); err != nil {
		return "", fmt.Errorf("devgen: %w", err)
	}
	if err := s.prepareConfigs(gen, external); err != nil {
		return "", err
	}
	s.logf("  ok devgen -> %s", gen)
	return gen, nil
}

// prepareConfigs writes the per-selection air configs and the Vite plugin
// payload the zero-copy stack reads; files are rewritten only when changed.
func (s *Stack) prepareConfigs(gen string, external []string) error {
	airDir := filepath.Join(gen, "air")
	if err := os.MkdirAll(airDir, 0o755); err != nil {
		return err
	}
	for _, svc := range []string{"admin-api", "jobs-runner"} {
		cfg := s.renderAirConfig(svc, gen, external)
		if err := writeIfChanged(filepath.Join(airDir, svc+".toml"), cfg); err != nil {
			return err
		}
	}
	var entries []string
	for _, id := range external {
		adminDir := filepath.Join(s.Paths.Root, id, "admin")
		entries = append(entries, fmt.Sprintf("    { \"id\": %s, \"adminDir\": %s }",
			jsonString(id), jsonString(adminDir)))
	}
	viteCfg := fmt.Sprintf("{\n  \"root\": %s,\n  \"srcDir\": %s,\n  \"genAdmin\": %s,\n  \"plugins\": [\n%s\n  ]\n}\n",
		jsonString(s.Paths.Root),
		jsonString(s.Paths.AdminDir()+string(os.PathSeparator)+"src"),
		jsonString(filepath.Join(gen, "admin")),
		strings.Join(entries, ",\n"))
	if err := writeIfChanged(filepath.Join(gen, "vite.json"), viteCfg); err != nil {
		return err
	}
	plugin, err := vitePluginFS.ReadFile("assets/vite-plugin.mjs")
	if err != nil {
		return err
	}
	return writeIfChanged(filepath.Join(gen, "vite-dev-plugin.mjs"), string(plugin))
}

func writeIfChanged(path, contents string) error {
	if old, err := os.ReadFile(path); err == nil && string(old) == contents {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(contents), 0o644)
}

// renderAirConfig mirrors the proven zero-copy air template: air's cwd is
// system/server, root is the workspace root, rebuilds go through dzb devbuild.
func (s *Stack) renderAirConfig(svc, gen string, external []string) string {
	sep := string(os.PathSeparator)
	ext := exeSuffix
	systemServer := s.Paths.SystemServerDir()
	dzbPath := s.Paths.DzbPath()
	if svc == "jobs-runner" {
		if jobsDzb := filepath.Join(s.Paths.BinDir(), "dzb-jobs.exe"); fileExists(jobsDzb) {
			dzbPath = jobsDzb
		}
	}
	dzbRel := relPath(systemServer, dzbPath)
	genRel := relPath(systemServer, gen)
	if runtime_windows() {
		// air runs the command through cmd.exe on Windows, which cannot
		// execute a forward-slash relative path like ../../build/bin/dzb.exe.
		dzbRel = filepath.FromSlash(dzbRel)
		genRel = filepath.FromSlash(genRel)
	}
	tmpDir := "system" + sep + "server" + sep + ".air-" + svc
	bin := ".air-" + svc + string(os.PathSeparator) + svc + ext
	cmd := fmt.Sprintf("%s devbuild -gen %s -pkg ./cmd/%s -out %s", dzbRel, genRel, svc, bin)
	// Stagger the two air instances on Windows so their build commands do not
	// launch cmd.exe/dzb.exe at the same instant; devbuild's lock then
	// serialises the actual devgen + go build step.
	delay := 800
	if svc == "jobs-runner" {
		delay = 3200
	}

	includeDirs := []string{"system" + sep + "server"}
	for _, id := range external {
		includeDirs = append(includeDirs, id+sep+"server")
	}
	excludeDirs := []string{
		"system" + sep + "server" + sep + ".air-admin-api",
		"system" + sep + "server" + sep + ".air-jobs-runner",
		"system" + sep + "server" + sep + ".dev-local",
		"docs", "tmp", "bin", "node_modules", "build",
	}
	tomlList := func(items []string) string {
		parts := make([]string, len(items))
		for i, item := range items {
			parts[i] = tomlString(item)
		}
		return strings.Join(parts, ", ")
	}
	return fmt.Sprintf(`# Generated by dzb (zero-copy mode); rewritten on every up.
root = %q
tmp_dir = %s

[build]
  cmd = %s
  bin = %s
  args_bin = ["-f", ".dev-local/%s.yaml"]
  delay = %d
  exclude_dir = [%s]
  exclude_regex = ["_test\\.go$"]
  include_ext = ["go", "sql", "json"]
  include_dir = [%s]
  exclude_unchanged = true
  poll = false
  stop_on_error = true

[log]
  time = true

[misc]
  clean_on_exit = true
`,
		relPath(systemServer, s.Paths.Root),
		tomlString(tmpDir), tomlString(cmd), tomlString(bin), svc,
		delay, tomlList(excludeDirs), tomlList(includeDirs))
}

// relPath computes a relative path from fromDir to target in OS separators.
func relPath(fromDir, target string) string {
	if r, err := filepath.Rel(fromDir, target); err == nil {
		return filepath.ToSlash(r)
	}
	return filepath.ToSlash(target)
}

// tomlString prefers a literal single-quoted string (keeps Windows
// backslashes readable), falling back to an escaped basic string.
func tomlString(s string) string {
	if !strings.ContainsAny(s, "'\n\r") {
		return "'" + s + "'"
	}
	return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(s) + "\""
}

func jsonString(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

// EnsureDzb rebuilds build/bin/dzb when its Go sources are newer. When the
// running process is that exact file, the rebuild is skipped (a running exe
// cannot be rewritten on Windows; air keeps executing it just fine).
func (s *Stack) EnsureDzb() (string, error) {
	dzb := s.Paths.DzbPath()
	if self, err := os.Executable(); err == nil && sameFile(self, dzb) {
		return dzb, nil
	}
	info, err := os.Stat(dzb)
	stale := err != nil
	if !stale {
		exeTime := info.ModTime()
		for _, dir := range []string{
			filepath.Join(s.Paths.Build, "cmd", "dzb"),
			filepath.Join(s.Paths.Build, "internal"),
		} {
			if hasNewerFile(dir, exeTime) {
				stale = true
				break
			}
		}
		if !stale {
			for _, name := range []string{"go.mod", "go.sum"} {
				if fi, err := os.Stat(filepath.Join(s.Paths.Build, name)); err == nil && fi.ModTime().After(exeTime) {
					stale = true
					break
				}
			}
		}
	}
	if !stale {
		return dzb, nil
	}
	s.logf("==> building dzb")
	cmd := exec.Command("go", "build", "-o", dzb, "./cmd/dzb")
	cmd.Dir = s.Paths.Build
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	cmd.Stdout, cmd.Stderr = s.Out, s.Out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("dzb build failed: %w", err)
	}
	return dzb, nil
}

// ensureJobsDzb keeps a separate copy of dzb.exe for jobs-runner's air on
// Windows. Two air instances launching the same cmd.exe/dzb.exe concurrently
// can fail with Windows ERROR_ACCESS_DENIED (exit status 5); distinct binaries
// avoid that contention while devbuild's lock still serialises the builds.
func (s *Stack) ensureJobsDzb() error {
	if !runtime_windows() {
		return nil
	}
	src := s.Paths.DzbPath()
	si, err := os.Stat(src)
	if err != nil {
		return err
	}
	dst := filepath.Join(s.Paths.BinDir(), "dzb-jobs.exe")
	if di, err := os.Stat(dst); err == nil && di.Size() == si.Size() && !di.ModTime().Before(si.ModTime()) {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o755)
}

func sameFile(a, b string) bool {
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	if errA != nil || errB != nil {
		// Same unresolved path also counts (missing target yet).
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return os.SameFile(ai, bi)
}

func hasNewerFile(dir string, t time.Time) bool {
	found := false
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(t) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// ---- process management ----

func (s *Stack) pidFile(target string) string {
	return filepath.Join(s.Paths.RunDir(), target+".pid")
}

// LogPath is the log file path for a target.
func (s *Stack) LogPath(target string) string { return s.logFile(target) }

func (s *Stack) logFile(target string) string {
	return filepath.Join(s.Paths.LogsDir(), target+".log")
}

// TrackedPID reads the PID file for target.
func (s *Stack) TrackedPID(target string) int {
	data, err := os.ReadFile(s.pidFile(target))
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}

func (s *Stack) writePID(target string, pid int) {
	if err := os.MkdirAll(s.Paths.RunDir(), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(s.pidFile(target), []byte(strconv.Itoa(pid)), 0o644)
}

func (s *Stack) clearPID(target string) {
	_ = os.Remove(s.pidFile(target))
}

// StopTarget kills a host service by PID file and port sweep.
func (s *Stack) StopTarget(target string) {
	s.logf("==> stopping %s", target)
	if pid := s.TrackedPID(target); pid > 0 {
		_ = KillTree(pid)
		s.clearPID(target)
	}
	port := ServicePort(target, LoadEnv(filepath.Join(s.Paths.Deploy, ".env")))
	if port > 0 && PortOpen(port) {
		_ = KillPort(port)
	}
	waitPortClosed(port, 5*time.Second)
	s.logf("  ok %s stopped", target)
}

func waitPortClosed(port int, limit time.Duration) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if !PortOpen(port) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// stopAllServices kills every service (full `up`/`down` reset).
func (s *Stack) stopAllServices() {
	for _, svc := range ServiceTargets {
		s.StopTarget(svc)
	}
}

// StartService starts one host service (infra must already be up).
func (s *Stack) StartService(target string, env DeployEnv) error {
	if PortOpen(ServicePort(target, env)) {
		s.logf("  ok %s already running", target)
		return nil
	}
	switch target {
	case "admin-api", "jobs-runner":
		air, err := exec.LookPath("air")
		if err != nil {
			return fmt.Errorf("air not found: go install github.com/air-verse/air@%s", airVersion)
		}
		cfg := filepath.Join(s.Paths.GenDir(s.Plugins), "air", target+".toml")
		if !fileExists(cfg) {
			return fmt.Errorf("generated air config %s missing; run `dev up` first", cfg)
		}
		pid, err := SpawnDetached(air, []string{"-c", cfg}, s.Paths.SystemServerDir(), nil, s.logFile(target))
		if err != nil {
			return err
		}
		s.writePID(target, pid)
	case "admin-web":
		if _, err := exec.LookPath("pnpm"); err != nil {
			return errors.New("pnpm not found: corepack enable && corepack prepare pnpm@12 --activate")
		}
		gen := s.Paths.GenDir(s.Plugins)
		envv := append(os.Environ(),
			"DEV_VITE_PLUGIN="+filepath.Join(gen, "vite-dev-plugin.mjs"),
			"DEV_VITE_CONFIG="+filepath.Join(gen, "vite.json"),
			"NO_COLOR=1",
		)
		var cmdArgs []string
		exe := "pnpm"
		if runtime_windows() {
			exe = "cmd"
			cmdArgs = []string{"/c", "pnpm", "dev"}
		} else {
			cmdArgs = []string{"dev"}
		}
		pid, err := SpawnDetached(exe, cmdArgs, s.Paths.AdminDir(), envv, s.logFile(target))
		if err != nil {
			return err
		}
		s.writePID(target, pid)
	default:
		return fmt.Errorf("unknown service: %s", target)
	}
	if !waitPortOpen(ServicePort(target, env), 60*time.Second) {
		return fmt.Errorf("%s did not open port %d within 30s (check %s)", target, ServicePort(target, env), s.logFile(target))
	}
	s.logf("  ok %s started", target)
	return nil
}

// waitPortOpen polls until port opens; reports whether it opened in time.
func waitPortOpen(port int, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if PortOpen(port) {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

func runtime_windows() bool { return os.PathSeparator == '\\' }

func isDarwin() bool { return runtime.GOOS == "darwin" }

// ---- high-level commands ----

// UpOptions control one `up` invocation.
type UpOptions struct {
	Targets   []string // parsed targets; empty = all services (infra must already be up)
	Plugins   []string // non-empty overrides the saved selection
	NoMigrate bool
}

// Up implements `dev up [targets...]`.
//
// Target semantics:
//   - (empty)        all services (admin-api, jobs-runner, admin-web); infra is
//     never touched — postgres/redis and rendered host configs must already
//     exist (`dev up infra` / `dev up all` manage them)
//   - all            infra (with migrations/plugin enable/config render) + all services
//   - infra          postgres + redis + migrations + config rendering, no services
//   - pg / redis     ensure just that infra piece
//   - <service>      gen + start that service; infra is never touched
func (s *Stack) Up(opts UpOptions) error {
	if len(opts.Plugins) > 0 {
		s.Plugins = CanonicalPlugins(opts.Plugins)
	}
	s.NoMigrate = s.NoMigrate || opts.NoMigrate
	if err := s.saveConf(); err != nil {
		s.logf("  !! save app.conf: %v", err)
	}
	targets := normalizeTargets(opts.Targets)
	env := LoadEnv(filepath.Join(s.Paths.Deploy, ".env"))

	// plan: what to bring up
	fullInfra := false // infra.Up + migrations + plugin enable + config render
	onlyPG, onlyRedis := false, false
	needGen := false
	services := []string{}
	if len(targets) == 0 {
		needGen = true
		services = append(services, ServiceTargets...)
	} else {
		for _, t := range targets {
			switch t {
			case "all":
				fullInfra, needGen = true, true
				services = append(services, ServiceTargets...)
			case "infra":
				fullInfra = true
			case "pg":
				onlyPG = true
			case "redis":
				onlyRedis = true
			default:
				needGen = true
				services = append(services, t)
			}
		}
	}

	infra := s.InfraDriver()

	if onlyPG {
		return infra.EnsurePostgres()
	}
	if onlyRedis {
		return infra.EnsureRedis()
	}

	// up/down never manage infra implicitly: `up` starts host services only.
	// The Go services need postgres and the rendered host configs, so fail
	// fast with a hint instead of letting air-built binaries crash-loop.
	// Targets that manage infra themselves (all/infra) skip the precheck.
	needDB := false
	for _, svc := range services {
		if svc != "admin-web" {
			needDB = true
		}
	}
	configsReady := fileExists(filepath.Join(s.Paths.SystemServerDir(), ".dev-local", "admin-api.yaml"))
	if needDB && !fullInfra {
		pgUp := infra.PostgresRunning()
		switch {
		case !pgUp && !configsReady:
			return errors.New("infra is not up (postgres down, host configs never rendered); run `dev up infra` first, or `dev up all` to include migrations and config rendering")
		case !pgUp:
			return errors.New("postgres is not running; run `dev up infra` first (or `dev up all`)")
		case !configsReady:
			return errors.New("host configs not rendered yet (system/server/.dev-local/*.yaml missing); run `dev up infra` to render them")
		}
	}

	if fullInfra {
		s.logf("==> infra: postgres/redis, migrations, config rendering")
		if err := infra.Up(); err != nil {
			return err
		}
		if !s.NoMigrate {
			if _, err := infra.Migrate(true); err != nil {
				return err
			}
		}
		if err := infra.EnablePlugins(ExternalPlugins(s.Plugins)); err != nil {
			return err
		}
		if err := RenderHostConfigs(infra, s.Paths.SystemDir()); err != nil {
			return err
		}
	}

	// stop only the services we are about to (re)start
	if len(services) > 0 {
		for _, svc := range services {
			s.StopTarget(svc)
		}
		if needGen {
			if _, err := s.EnsureDzb(); err != nil {
				return err
			}
			s.logf("==> generating zero-copy tree (plugins: %s)", strings.Join(s.Plugins, ", "))
			if _, err := s.Generate(); err != nil {
				return err
			}
		}
		s.logf("==> starting services")
		for _, svc := range services {
			if svc == "admin-web" {
				if _, err := exec.LookPath("pnpm"); err != nil {
					return errors.New("pnpm not found: corepack enable && corepack prepare pnpm@12 --activate")
				}
				if !dirExists(filepath.Join(s.Paths.AdminDir(), "node_modules")) {
					return errors.New("admin/node_modules missing: cd admin && pnpm install --frozen-lockfile")
				}
			}
			if err := s.StartService(svc, env); err != nil {
				return err
			}
		}
	}

	s.logf("stack root -> %s", s.Paths.SystemDir())
	s.logf("postgres -> 127.0.0.1:%d   redis -> 127.0.0.1:%d", env.PGPort(), env.RedisPort())
	s.logf("admin-api   -> http://127.0.0.1:%d/api/ready", ServicePort("admin-api", env))
	s.logf("jobs-runner -> http://127.0.0.1:%d/api/ready", ServicePort("jobs-runner", env))
	s.logf("frontend    -> http://127.0.0.1:%d  (api proxied to %d)", ServicePort("admin-web", env), ServicePort("admin-api", env))
	s.logf("==> up complete")
	return nil
}

// DownOptions control one `down` invocation.
type DownOptions struct {
	Targets []string // empty = all services (infra stays up)
}

// Down implements `dev down [targets...]`.
//
//   - (empty)   stop admin-api / jobs-runner / admin-web; infra stays up
//   - all       stop services + postgres/redis (volumes kept)
//   - infra     stop services first, then postgres/redis
//   - pg/redis  stop just that container
//   - <service> stop that service
func (s *Stack) Down(opts DownOptions) error {
	targets := normalizeTargets(opts.Targets)
	stopServices := false
	downInfra := false
	if len(targets) == 0 {
		stopServices = true
	} else {
		for _, t := range targets {
			switch t {
			case "all":
				stopServices, downInfra = true, true
			case "infra":
				stopServices = true
				downInfra = true
			case "pg":
				if err := s.InfraDriver().StopService("postgres"); err != nil {
					return err
				}
			case "redis":
				if err := s.InfraDriver().StopService("redis"); err != nil {
					return err
				}
			default:
				s.StopTarget(t)
			}
		}
	}
	if stopServices {
		s.stopAllServices()
	}
	if downInfra {
		// Host configs are regenerated on every up; drop them too.
		_ = os.RemoveAll(filepath.Join(s.Paths.SystemServerDir(), ".dev-local"))
		if err := s.InfraDriver().Down(); err != nil {
			return err
		}
	}
	s.logf("==> down complete (data kept)")
	return nil
}

// Status is the JSON contract of `dev status [--json]`.
type Status struct {
	Mode     string      `json:"mode"`
	Backend  string      `json:"backend"`
	Root     string      `json:"root"`
	Plugins  []string    `json:"plugins"`
	Postgres Component   `json:"postgres"`
	Redis    Component   `json:"redis"`
	Services []ServiceSt `json:"services"`
}

// Component is one infra piece.
type Component struct {
	Running bool `json:"running"`
	Port    int  `json:"port"`
}

// ServiceSt is one host service snapshot.
type ServiceSt struct {
	Name    string `json:"name"`
	Running bool   `json:"running"`
	Port    int    `json:"port"`
	PID     int    `json:"pid,omitempty"`
}

// Status probes the current stack state.
func (s *Stack) Status() Status {
	env := LoadEnv(filepath.Join(s.Paths.Deploy, ".env"))
	infra := s.InfraDriver()
	st := Status{
		Mode:     "local",
		Backend:  "docker",
		Root:     s.Paths.Root,
		Plugins:  s.Plugins,
		Postgres: Component{Port: env.PGPort()},
		Redis:    Component{Port: env.RedisPort()},
	}
	if b, err := infra.ResolvedBackend(); err == nil {
		st.Backend = string(b.Kind)
	} else {
		st.Backend = "unreachable"
	}
	st.Postgres.Running = infra.PostgresRunning()
	st.Redis.Running = infra.RedisRunning() && RedisPing(env.RedisPort(), env.RedisPassword())
	for _, svc := range ServiceTargets {
		port := ServicePort(svc, env)
		pid := s.TrackedPID(svc)
		if pid > 0 && !PIDAlive(pid) {
			pid = PortPID(port)
		}
		st.Services = append(st.Services, ServiceSt{
			Name:    svc,
			Running: PortOpen(port),
			Port:    port,
			PID:     pid,
		})
	}
	return st
}

// PrintStatus writes the human-readable status table.
func (s *Stack) PrintStatus(st Status) {
	s.logf("mode: %s  backend: %s  root: %s", st.Mode, st.Backend, st.Root)
	s.logf("plugins: %s", strings.Join(st.Plugins, ", "))
	row := func(name string, c Component) {
		state := "stopped"
		if c.Running {
			state = "running"
		}
		s.logf("  %-12s %-8s :%d", name, state, c.Port)
	}
	row("postgres", st.Postgres)
	row("redis", st.Redis)
	for _, svc := range st.Services {
		state := "stopped"
		if svc.Running {
			state = "running"
		}
		pid := ""
		if svc.PID > 0 {
			pid = fmt.Sprintf(" (pid %d)", svc.PID)
		}
		s.logf("  %-12s %-8s :%d%s", svc.Name, state, svc.Port, pid)
	}
}

// Open launches the admin frontend in the default browser.
func (s *Stack) Open() error {
	env := LoadEnv(filepath.Join(s.Paths.Deploy, ".env"))
	url := fmt.Sprintf("http://127.0.0.1:%d", ServicePort("admin-web", env))
	var exe string
	var args []string
	switch {
	case runtime_windows():
		exe = "cmd"
		args = []string{"/c", "start", "", url}
	case isDarwin():
		exe = "open"
		args = []string{url}
	default:
		exe = "xdg-open"
		args = []string{url}
	}
	return exec.Command(exe, args...).Start()
}

func normalizeTargets(in []string) []string {
	var out []string
	for _, t := range in {
		t = strings.TrimSpace(t)
		if t == "" || !ValidTarget(t) {
			continue
		}
		out = append(out, t)
	}
	return out
}
