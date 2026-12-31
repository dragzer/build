package dev

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RenderHostConfigs writes ${STACK_ROOT}/server/.dev-local/{admin-api,
// jobs-runner}.yaml from deploy/config/server/*.yaml and deploy/.env. Both
// docker and native deployments publish postgres/redis on 127.0.0.1:<port>.
func RenderHostConfigs(in *Infra, stackRoot string) error {
	devLocal := filepath.Join(stackRoot, "server", ".dev-local")
	in.logf("==> rendering host configs into %s", devLocal)
	if err := os.MkdirAll(devLocal, 0o755); err != nil {
		return err
	}
	env := in.Env
	hostDB := fmt.Sprintf("127.0.0.1:%d", env.PGPort())
	hostRedis := fmt.Sprintf("127.0.0.1:%d", env.RedisPort())
	dbName := env.PGDatabase()
	values := map[string]string{
		"DB_DSN": fmt.Sprintf("postgres://%s:%s@%s/%s?sslmode=disable",
			env.Get("APP_DB_USER", "dragz_app"), env.Get("APP_DB_PASSWORD", "dragz_app"), hostDB, dbName),
		"DB_MIGRATE_DSN": fmt.Sprintf("postgres://%s:%s@%s/%s?sslmode=disable",
			env.Get("MIGRATE_DB_USER", "dragz_migrate"), env.Get("MIGRATE_DB_PASSWORD", "dragz_migrate"), hostDB, dbName),
		"DB_PLATFORM_DSN": fmt.Sprintf("postgres://%s:%s@%s/%s?sslmode=disable",
			env.Get("PLATFORM_DB_USER", "dragz_platform"), env.Get("PLATFORM_DB_PASSWORD", "dragz_platform"), hostDB, dbName),
		"REDIS_ADDR": hostRedis,
	}
	for _, kv := range [][2]string{
		{"ALLOW_DEV_SECRETS", "true"},
		{"LOG_LEVEL", "info"},
		{"REDIS_PASSWORD", "dragz_redis_dev"},
		{"TZ", "Asia/Shanghai"},
		{"ADMIN_AUTH_SECRET", "development-only-replace-before-production-123456"},
		{"COOKIE_SECURE", "false"},
		{"COOKIE_DOMAIN", ""},
		{"BOOTSTRAP_ADMIN_USERNAME", "admin"},
		{"BOOTSTRAP_ADMIN_PASSWORD", "Dragz123"},
		{"CONFIG_MASTER_KEY", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="},
		{"METRICS_ENABLED", "false"},
	} {
		values[kv[0]] = env.Get(kv[0], kv[1])
	}
	for _, svc := range []string{"admin-api", "jobs-runner"} {
		src := filepath.Join(in.Paths.Deploy, "config", "server", svc+".yaml")
		raw, err := os.ReadFile(src)
		if err != nil {
			return fmt.Errorf("read %s: %w", src, err)
		}
		rendered := strings.ReplaceAll(ExpandVars(string(raw), values), "\r\n", "\n")
		dst := filepath.Join(devLocal, svc+".yaml")
		if err := os.WriteFile(dst, []byte(rendered), 0o644); err != nil {
			return fmt.Errorf("write %s: %w", dst, err)
		}
	}
	return nil
}

// ExpandVars substitutes ${KEY} placeholders; unknown keys stay untouched.
func ExpandVars(text string, values map[string]string) string {
	var out strings.Builder
	for {
		start := strings.Index(text, "${")
		if start < 0 {
			out.WriteString(text)
			return out.String()
		}
		out.WriteString(text[:start])
		rest := text[start+2:]
		end := strings.Index(rest, "}")
		if end < 0 || !validVarKey(rest[:end]) {
			out.WriteString("${")
			text = rest
			continue
		}
		if val, ok := values[rest[:end]]; ok {
			out.WriteString(val)
		} else {
			out.WriteString(text[start : start+2+end+1])
		}
		text = rest[end+1:]
	}
}

func validVarKey(key string) bool {
	if key == "" {
		return false
	}
	for i, c := range key {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}
