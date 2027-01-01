// Command dev is the standalone local-development CLI for the dragzer
// repository family. It drives the docker-backed postgres/redis infra,
// migrations, air hot-reload services and the Vite frontend, plus pg/redis
// data operations. It shares the runtime in internal/dev with the build CLI
// (dzb), which owns staging/assembly/packaging contracts and devbuild.
package main

import (
	"fmt"
	"os"

	"github.com/dragzer/build/internal/dev"
)

func main() {
	if len(os.Args) < 2 {
		if err := dev.RunTUIOrStatus(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "dev: %v\n", err)
			os.Exit(1)
		}
		return
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	var err error
	switch cmd {
	case "up":
		err = devRunUp(args)
	case "down":
		err = devRunDown(args)
	case "restart":
		err = devRunRestart(args)
	case "status":
		err = devRunStatus(args)
	case "logs":
		err = devRunLogs(args)
	case "open":
		err = devRunOpen()
	case "config":
		err = devRunConfig(args)
	case "pg":
		err = devRunPg(args)
	case "redis":
		err = devRunRedis(args)
	case "docker":
		err = devRunDocker(args)
	case "help", "--help", "-h":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "dev: unknown command %q\n", cmd)
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "dev %s: %v\n", cmd, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: dev <command> [flags]

commands:
  (none)              interactive panel when stdout is a terminal
  up [targets...]     default: start all services only; infra is never touched
                      (postgres down or configs missing -> run "up infra" first)
                      targets: all (infra+migrations+services), infra (pg+redis+migrations),
                               pg, redis, admin-api, jobs-runner, admin-web
                      flags: --plugins a,b --no-migrate --foreground
  down [targets...]   default: stop all services (infra stays up)
                      targets: all (also stops infra), infra, pg, redis, or a service
  restart [targets...]  stop then start the given targets
  status [--json]     show infra and service state
  logs [targets...] [-f] [--tail N]
  open                open the admin frontend in a browser
  config [-docker-backend auto|desktop|wsl|wsl-cli] [--json]
                      print (or change) the effective configuration
  docker [-probe]     show the resolved docker backend; -probe re-detects
  pg    install|init|start|restart|stop|status|migrate|backup|import|reset
                      flags: --out FILE  --yes
  redis install|init|start|restart|stop|status|backup|import|reset
                      flags: --out FILE  --yes
`)
}
