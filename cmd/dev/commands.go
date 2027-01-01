package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/dragzer/build/internal/clikit"
	"github.com/dragzer/build/internal/dev"
)

func newStack(plugins []string, noMigrate bool) (*dev.Stack, error) {
	return dev.NewStack(plugins, noMigrate, os.Stdout)
}

func devRunUp(args []string) error {
	fs := clikit.NewFlagSet("up")
	plugins := clikit.CommaList{}
	fs.Var(&plugins, "plugin", "plugin id(s), repeatable or comma-separated")
	noMigrate := fs.Bool("no-migrate", false, "skip migrations")
	foreground := fs.Bool("foreground", false, "stream all logs after starting")
	if err := fs.Parse(args); err != nil {
		return err
	}
	stack, err := newStack(plugins, *noMigrate)
	if err != nil {
		return err
	}
	if err := stack.Up(dev.UpOptions{Targets: fs.Args(), Plugins: plugins}); err != nil {
		return err
	}
	if *foreground {
		return devFollowAll(stack, os.Stdout)
	}
	return nil
}

func devRunDown(args []string) error {
	stack, err := newStack(nil, false)
	if err != nil {
		return err
	}
	return stack.Down(dev.DownOptions{Targets: args})
}

func devRunStatus(args []string) error {
	var jsonOut bool
	fs := clikit.NewFlagSet("status")
	fs.BoolVar(&jsonOut, "json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	stack, err := newStack(nil, false)
	if err != nil {
		return err
	}
	st := stack.Status()
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}
	stack.PrintStatus(st)
	return nil
}

func devRunLogs(args []string) error {
	follow := fsBoolFlag(args, "-f") || fsBoolFlag(args, "--follow")
	tail := intArg(args, "--tail", 50)
	var targets []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--tail" {
			i++ // skip the flag value so it is not mistaken for a target
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		targets = append(targets, a)
	}
	stack, err := newStack(nil, false)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		targets = append(targets, "admin-api", "jobs-runner", "admin-web")
	}
	for _, target := range targets {
		if target == "pg" {
			target = "postgres" // container name alias, same as up/down targets
		}
		switch target {
		case "postgres":
			fallthrough
		case "redis":
			infra := stack.InfraDriver()
			if err := infra.ContainerLogs(target, follow, tail); err != nil {
				return err
			}
		default:
			if err := dev.TailLogs(stack.LogPath(target), follow, tail, os.Stdout); err != nil {
				return err
			}
		}
	}
	return nil
}

func intArg(args []string, name string, fallback int) int {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			var n int
			if _, err := fmt.Sscanf(args[i+1], "%d", &n); err == nil {
				return n
			}
		}
		if strings.HasPrefix(a, name+"=") {
			var n int
			if _, err := fmt.Sscanf(strings.TrimPrefix(a, name+"="), "%d", &n); err == nil {
				return n
			}
		}
	}
	return fallback
}

// backendEndpointLabel renders the endpoint for human-readable output; the
// wsl backend has no endpoint, it runs docker inside WSL via wsl.exe.
func backendEndpointLabel(kind, endpoint string) string {
	if kind == string(dev.BackendWSL) {
		return "docker CLI inside WSL via wsl.exe"
	}
	return dev.DisplayEndpoint(endpoint)
}

// devRunDocker implements `dev docker [host|wsl|auto] [-probe]`: report the
// resolved docker backend; a positional argument persists the backend
// selection in app.conf ("auto" clears it); -probe re-runs detection and
// refreshes the app.conf cache.
func devRunDocker(args []string) error {
	probe := fsBoolFlag(args, "-probe") || fsBoolFlag(args, "--probe")
	var set string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		set = strings.ToLower(strings.TrimSpace(a))
		break
	}
	stack, err := newStack(nil, false)
	if err != nil {
		return err
	}
	if set != "" {
		switch set {
		case "auto":
			stack.Conf.DockerBackend = ""
		case "host", "wsl":
			stack.Conf.DockerBackend = set
		default:
			return fmt.Errorf("unknown docker backend %q (want host, wsl or auto)", set)
		}
		if err := dev.SaveAppConf(stack.Paths, stack.Conf); err != nil {
			return err
		}
	}
	b, err := dev.ResolveBackend(stack.Paths, probe || set != "")
	if err != nil {
		return err
	}
	if set != "" {
		fmt.Printf("config: docker backend -> %s (persisted in app.conf)\n", set)
	}
	translate := "none (host paths passed through)"
	if b.TranslatePaths {
		translate = "wslpath (host paths mapped into the daemon filesystem)"
	}
	endpoint := backendEndpointLabel(string(b.Kind), b.Endpoint)
	fmt.Printf("docker backend: %s\nendpoint:       %s\npaths:          %s\n",
		b.Kind, endpoint, translate)
	if err := stack.InfraDriver().DockerAvailable(); err != nil {
		return fmt.Errorf("daemon check failed: %w", err)
	}
	fmt.Println("daemon:         reachable")
	return nil
}

// devRunPg implements `dev pg <op>`.
func devRunPg(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: dev pg install|init|start|restart|stop|status|migrate|backup|import|reset [--out FILE] [--yes]")
	}
	op, opArgs := args[0], args[1:]
	var out string
	var yes bool
	fs := clikit.NewFlagSet("pg")
	fs.StringVar(&out, "out", "", "backup output file")
	fs.BoolVar(&yes, "yes", false, "assume yes for destructive operations")
	if err := fs.Parse(opArgs); err != nil {
		return err
	}
	stack, err := newStack(nil, false)
	if err != nil {
		return err
	}
	infra := stack.InfraDriver()
	switch op {
	case "install":
		return infra.Install("postgres")
	case "init":
		if err := infra.EnsurePostgres(); err != nil {
			return err
		}
		return infra.BootstrapRoles()
	case "start":
		return infra.EnsurePostgres()
	case "restart":
		if err := infra.StopService("postgres"); err != nil {
			return err
		}
		return infra.EnsurePostgres()
	case "stop":
		return infra.StopService("postgres")
	case "status":
		if infra.PostgresRunning() {
			fmt.Printf("postgres running on 127.0.0.1:%d\n", infra.Env.PGPort())
			return nil
		}
		return errors.New("postgres is not running")
	case "migrate":
		if err := infra.EnsurePostgres(); err != nil {
			return err
		}
		report, err := infra.Migrate(!fsBoolFlag(fs.Args(), "--status"))
		if err != nil {
			return err
		}
		fmt.Println(report.Summary())
		return nil
	case "backup":
		_, err := infra.Backup(out)
		return err
	case "import":
		if len(fs.Args()) == 0 {
			return errors.New("import requires a file")
		}
		if !yes && !confirmPrompt("import will overwrite the current database contents") {
			return errors.New("aborted")
		}
		return infra.Restore(fs.Args()[0])
	case "reset":
		if !yes && !confirmPrompt("reset will DROP and recreate the database (data loss)") {
			return errors.New("aborted")
		}
		if err := infra.RecreateDatabase(); err != nil {
			return err
		}
		report, err := infra.Migrate(true)
		if err != nil {
			return err
		}
		fmt.Println(report.Summary())
		return nil
	default:
		return fmt.Errorf("unknown pg operation %q", op)
	}
}

// devRunRedis implements `dev redis <op>`.
func devRunRedis(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: dev redis install|init|start|restart|stop|status|backup|import|reset [--out FILE] [--yes]")
	}
	op, opArgs := args[0], args[1:]
	var out string
	var yes bool
	fs := clikit.NewFlagSet("redis")
	fs.StringVar(&out, "out", "", "backup output file")
	fs.BoolVar(&yes, "yes", false, "assume yes for destructive operations")
	if err := fs.Parse(opArgs); err != nil {
		return err
	}
	stack, err := newStack(nil, false)
	if err != nil {
		return err
	}
	infra := stack.InfraDriver()
	switch op {
	case "install":
		return infra.Install("redis")
	case "init", "start":
		return infra.EnsureRedis()
	case "restart":
		if err := infra.StopService("redis"); err != nil {
			return err
		}
		return infra.EnsureRedis()
	case "stop":
		return infra.StopService("redis")
	case "status":
		if infra.Env.RedisPassword() != "" && infra.RedisRunning() {
			fmt.Printf("redis running on 127.0.0.1:%d\n", infra.Env.RedisPort())
			return nil
		}
		if infra.RedisRunning() {
			fmt.Printf("redis container running (AUTH+PING failed on 127.0.0.1:%d)\n", infra.Env.RedisPort())
			return nil
		}
		return errors.New("redis is not running")
	case "backup":
		_, err := infra.RedisBackup(out)
		return err
	case "import":
		if len(fs.Args()) == 0 {
			return errors.New("import requires a .rdb file")
		}
		if !yes && !confirmPrompt("import replaces the current redis dataset") {
			return errors.New("aborted")
		}
		return infra.RedisImport(fs.Args()[0])
	case "reset":
		if !yes && !confirmPrompt("reset will FLUSHALL (all keys are dropped)") {
			return errors.New("aborted")
		}
		return infra.RedisReset()
	default:
		return fmt.Errorf("unknown redis operation %q", op)
	}
}

func fsBoolFlag(args []string, name string) bool {
	for _, a := range args {
		if a == name {
			return true
		}
	}
	return false
}

func confirmPrompt(msg string) bool {
	if !stdioIsTerminal() {
		return false
	}
	fmt.Fprintf(os.Stderr, "%s? [y/N] ", msg)
	var answer string
	if _, err := fmt.Scanln(&answer); err != nil {
		return false
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

func stdioIsTerminal() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func devFollowAll(stack *dev.Stack, w io.Writer) error {
	paths := []string{
		stack.LogPath("admin-api"),
		stack.LogPath("jobs-runner"),
		stack.LogPath("admin-web"),
	}
	return dev.TailAll(paths, w)
}
