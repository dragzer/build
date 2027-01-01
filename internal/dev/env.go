// Package dev implements the `dev` development stack: Docker-backed
// postgres/redis (on Windows against the WSL docker engine through the
// loopback socat relay), host migrations, rendered host configs, zero-copy
// devgen and air/Vite process supervision on the current host.
package dev

import (
	"encoding/json"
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
// repositories (directories with manifest.json, excluding system/build)
// and any entries of the workspace manifest <root>/dev-plugins.json.
func DiscoverPlugins(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return []string{RequiredPlugin}
	}
	names := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if strings.EqualFold(name, RequiredPlugin) || strings.EqualFold(name, "build") {
			continue
		}
		if entry.IsDir() && fileExists(filepath.Join(root, name, "manifest.json")) {
			names[name] = true
		}
	}
	for id := range LoadWorkspacePlugins(root) {
		if !strings.EqualFold(id, RequiredPlugin) && !strings.EqualFold(id, "build") {
			names[id] = true
		}
	}
	list := make([]string, 0, len(names))
	for name := range names {
		list = append(list, name)
	}
	sort.Strings(list)
	return append([]string{RequiredPlugin}, list...)
}

// workspacePluginsFile is the workspace-level manifest of externally hosted
// plugin checkouts (dev-plugins.json). Entries map a plugin id to a local
// directory, which may live anywhere on disk (e.g. a mounted share from the
// machine that develops the plugin). dzb new-plugin -with-plugins seeds the
// per-repo copy under .dragz-work/; this file is the workspace-level view
// consumed by the dev CLI.
const workspacePluginsFile = "dev-plugins.json"

// LoadWorkspacePlugins parses <root>/dev-plugins.json and returns id →
// absolute directory for entries whose path exists. Relative paths resolve
// against root. Entries with missing directories are skipped so callers can
// fall back to sibling discovery.
func LoadWorkspacePlugins(root string) map[string]string {
	mapped := map[string]string{}
	data, err := os.ReadFile(filepath.Join(root, workspacePluginsFile))
	if err != nil {
		return mapped
	}
	var doc struct {
		Version int `json:"version"`
		Plugins []struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.Version != 1 {
		return mapped
	}
	for _, p := range doc.Plugins {
		id := strings.TrimSpace(p.ID)
		path := strings.TrimSpace(p.Path)
		if id == "" || path == "" {
			continue
		}
		dir := path
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
		if !dirExists(dir) {
			continue
		}
		mapped[strings.ToLower(id)] = filepath.Clean(dir)
	}
	return mapped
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
