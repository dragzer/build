// Package dev implements the `dev` development stack: Docker-backed
// postgres/redis (on Windows against the WSL docker engine through the
// loopback socat relay), host migrations, rendered host configs, zero-copy
// devgen and air/Vite process supervision on the current host.
package dev

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DeployEnv is a parsed deploy/.env with the dev defaults shared with compose.
type DeployEnv struct {
	m map[string]string
}

// LoadEnv parses the KEY=value dotenv file at path (comments, `export ` prefix
// and matching single/double quotes allowed). A missing file yields defaults.
func LoadEnv(path string) DeployEnv {
	e := DeployEnv{m: map[string]string{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return e
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		t = strings.TrimPrefix(t, "export ")
		key, value, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' && value[len(value)-1] == '"' || value[0] == '\'' && value[len(value)-1] == '\'') {
			value = value[1 : len(value)-1]
		}
		e.m[key] = value
	}
	return e
}

// Get returns the value for key or the fallback.
func (e DeployEnv) Get(key, fallback string) string {
	if v, ok := e.m[key]; ok {
		return v
	}
	return fallback
}

// PGPort returns DB_PORT (default 5432).
func (e DeployEnv) PGPort() int { return atoiOr(e.Get("DB_PORT", "5432"), 5432) }

// RedisPort returns REDIS_PORT (default 6379).
func (e DeployEnv) RedisPort() int { return atoiOr(e.Get("REDIS_PORT", "6379"), 6379) }

// PGDatabase returns PG_DATABASE (default dragz_admin).
func (e DeployEnv) PGDatabase() string { return e.Get("PG_DATABASE", "dragz_admin") }

// PGUser returns PG_USER (default dragz_admin).
func (e DeployEnv) PGUser() string { return e.Get("PG_USER", "dragz_admin") }

// PGPassword returns PG_PASSWORD (default dragz_admin).
func (e DeployEnv) PGPassword() string { return e.Get("PG_PASSWORD", "dragz_admin") }

// RedisPassword returns REDIS_PASSWORD (dev default dragz_redis_dev).
func (e DeployEnv) RedisPassword() string { return e.Get("REDIS_PASSWORD", "dragz_redis_dev") }

func atoiOr(s string, fallback int) int {
	n := 0
	if s == "" {
		return fallback
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return fallback
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// RequiredPlugin is the built-in system core: always selected.
const RequiredPlugin = "system"

// IsRequiredPlugin reports whether name is the mandatory system core.
func IsRequiredPlugin(name string) bool {
	return strings.EqualFold(name, RequiredPlugin)
}

// DiscoverPlugins lists the mandatory system core plus sibling plugin
// repositories (directories with manifest.json, excluding system/build).
func DiscoverPlugins(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return []string{RequiredPlugin}
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.EqualFold(name, RequiredPlugin) || strings.EqualFold(name, "build") {
			continue
		}
		if entry.IsDir() && fileExists(filepath.Join(root, name, "manifest.json")) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return append([]string{RequiredPlugin}, names...)
}

// ExternalPlugins filters out the mandatory system core.
func ExternalPlugins(plugins []string) []string {
	var out []string
	for _, p := range plugins {
		if !IsRequiredPlugin(p) && strings.TrimSpace(p) != "" {
			out = append(out, strings.TrimSpace(p))
		}
	}
	return out
}

// CanonicalPlugins normalises the selection: trimmed, sorted, deduplicated,
// system first. The mandatory system core is always part of the result,
// whether or not the caller listed it.
func CanonicalPlugins(plugins []string) []string {
	seen := map[string]bool{}
	var ids []string
	for _, p := range plugins {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		ids = append(ids, p)
	}
	if !seen[RequiredPlugin] {
		ids = append(ids, RequiredPlugin)
		seen[RequiredPlugin] = true
	}
	sort.Strings(ids)
	for i, id := range ids {
		if IsRequiredPlugin(id) {
			copy(ids[1:i+1], ids[0:i])
			ids[0] = id
			break
		}
	}
	return ids
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// FNV1a64 is the 64-bit FNV-1a hash used for generated directory names.
func FNV1a64(text string) uint64 {
	const offset64, prime64 = 14695981039346656037, 1099511628211
	h := uint64(offset64)
	for i := 0; i < len(text); i++ {
		h ^= uint64(text[i])
		h *= prime64
	}
	return h
}

// GenDirName is the fixed 16-hex name derived from the canonical plugin list.
func GenDirName(plugins []string) string {
	joined := strings.Join(CanonicalPlugins(plugins), "-")
	return fmt.Sprintf("%016x", FNV1a64(joined))
}
