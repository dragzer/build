package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/dragzer/build/internal/dev"
)

// cmdWSL implements `dzb wsl ...` on Windows (the default mode there).
func cmdWSL(args []string) error {
	return dev.RunWSL(args, os.Stdout)
}

// DevVerbs are commands routable through a mode (local|wsl); used so bare
// `dzb up` etc. resolve to the platform default mode.
var DevVerbs = map[string]bool{
	"up": true, "down": true, "restart": true, "status": true, "logs": true,
	"open": true, "config": true, "pg": true, "redis": true,
}

// cmdLocal implements `dzb local <verb> [args]`; `dzb wsl` forwards here
// inside WSL. When no verb is given and stdout is a terminal, the TUI runs.
func cmdLocal(mode string, args []string) error {
	verb := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		verb = args[0]
		args = args[1:]
	}
	switch verb {
	case "":
		return dev.RunTUIOrStatus(mode, os.Stdout)
	case "up":
		return devRunUp(mode, args)
	case "down":
		return devRunDown(mode, args)
	case "restart":
		return devRunRestart(mode, args)
	case "status":
		return devRunStatus(mode, args)
	case "logs":
		return devRunLogs(mode, args)
	case "open":
		return devRunOpen(mode, args)
	case "config":
		return devRunConfig(mode, args)
	case "pg":
		return devRunPg(mode, args)
	case "redis":
		return devRunRedis(mode, args)
	case "help", "-h", "--help":
		devUsage(mode)
		return nil
	default:
		return fmt.Errorf("unknown %s command %q (try `dzb %s help`)", mode, verb, mode)
	}
}

func devUsage(mode string) {
	fmt.Fprintf(os.Stderr, `usage: dzb %s <command> [flags]

commands:
  (none)              interactive panel when stdout is a terminal
  up [targets...]     default: start all services (infra auto-started when needed)
                      targets: all (infra+migrations+services), infra (pg+redis+migrations),
                               pg, redis, admin-api, jobs-runner, admin-web
                      flags: --plugins a,b --no-migrate --foreground
  down [targets...]   default: stop all services (infra stays up)
                      targets: all (also stops infra), infra, pg, redis, or a service
  restart [targets...]  stop then start the given targets
  status [--json]     show infra and service state
  logs [targets...] [-f] [--tail N]
  open                open the admin frontend in a browser
  config [--json]     print the effective configuration
  pg    install|init|start|restart|stop|status|migrate|backup|import|reset
                      flags: --out FILE  --yes
  redis install|init|start|restart|stop|status|backup|import|reset
                      flags: --out FILE  --yes
`, mode)
}

func newStack(mode string, plugins []string, noMigrate bool) (*dev.Stack, error) {
	return dev.NewStack(plugins, noMigrate, os.Stdout)
}

func devRunUp(mode string, args []string) error {
	fs := newFlagSet("up")
	plugins := multiFlag{}
	fs.Var(&plugins, "plugin", "plugin id to include (repeatable)")
	noMigrate := fs.Bool("no-migrate", false, "skip migrations")
	foreground := fs.Bool("foreground", false, "stream all logs after starting")
	if err := fs.Parse(args); err != nil {
		return err
	}
	stack, err := newStack(mode, plugins, *noMigrate)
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

func devRunDown(mode string, args []string) error {
	stack, err := newStack(mode, nil, false)
	if err != nil {
		return err
	}
	return stack.Down(dev.DownOptions{Targets: args})
}

func devRunRestart(mode string, args []string) error {
	stack, err := newStack(mode, nil, false)
	if err != nil {
		return err
	}
	targets := normalizeTargetArgs(args)
	if err := stack.Down(dev.DownOptions{Targets: targets}); err != nil {
		return err
	}
	return stack.Up(dev.UpOptions{Targets: targets})
}

func normalizeTargetArgs(args []string) []string {
	var out []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") && dev.ValidTarget(a) {
			out = append(out, a)
		}
	}
	return out
}

func devRunStatus(mode string, args []string) error {
	var jsonOut bool
	fs := newFlagSet("status")
	fs.BoolVar(&jsonOut, "json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	stack, err := newStack(mode, nil, false)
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

func devRunLogs(mode string, args []string) error {
	follow := fs_bool(args, "-f", "--follow")
	tail := intArg(args, "--tail", 50)
	var targets []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			targets = append(targets, a)
		}
	}
	stack, err := newStack(mode, nil, false)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		targets = append(targets, "admin-api", "jobs-runner", "admin-web")
	}
	env := dev.LoadEnv(stack.Paths.Deploy + string(os.PathSeparator) + ".env")
	for _, target := range targets {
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
	_ = env
	return nil
}

func fs_bool(args []string, names ...string) bool {
	for _, a := range args {
		for _, n := range names {
			if a == n {
				return true
			}
		}
	}
	return false
}

func intArg(args []string, name string, fallback int) int {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			var n int
			if _, err := fmt.Sscanf(args[i+1], "%d", &n); err == nil {
				return n
			}
		}
	}
	return fallback
}

func devRunOpen(mode string, args []string) error {
	stack, err := newStack(mode, nil, false)
	if err != nil {
		return err
	}
	return stack.Open()
}

func devRunConfig(mode string, args []string) error {
	var jsonOut bool
	fs := newFlagSet("config")
	fs.BoolVar(&jsonOut, "json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	stack, err := newStack(mode, nil, false)
	if err != nil {
		return err
	}
	if jsonOut {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"root":      stack.Paths.Root,
			"build":     stack.Paths.Build,
			"deploy":    stack.Paths.Deploy,
			"plugins":   stack.Plugins,
			"genDir":    stack.Paths.GenDir(stack.Plugins),
			"noMigrate": stack.NoMigrate,
		})
	}
	fmt.Printf("root:     %s\nbuild:    %s\ndeploy:   %s\ngen dir:  %s\nplugins:  %s\n",
		stack.Paths.Root, stack.Paths.Build, stack.Paths.Deploy,
		stack.Paths.GenDir(stack.Plugins), strings.Join(stack.Plugins, ", "))
	return nil
}

// devRunPg implements `dzb local pg <op>`.
func devRunPg(mode string, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: dzb " + mode + " pg install|init|start|stop|status|migrate|backup|import|reset [--out FILE] [--yes]")
	}
	op, opArgs := args[0], args[1:]
	var out string
	var yes bool
	fs := newFlagSet("pg")
	fs.StringVar(&out, "out", "", "backup output file")
	fs.BoolVar(&yes, "yes", false, "assume yes for destructive operations")
	if err := fs.Parse(opArgs); err != nil {
		return err
	}
	stack, err := newStack(mode, nil, false)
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
		if fsBoolFlag(fs.Args(), "--status") {
			report, err := infra.Migrate(false)
			if err != nil {
				return err
			}
			fmt.Println(report.Summary())
			return nil
		}
		report, err := infra.Migrate(true)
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

// devRunRedis implements `dzb local redis <op>`.
func devRunRedis(mode string, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: dzb " + mode + " redis install|init|start|stop|status|backup|import|reset [--out FILE] [--yes]")
	}
	op, opArgs := args[0], args[1:]
	var out string
	var yes bool
	fs := newFlagSet("redis")
	fs.StringVar(&out, "out", "", "backup output file")
	fs.BoolVar(&yes, "yes", false, "assume yes for destructive operations")
	if err := fs.Parse(opArgs); err != nil {
		return err
	}
	stack, err := newStack(mode, nil, false)
	if err != nil {
		return err
	}
	infra := stack.InfraDriver()
	switch op {
	case "install":
		return infra.Install("redis")
	case "init":
		return infra.EnsureRedis()
	case "start":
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

var _ = io.Discard
