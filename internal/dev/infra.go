package dev

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Infra drives the Docker-backed postgres/redis infrastructure.
type Infra struct {
	Paths       Paths
	Env         DeployEnv
	ComposeFile string
	EnvFile     string
	Project     string
	StackRoot   string
	Out         io.Writer // progress output (default os.Stdout)

	backendOnce sync.Once
	Backend     Backend
	backendErr  error
}

// NewInfra builds the Docker infra driver for the given paths and mode.
// stackRoot is the directory whose server/ subtree holds migrations (the
// system checkout in zero-copy mode).
func NewInfra(paths Paths, stackRoot string) *Infra {
	env := LoadEnv(filepath.Join(paths.Deploy, ".env"))
	return &Infra{
		Paths:       paths,
		Env:         env,
		ComposeFile: filepath.Join(paths.Deploy, "compose", "compose.yaml"),
		EnvFile:     filepath.Join(paths.Deploy, ".env"),
		Project:     env.Get("COMPOSE_PROJECT_NAME", "dragz"),
		StackRoot:   stackRoot,
		Out:         os.Stdout,
	}
}

func (in *Infra) logf(format string, args ...any) {
	if in.Out != nil {
		fmt.Fprintf(in.Out, format+"\n", args...)
	}
}

func (in *Infra) composeArgs(args ...string) []string {
	composeFile, envFile := in.ComposeFile, in.EnvFile
	if in.Backend.Kind == BackendWSLCLI {
		// docker compose reads these files client-side inside WSL, so they
		// must be WSL paths.
		composeFile, envFile = daemonPath(composeFile), daemonPath(envFile)
	}
	out := []string{
		"compose",
		"-p", in.Project,
		"--env-file", envFile,
		"-f", composeFile,
	}
	return append(out, args...)
}

// wslDaemonRelayAddr, dockerDesktopPipe and the backend resolution live in
// backend.go.

// ensureBackend resolves the docker backend lazily (and once per driver
// instance; the per-process memo in ResolveBackend keeps repeat calls cheap).
func (in *Infra) ensureBackend() (Backend, error) {
	in.backendOnce.Do(func() {
		in.Backend, in.backendErr = ResolveBackend(in.Paths, false)
	})
	return in.Backend, in.backendErr
}

// ResolvedBackend exposes the docker backend selection to callers outside
// the package.
func (in *Infra) ResolvedBackend() (Backend, error) { return in.ensureBackend() }

func hasEnvKey(env []string, key string) bool {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}

// daemonPathCache memoizes wslpath translations per source path; wslpath
// spawns a process and composeEnv is called for every docker invocation.
var daemonPathCache sync.Map

// wslPath maps a Windows path into the WSL filesystem via wslpath.
// wsl.exe relays the arguments after "--" through the Linux default shell,
// which swallows backslashes as escape characters ("C:\a\b" arrives as
// "C:ab"). Converting to forward slashes keeps the path intact; wslpath
// accepts forward-slash Windows paths.
func wslPath(winPath string) (string, error) {
	out, err := exec.Command("wsl.exe", "--exec", "wslpath", "-a", "-u", filepath.ToSlash(winPath)).Output()
	if err != nil {
		return "", fmt.Errorf("wslpath %s: %w", winPath, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// daemonPath maps a Windows path into the WSL filesystem when the docker
// daemon runs inside WSL: the daemon resolves bind-mount sources itself and
// only understands Linux paths. Non-Windows hosts and non-Windows paths pass
// through unchanged.
func daemonPath(p string) string {
	if runtime.GOOS != "windows" || p == "" || filepath.VolumeName(p) == "" {
		return p
	}
	if v, ok := daemonPathCache.Load(p); ok {
		return v.(string)
	}
	mapped, err := wslPath(p)
	if err != nil {
		return p
	}
	daemonPathCache.Store(p, mapped)
	return mapped
}

// dockerCmd builds the docker CLI invocation for the resolved backend. On
// wsl-cli backends docker runs inside WSL through `wsl.exe --exec env ...
// docker`: wsl.exe does not forward Windows environment variables (only
// WSLENV-listed ones), so the compose path variables ride the command line
// and the WSL docker CLI talks to its own daemon socket.
func (in *Infra) dockerCmd(args ...string) *exec.Cmd {
	if in.Backend.Kind == BackendWSLCLI {
		wslArgs := []string{"--exec", "env",
			"STACK_ROOT=" + daemonPath(in.StackRoot),
			"DEPLOY_DIR=" + daemonPath(in.Paths.Deploy),
			"docker"}
		return exec.Command("wsl.exe", append(wslArgs, args...)...)
	}
	return exec.Command("docker", args...)
}

// composeEnv satisfies the ${STACK_ROOT:?} / ${DEPLOY_DIR:?} interpolations,
// routing DOCKER_HOST to the resolved backend and translating host paths
// only for daemons that need it (WSL). wsl-cli backends pass the variables
// on the command line instead (see dockerCmd).
func (in *Infra) composeEnv() []string {
	if in.Backend.Kind == BackendWSLCLI {
		return os.Environ()
	}
	env := os.Environ()
	if in.Backend.Endpoint != "" && !hasEnvKey(env, "DOCKER_HOST") {
		env = append(env, "DOCKER_HOST="+in.Backend.Endpoint)
	}
	root, deploy := in.StackRoot, in.Paths.Deploy
	if in.Backend.TranslatePaths {
		root, deploy = daemonPath(root), daemonPath(deploy)
	}
	return append(env,
		"STACK_ROOT="+root,
		"DEPLOY_DIR="+deploy,
	)
}

// compose runs docker compose; capture returns combined output instead of
// streaming into the log.
func (in *Infra) compose(capture bool, args ...string) (string, error) {
	if _, err := in.ensureBackend(); err != nil {
		return "", err
	}
	cmd := in.dockerCmd(in.composeArgs(args...)...)
	cmd.Env = in.composeEnv()
	if capture {
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		err := cmd.Run()
		return buf.String(), err
	}
	cmd.Stdout = in.Out
	cmd.Stderr = in.Out
	cmd.Stdin = os.Stdin
	return "", cmd.Run()
}

// composeStdin runs docker compose piping stdin (used for psql batches).
func (in *Infra) composeStdin(stdin []byte, args ...string) (string, error) {
	if _, err := in.ensureBackend(); err != nil {
		return "", err
	}
	cmd := in.dockerCmd(in.composeArgs(args...)...)
	cmd.Env = in.composeEnv()
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	cmd.Stdin = bytes.NewReader(stdin)
	err := cmd.Run()
	return buf.String(), err
}

// DockerAvailable reports whether the docker daemon responds. The backend
// resolution doubles as the reachability probe, so failures carry the full
// repair guidance (see resolveBackend).
func (in *Infra) DockerAvailable() error {
	b, err := in.ensureBackend()
	if err != nil {
		return err
	}
	if b.Kind == BackendWSLCLI {
		return wslDockerProbeFn()
	}
	if _, err := exec.LookPath("docker"); err != nil {
		return errors.New("docker CLI not found; install Docker Desktop (macOS/Windows) or Docker Engine (Linux/WSL)")
	}
	return probeDocker(b.Endpoint)
}

// Up brings postgres and redis up and waits for readiness.
func (in *Infra) Up() error {
	if err := in.DockerAvailable(); err != nil {
		return err
	}
	in.logf("==> starting postgres and redis (docker)")
	if _, err := in.compose(false, "up", "-d", "postgres", "redis"); err != nil {
		return fmt.Errorf("docker compose up: %w", err)
	}
	if err := in.waitPostgres(90 * time.Second); err != nil {
		return err
	}
	if err := in.waitRedis(90 * time.Second); err != nil {
		return err
	}
	return nil
}

// EnsurePostgres starts only the postgres container (for data operations).
func (in *Infra) EnsurePostgres() error {
	if err := in.DockerAvailable(); err != nil {
		return err
	}
	if _, err := in.compose(false, "up", "-d", "postgres"); err != nil {
		return fmt.Errorf("docker compose up postgres: %w", err)
	}
	return in.waitPostgres(90 * time.Second)
}

// EnsureRedis starts only the redis container.
func (in *Infra) EnsureRedis() error {
	if err := in.DockerAvailable(); err != nil {
		return err
	}
	if _, err := in.compose(false, "up", "-d", "redis"); err != nil {
		return fmt.Errorf("docker compose up redis: %w", err)
	}
	return in.waitRedis(90 * time.Second)
}

// Install pulls the pinned image for an infra service (postgres|redis).
func (in *Infra) Install(service string) error {
	if err := in.DockerAvailable(); err != nil {
		return err
	}
	in.logf("==> pulling %s image", service)
	_, err := in.compose(false, "pull", service)
	return err
}

// StopService stops a single infra container, keeping its volume.
func (in *Infra) StopService(service string) error {
	in.logf("==> stopping %s (data kept)", service)
	_, err := in.compose(false, "rm", "--stop", "--force", service)
	return err
}

// Down stops postgres and redis, keeping their volumes.
func (in *Infra) Down() error {
	in.logf("==> stopping docker infra (data kept)")
	_, err := in.compose(false, "rm", "--stop", "--force", "postgres", "redis")
	return err
}

// PostgresRunning reports whether the postgres container is up and healthy.
func (in *Infra) PostgresRunning() bool {
	out, err := in.compose(true, "ps", "--status", "running", "-q", "postgres")
	return err == nil && strings.TrimSpace(out) != ""
}

// RedisRunning reports whether the redis container is up.
func (in *Infra) RedisRunning() bool {
	out, err := in.compose(true, "ps", "--status", "running", "-q", "redis")
	return err == nil && strings.TrimSpace(out) != ""
}

func (in *Infra) waitPostgres(limit time.Duration) error {
	in.logf("    waiting for postgres")
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if err := in.psqlCheck("SELECT 1"); err == nil {
			in.logf("    postgres ready")
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return errors.New("postgres did not become ready")
}

func (in *Infra) waitRedis(limit time.Duration) error {
	in.logf("    waiting for redis")
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if RedisPing(in.Env.RedisPort(), in.Env.RedisPassword()) {
			in.logf("    redis ready")
			return nil
		}
		time.Sleep(1 * time.Second)
	}
	return fmt.Errorf("redis did not accept AUTH+PING on :%d", in.Env.RedisPort())
}

// psql runs a SQL batch on stdin as user against the app database.
func (in *Infra) psql(user string, db string, sql []byte, tuples bool) (string, error) {
	args := []string{"exec", "-T", "postgres", "psql", "-q"}
	if tuples {
		args = append(args, "-tA")
	}
	args = append(args, "-v", "ON_ERROR_STOP=1", "-U", user, "-d", db)
	return in.composeStdin(sql, args...)
}

// psqlCheck is a lightweight liveness probe.
func (in *Infra) psqlCheck(sql string) error {
	_, err := in.psql(in.Env.PGUser(), in.Env.PGDatabase(), []byte(sql), true)
	return err
}

// IsGzip detects gzip payloads by magic bytes.
func IsGzip(data []byte) bool {
	return len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b
}

// Backup writes a custom-format pg_dump to out (or .dev/backups/pg).
func (in *Infra) Backup(out string) (string, error) {
	if err := in.EnsurePostgres(); err != nil {
		return "", err
	}
	if out == "" {
		base := in.Paths.BackupsDir()
		if err := os.MkdirAll(base, 0o755); err != nil {
			return "", err
		}
		out = filepath.Join(base, fmt.Sprintf("%s-%s.dump", in.Env.PGDatabase(), time.Now().Format("20060102-150405")))
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", err
	}
	in.logf("==> pg_dump (docker) -> %s", out)
	args := in.composeArgs("exec", "-T", "postgres", "pg_dump",
		"-U", in.Env.PGUser(), "-d", in.Env.PGDatabase(),
		"--format=custom", "--compress=6")
	cmd := in.dockerCmd(args...)
	cmd.Env = in.composeEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("pg_dump: %s: %w", strings.TrimSpace(stderr.String()), err)
	}
	if len(data) == 0 {
		return "", errors.New("pg_dump produced an empty dump")
	}
	if err := os.WriteFile(out, data, 0o644); err != nil {
		return "", err
	}
	in.logf("  ok postgres backup -> %s (%d bytes)", out, len(data))
	return out, nil
}

// RecreateDatabase drops and recreates the application database (empty).
func (in *Infra) RecreateDatabase() error {
	if err := in.EnsurePostgres(); err != nil {
		return err
	}
	db, owner := quoteIdent(in.Env.PGDatabase()), quoteIdent(in.Env.PGUser())
	in.logf("==> recreating database %s", in.Env.PGDatabase())
	sql := fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE);\nCREATE DATABASE %s OWNER %s;", db, db, owner)
	_, err := in.psql(in.Env.PGUser(), "postgres", []byte(sql), false)
	return err
}

// Restore pipes a plain SQL, gzip SQL or custom pg_dump file into the
// (empty) database.
func (in *Infra) Restore(file string) error {
	if err := in.EnsurePostgres(); err != nil {
		return err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return fmt.Errorf("import file is empty: %s", file)
	}
	switch {
	case bytes.HasPrefix(data, []byte("PGDMP")):
		in.logf("==> restoring custom dump %s", file)
		args := in.composeArgs("exec", "-T", "postgres", "pg_restore",
			"-U", in.Env.PGUser(), "-d", in.Env.PGDatabase(),
			"--no-password", "--exit-on-error")
		cmd := in.dockerCmd(args...)
		cmd.Env = in.composeEnv()
		var stderr bytes.Buffer
		cmd.Stdin = bytes.NewReader(data)
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("pg_restore: %s: %w", strings.TrimSpace(stderr.String()), err)
		}
		in.logf("  ok pg_restore completed")
		return nil
	case IsGzip(data):
		in.logf("==> restoring gzip SQL file %s", file)
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return err
		}
		plain, err := io.ReadAll(zr)
		if err != nil {
			return err
		}
		data = plain
		fallthrough
	case strings.Contains(string(data[:min(1024, len(data))]), "PostgreSQL database dump"):
		in.logf("==> restoring SQL file %s", file)
		_, err := in.psql(in.Env.PGUser(), in.Env.PGDatabase(), data, false)
		if err != nil {
			return err
		}
		in.logf("  ok SQL restore completed")
		return nil
	default:
		in.logf("==> restoring SQL file %s", file)
		if _, err := in.psql(in.Env.PGUser(), in.Env.PGDatabase(), data, false); err != nil {
			return err
		}
		in.logf("  ok SQL restore completed")
		return nil
	}
}

// RedisPing performs AUTH+PING against the local redis; a bare TCP accept is
// not enough (WSL relay artefacts).
func RedisPing(port int, password string) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 1500*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	var resp [64]byte
	if password != "" {
		fmt.Fprintf(conn, "*2\r\n$4\r\nAUTH\r\n$%d\r\n%s\r\n", len(password), password)
		if _, err := conn.Read(resp[:]); err != nil {
			return false
		}
	}
	fmt.Fprint(conn, "*1\r\n$4\r\nPING\r\n")
	n, err := conn.Read(resp[:])
	if err != nil || n < 3 {
		return false
	}
	return strings.HasPrefix(string(resp[:n]), "+PONG")
}

// PortOpen reports whether something accepts TCP on 127.0.0.1:port.
func PortOpen(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 1500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func quoteIdent(v string) string {
	return "\"" + strings.ReplaceAll(v, "\"", "\"\"") + "\""
}

func quoteSQL(v string) string {
	return strings.ReplaceAll(v, "'", "''")
}

// waitHealthy blocks until the compose healthchecks report healthy for both
// containers (used after up by commands that skip waitPostgres).
func (in *Infra) waitHealthy(ctx context.Context) error {
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		out, err := in.compose(true, "ps", "--format", "json")
		if err == nil && strings.Contains(out, `"Health":"healthy"`) && !strings.Contains(strings.ToLower(out), `"starting"`) {
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return errors.New("containers did not become healthy")
}
