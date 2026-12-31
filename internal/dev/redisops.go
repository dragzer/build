package dev

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// RedisBackup triggers a BGSAVE and copies dump.rdb out of the container.
func (in *Infra) RedisBackup(out string) (string, error) {
	if err := in.EnsureRedis(); err != nil {
		return "", err
	}
	if out == "" {
		base := in.Paths.BackupsDir()
		out = filepath.Join(base, fmt.Sprintf("redis-%s.rdb", time.Now().Format("20060102-150405")))
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", err
	}
	in.logf("==> redis BGSAVE -> %s", out)
	if _, err := in.compose(true, "exec", "-T", "redis", "redis-cli", "--no-auth-warning", "BGSAVE"); err != nil {
		return "", fmt.Errorf("bgsave: %w", err)
	}
	time.Sleep(2 * time.Second)
	if _, err := in.compose(false, "cp", "redis:/data/dump.rdb", out); err != nil {
		return "", fmt.Errorf("copy dump.rdb: %w", err)
	}
	in.logf("  ok redis backup -> %s", out)
	return out, nil
}

// RedisImport replaces the dataset with a .rdb file (redis is restarted).
func (in *Infra) RedisImport(file string) error {
	if _, err := os.Stat(file); err != nil {
		return err
	}
	in.logf("==> stopping redis for import")
	if _, err := in.compose(false, "rm", "--stop", "--force", "redis"); err != nil {
		return err
	}
	if _, err := in.compose(false, "cp", file, "redis:/data/dump.rdb"); err != nil {
		return err
	}
	in.logf("  ok redis import complete")
	return in.EnsureRedis()
}

// RedisReset flushes all keys.
func (in *Infra) RedisReset() error {
	if err := in.EnsureRedis(); err != nil {
		return err
	}
	in.logf("==> flushing all redis keys")
	_, err := in.compose(true, "exec", "-T", "redis", "redis-cli", "--no-auth-warning", "FLUSHALL")
	return err
}
