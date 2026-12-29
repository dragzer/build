package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSkipHostAdminKeepsAssemblePatchedFiles(t *testing.T) {
	for _, rel := range []string{
		"router/page-map.tsx",
		"router/page-map.test.tsx",
		"plugins/registry.tsx",
		"locales/en.json",
		"locales/zh.json",
		".vite/deps/chunk.js",
	} {
		if !skipHostAdmin(rel, false) {
			t.Errorf("skipHostAdmin(%q) = false, want true (assemble patches this)", rel)
		}
	}
	for _, rel := range []string{
		"pages/system/auth-providers.tsx",
		"components/ResourceCrudPage.tsx",
		"api/http.ts",
	} {
		if skipHostAdmin(rel, false) {
			t.Errorf("skipHostAdmin(%q) = true, want false (plain source must mirror)", rel)
		}
	}
}

func TestBuildMappingsMirrorsSystemAdminSrc(t *testing.T) {
	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, "system", "server", "plugins", "system"))
	mustMkdir(t, filepath.Join(root, "system", "admin", "src"))
	staging := filepath.Join(root, "staging")

	maps, err := buildMappings(root, staging, nil)
	if err != nil {
		t.Fatalf("buildMappings: %v", err)
	}
	wantDst := filepath.Join(staging, "admin", "src")
	for _, m := range maps {
		if m.dst == wantDst {
			if m.skip == nil || !m.skip("router/page-map.tsx", false) || m.skip("pages/x.tsx", false) {
				t.Fatalf("admin mapping has wrong skip rules")
			}
			return
		}
	}
	t.Fatalf("no mapping mirrors system/admin/src -> %s", wantDst)
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}
