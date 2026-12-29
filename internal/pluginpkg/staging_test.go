package pluginpkg

import (
	"os"
	"path/filepath"
	"testing"
)

func writeStagedFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestPrepareBuildAssetsCopiesDeployDockerAndConfig(t *testing.T) {
	root := t.TempDir()
	buildDir := filepath.Join(root, "build")
	staging := filepath.Join(root, "staging")

	writeStagedFile(t, filepath.Join(buildDir, "deploy", "docker", "Dockerfile.server"), "FROM scratch\n")
	writeStagedFile(t, filepath.Join(buildDir, "deploy", "docker", "Dockerfile.admin"), "FROM scratch\n")
	writeStagedFile(t, filepath.Join(buildDir, "deploy", "docker", "nginx.conf"), "server {}\n")
	writeStagedFile(t, filepath.Join(buildDir, "deploy", "config", "server", "admin-api.yaml"), "Name: admin-api\n")
	writeStagedFile(t, filepath.Join(buildDir, "deploy", "config", "postgres", "postgres-init.sql"), "SELECT 1;\n")
	writeStagedFile(t, filepath.Join(buildDir, "deploy", "scripts", "deploy.sh"), "#!/usr/bin/env bash\n")
	writeStagedFile(t, filepath.Join(buildDir, ".dockerignore"), "node_modules\n")
	writeStagedFile(t, filepath.Join(staging, "server", "go.mod"), "module example.com/x\n")

	if err := PrepareBuildAssets(staging, buildDir); err != nil {
		t.Fatalf("PrepareBuildAssets: %v", err)
	}

	for _, rel := range []string{
		".build-assets/deploy/docker/Dockerfile.server",
		".build-assets/deploy/docker/Dockerfile.admin",
		".build-assets/deploy/docker/nginx.conf",
		".build-assets/deploy/config/server/admin-api.yaml",
		".build-assets/deploy/config/postgres/postgres-init.sql",
		".dockerignore",
	} {
		if _, err := os.Stat(filepath.Join(staging, filepath.FromSlash(rel))); err != nil {
			t.Errorf("expected staged asset %s: %v", rel, err)
		}
	}
	// Only docker/ and config/ belong in the build context; scripts stay in the build repo.
	if _, err := os.Stat(filepath.Join(staging, ".build-assets", "deploy", "scripts")); !os.IsNotExist(err) {
		t.Errorf("scripts should not be copied into .build-assets, got err=%v", err)
	}

	// An existing .dockerignore in the staging root is never overwritten.
	writeStagedFile(t, filepath.Join(staging, ".dockerignore"), "keep me\n")
	if err := PrepareBuildAssets(staging, buildDir); err != nil {
		t.Fatalf("second PrepareBuildAssets: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(staging, ".dockerignore"))
	if err != nil {
		t.Fatalf("read staged .dockerignore: %v", err)
	}
	if string(body) != "keep me\n" {
		t.Errorf(".dockerignore overwritten: %q", string(body))
	}
}

func TestPrepareBuildAssetsToleratesMissingDeployDir(t *testing.T) {
	root := t.TempDir()
	staging := filepath.Join(root, "staging")
	writeStagedFile(t, filepath.Join(staging, "server", "go.mod"), "module example.com/x\n")
	if err := PrepareBuildAssets(staging, filepath.Join(root, "build")); err != nil {
		t.Fatalf("PrepareBuildAssets without deploy dir: %v", err)
	}
}
