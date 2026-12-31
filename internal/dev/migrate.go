package dev

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MigState classifies one migration against the applied ledger.
type MigState int

// Migration states.
const (
	MigApplied MigState = iota
	MigPending
	MigDrift
)

// MigrateEntry is one migration's plan row.
type MigrateEntry struct {
	Version         string
	State           MigState
	AppliedChecksum string
	CurrentChecksum string
}

// MigrateReport summarizes the plan/apply run.
type MigrateReport struct {
	Entries         []MigrateEntry
	NewlyApplied    int
	UnknownVersions []string
}

// Summary is a one-line status string.
func (r MigrateReport) Summary() string {
	applied, pending, drift := 0, 0, 0
	for _, e := range r.Entries {
		switch e.State {
		case MigApplied:
			applied++
		case MigPending:
			pending++
		case MigDrift:
			drift++
		}
	}
	return fmt.Sprintf("%d applied, %d pending, %d drift", applied, pending, drift)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ScanMigrations lists NNN_snake_name.sql files sorted by name.
func ScanMigrations(dir string) ([]struct{ Version, Name, Path string }, error) {
	if !dirExists(dir) {
		return nil, fmt.Errorf("no migrations directory at %s", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	type row = struct{ Version, Name, Path string }
	var out []row
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".sql") {
			continue
		}
		version, ok := MigrationVersion(name)
		if !ok {
			return nil, fmt.Errorf("invalid migration filename: %s (expected NNN_snake_name.sql)", name)
		}
		out = append(out, row{version, name, filepath.Join(dir, name)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if len(out) == 0 {
		return nil, fmt.Errorf("no migration files in %s", dir)
	}
	return out, nil
}

// MigrationVersion validates and returns the NNN_snake_name stem.
func MigrationVersion(name string) (string, bool) {
	stem := strings.TrimSuffix(name, ".sql")
	if stem == name {
		return "", false
	}
	b := []byte(stem)
	if len(b) < 5 || !isDigits(b[:3]) || b[3] != '_' {
		return "", false
	}
	for _, c := range b[4:] {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return "", false
		}
	}
	return stem, true
}

func isDigits(b []byte) bool {
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(b) > 0
}

// PlanMigrations compares repo migrations with the applied ledger.
func PlanMigrations(entries []struct{ Version, Name, Path string }, ledger map[string]string) ([]MigrateEntry, error) {
	var out []MigrateEntry
	for _, e := range entries {
		data, err := os.ReadFile(e.Path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", e.Path, err)
		}
		sum := sha256Hex(data)
		state := MigPending
		if prev, ok := ledger[e.Version]; ok {
			if strings.TrimSpace(prev) == sum {
				state = MigApplied
			} else {
				state = MigDrift
			}
		}
		entry := MigrateEntry{Version: e.Version, State: state, CurrentChecksum: sum}
		if applied, ok := ledger[e.Version]; ok {
			entry.AppliedChecksum = applied
		}
		out = append(out, entry)
	}
	return out, nil
}

// UnknownLedgerVersions lists ledger rows absent from the repository.
func UnknownLedgerVersions(entries []struct{ Version, Name, Path string }, ledger map[string]string) []string {
	known := map[string]bool{}
	for _, e := range entries {
		known[e.Version] = true
	}
	var out []string
	for version := range ledger {
		if !known[version] {
			out = append(out, version)
		}
	}
	sort.Strings(out)
	return out
}

// BootstrapRoles applies postgres-init.sql and re-asserts role passwords.
func (in *Infra) BootstrapRoles() error {
	initSQL := filepath.Join(in.Paths.Deploy, "config", "postgres", "postgres-init.sql")
	if !fileExists(initSQL) {
		return fmt.Errorf("missing %s", initSQL)
	}
	in.logf("==> ensuring RLS roles and grants (postgres-init.sql)")
	data, err := os.ReadFile(initSQL)
	if err != nil {
		return err
	}
	if _, err := in.psql(in.Env.PGUser(), in.Env.PGDatabase(), data, false); err != nil {
		return err
	}
	in.logf("==> setting role passwords from deploy/.env")
	alter := fmt.Sprintf(
		"ALTER ROLE %s WITH PASSWORD '%s'; ALTER ROLE %s WITH PASSWORD '%s'; ALTER ROLE %s WITH PASSWORD '%s';",
		in.Env.Get("APP_DB_USER", "dragz_app"), quoteSQL(in.Env.Get("APP_DB_PASSWORD", "dragz_app")),
		in.Env.Get("MIGRATE_DB_USER", "dragz_migrate"), quoteSQL(in.Env.Get("MIGRATE_DB_PASSWORD", "dragz_migrate")),
		in.Env.Get("PLATFORM_DB_USER", "dragz_platform"), quoteSQL(in.Env.Get("PLATFORM_DB_PASSWORD", "dragz_platform")),
	)
	_, err = in.psql(in.Env.PGUser(), in.Env.PGDatabase(), []byte(alter), false)
	return err
}

// Migrate plans and (with apply) applies pending host migrations; every
// pending migration and its ledger row share one transaction.
func (in *Infra) Migrate(apply bool) (MigrateReport, error) {
	var report MigrateReport
	migrationsDir := filepath.Join(in.StackRoot, "server", "migrations")
	entries, err := ScanMigrations(migrationsDir)
	if err != nil {
		return report, err
	}
	pgUser, migrateUser := in.Env.PGUser(), in.Env.Get("MIGRATE_DB_USER", "dragz_migrate")

	if apply {
		if err := in.BootstrapRoles(); err != nil {
			return report, err
		}
		in.logf("==> ensuring the migration ledger")
		_, err = in.psql(migrateUser, in.Env.PGDatabase(), []byte(
			"CREATE TABLE IF NOT EXISTS schema_migration (version VARCHAR(128) PRIMARY KEY, checksum CHAR(64) NOT NULL, applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW())",
		), false)
		if err != nil {
			return report, err
		}
	}

	ledger := map[string]string{}
	ledgerRows, ledgerErr := in.psql(pgUser, in.Env.PGDatabase(), []byte("SELECT version, checksum FROM schema_migration"), true)
	if ledgerErr != nil || strings.TrimSpace(ledgerRows) == "" {
		// The table may not exist yet in a fresh database.
		probe, probeErr := in.psql(pgUser, in.Env.PGDatabase(), []byte("SELECT to_regclass('public.schema_migration') IS NOT NULL"), true)
		if probeErr == nil && strings.TrimSpace(probe) == "t" && ledgerErr != nil {
			return report, fmt.Errorf("read migration ledger: %w", ledgerErr)
		}
	} else {
		for _, line := range strings.Split(ledgerRows, "\n") {
			version, checksum, ok := strings.Cut(strings.TrimSpace(line), "|")
			if ok {
				ledger[strings.TrimSpace(version)] = strings.TrimSpace(checksum)
			}
		}
	}

	planned, err := PlanMigrations(entries, ledger)
	if err != nil {
		return report, err
	}
	report = MigrateReport{Entries: planned, UnknownVersions: UnknownLedgerVersions(entries, ledger)}
	if len(report.UnknownVersions) > 0 {
		in.logf("     note: applied migrations not present in repo: %s", strings.Join(report.UnknownVersions, ", "))
	}
	if apply {
		for _, e := range planned {
			if e.State != MigDrift {
				continue
			}
			prev := e.AppliedChecksum
			if len(prev) > 12 {
				prev = prev[:12]
			}
			return report, fmt.Errorf(
				"migration %s was edited after it was applied (applied %s, current %s) - restore the file or add a new NNN_ file",
				e.Version, prev, e.CurrentChecksum[:12])
		}
		for i, e := range planned {
			if e.State != MigPending {
				continue
			}
			in.logf("==> applying %s", e.Version)
			body, err := os.ReadFile(entries[i].Path)
			if err != nil {
				return report, fmt.Errorf("read %s: %w", entries[i].Path, err)
			}
			combined := fmt.Sprintf("%s\n;\nINSERT INTO schema_migration (version, checksum) VALUES ('%s', '%s');\n",
				strings.TrimRight(string(body), " \t\n\r"), e.Version, e.CurrentChecksum)
			tx := fmt.Sprintf("BEGIN;\n%s\nCOMMIT;\n", strings.TrimRight(combined, "\n"))
			if _, err := in.psql(migrateUser, in.Env.PGDatabase(), []byte(tx), false); err != nil {
				return report, err
			}
			report.NewlyApplied++
		}
		in.logf("  ok migrations up to date (%s, %d new)", report.Summary(), report.NewlyApplied)
	}
	return report, nil
}

// EnablePlugins marks the selected external plugins enabled in sys_plugin.
func (in *Infra) EnablePlugins(plugins []string) error {
	var ids []string
	for _, id := range plugins {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if !ValidPluginID(id) {
			return fmt.Errorf("invalid plugin id: %s", id)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	in.logf("==> enabling plugins in sys_plugin: %s", strings.Join(ids, ", "))
	var sb strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&sb, "INSERT INTO sys_plugin (plugin_id, name, version, description, is_builtin, enabled) VALUES ('%s', '%s', '0.0.0', '', false, true) ON CONFLICT (plugin_id) DO UPDATE SET enabled = true, updated_at = NOW();", id, id)
	}
	_, err := in.psql(in.Env.PGUser(), in.Env.PGDatabase(), []byte(sb.String()), false)
	if err != nil {
		return err
	}
	in.logf("  ok plugins enabled: %s", strings.Join(ids, ", "))
	return nil
}

// ValidPluginID enforces the lowercase id convention (3-16 chars).
func ValidPluginID(id string) bool {
	b := []byte(id)
	if len(b) < 3 || len(b) > 16 || b[0] < 'a' || b[0] > 'z' {
		return false
	}
	for _, c := range b[1:] {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

var errNoLedger = errors.New("schema_migration table missing")
