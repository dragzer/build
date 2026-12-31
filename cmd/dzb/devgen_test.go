package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAcquireDevBuildLockSerializes(t *testing.T) {
	dir := t.TempDir()
	unlock, err := acquireDevBuildLock(dir)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}

	acquired := make(chan func(), 1)
	go func() {
		u, err := acquireDevBuildLock(dir)
		if err == nil {
			acquired <- u
		}
	}()

	select {
	case <-acquired:
		t.Fatal("second caller acquired the build lock while the first held it")
	case <-time.After(100 * time.Millisecond):
	}

	unlock()
	select {
	case u := <-acquired:
		u()
	case <-time.After(3 * time.Second):
		t.Fatal("waiting caller never acquired the build lock after release")
	}
}

func TestAcquireDevBuildLockRecoversStaleLock(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, devBuildLockDir)
	if err := os.MkdirAll(lockPath, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-devBuildLockStale - time.Minute)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}
	unlock, err := acquireDevBuildLock(dir)
	if err != nil {
		t.Fatalf("stale lock not recovered: %v", err)
	}
	unlock()
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("lock dir still present after unlock: %v", err)
	}
}
