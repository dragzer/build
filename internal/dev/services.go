package dev

import (
	"runtime"
)

// exeSuffix is appended to Go-produced binaries on Windows.
var exeSuffix = func() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}()

// Service ports (dev defaults; WEB_PORT/API_PORT overridable via deploy/.env).
const (
	// APIPort is admin-api's HTTP port.
	APIPort = 5280
	// JobsPort is jobs-runner's HTTP port.
	JobsPort = 5890
	// WebPort is the Vite dev server port.
	WebPort = 5279
)

// ServiceNames are the toggleable host services.
var ServiceNames = []string{"admin-api", "jobs-runner", "admin-web"}

// ServiceTargets is the canonical target list for CLI parsing.
var ServiceTargets = []string{"admin-api", "jobs-runner", "admin-web"}

// ServicePort returns the port a service listens on. Host services run from
// the rendered .dev-local configs, whose ports are fixed (deploy/.env
// API_PORT/WEB_PORT only steer the docker compose publish mapping, not the
// native dev listeners).
func ServicePort(name string, env DeployEnv) int {
	switch name {
	case "admin-api":
		return APIPort
	case "jobs-runner":
		return JobsPort
	case "admin-web":
		return WebPort
	}
	return 0
}

// InternalService maps the user-facing admin-web target to the internal key.
func InternalService(name string) string {
	if name == "admin-web" {
		return "vite"
	}
	return name
}

// DisplayService maps the internal vite key back to admin-web.
func DisplayService(name string) string {
	if name == "vite" {
		return "admin-web"
	}
	return name
}

// ValidTarget reports whether the string is a valid up/down target.
func ValidTarget(s string) bool {
	switch s {
	case "all", "infra", "pg", "redis":
		return true
	}
	for _, svc := range ServiceTargets {
		if s == svc {
			return true
		}
	}
	return false
}
