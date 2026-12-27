package pluginpkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func makeSystemTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "backend", "contracts", "engine.json"), `{
  "engineVersion": "1.0.0",
  "defaultEngineRange": ">=1.0.0 <2.0.0",
  "manifestSchemaVersion": 1,
  "allowedImportPrefixes": [
    "dragz-admin/backend/internal/plugin",
    "dragz-admin/backend/internal/app",
    "dragz-admin/backend/platform/eventbus"
  ]
}`)
	writeFile(t, filepath.Join(root, "backend", "contracts", "plugin-manifest.schema.json"), `{
  "properties": {"manifestSchemaVersion": {"maximum": 1, "default": 1}}
}`)
	writeFile(t, filepath.Join(root, "backend", "plugins", "all", "all.go"), `package all

import (
	"dragz-admin/backend/plugins/system"
)

func All() []any {
	return []any{
		system.Plugin{},
		// scaffold:insert
	}
}
`)
	writeFile(t, filepath.Join(root, "backend", "go.mod"), "module dragz-admin/backend\n\ngo 1.26.0\n")
	writeFile(t, filepath.Join(root, "frontend", "admin", "src", "pages", ".keep"), "")
	writeFile(t, filepath.Join(root, "frontend", "admin", "src", "router", "page-map.tsx"), `export const pageMap = {
  '/profile/index': named(() => import('@/pages/profile'), 'ProfilePage'),
};
`)
	writeFile(t, filepath.Join(root, "frontend", "admin", "src", "router", "page-map.test.tsx"), `const backendComponents = [
  '/profile/index',
]
`)
	writeFile(t, filepath.Join(root, "frontend", "admin", "src", "plugins", "registry.tsx"), `// scaffold:imports
export const pluginUI = [
  // scaffold:insert
];
`)
	writeFile(t, filepath.Join(root, "frontend", "admin", "src", "locales", "en.json"), `{
  "pages": {
    "dashboard": {
      "title": "Dashboard"
    }
  }
}
`)
	writeFile(t, filepath.Join(root, "frontend", "admin", "src", "locales", "zh.json"), `{
  "pages": {
    "dashboard": {
      "title": "仪表盘"
    }
  }
}
`)
	writeFile(t, filepath.Join(root, "frontend", "admin", "package.json"), `{
  "name": "admin",
  "dependencies": {}
}
`)
	return root
}

func makePluginDir(t *testing.T, id string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "manifest.json"), `{
  "manifestSchemaVersion": 1,
  "id": "`+id+`",
  "name": "Demo",
  "version": "0.1.0",
  "dependsOn": ["system"],
  "engineRange": ">=1.0.0 <2.0.0",
  "components": ["/`+id+`/index"]
}`)
	writeFile(t, filepath.Join(dir, "backend", "plugin.go"), `package `+id+`

import (
	"net/http"

	"dragz-admin/backend/internal/app"
	"dragz-admin/backend/internal/plugin"
)

type Plugin struct{}

func (Plugin) Meta() plugin.Meta { return plugin.Meta{ID: "`+id+`", Version: "0.1.0"} }
func (Plugin) Routes() []plugin.Route { return nil }
func (Plugin) TestHelper(*app.Context) http.HandlerFunc { return nil }
`)
	writeFile(t, filepath.Join(dir, "backend", "plugin_test.go"), `package `+id+`
`)
	writeFile(t, filepath.Join(dir, "frontend", "pages", id, "index.tsx"), `export function DemoPage() { return null; }
`)
	writeFile(t, filepath.Join(dir, "frontend", "shared", "api.ts"), `export const api = {};
`)
	writeFile(t, filepath.Join(dir, "frontend", "locales", "en.json"), `{
  "pages": {
    "`+id+`": { "title": "Demo" }
  }
}
`)
	writeFile(t, filepath.Join(dir, "frontend", "page-map.json"), `[
  { "component": "/`+id+`/index", "module": "`+id+`", "export": "DemoPage" }
]
`)
	return dir
}

func TestAssembleFromLocalDirWithSharedAndTests(t *testing.T) {
	system := makeSystemTree(t)
	plugin := makePluginDir(t, "demo")
	host, err := ResolveHostPaths(system)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Assemble(AssembleOptions{
		Host:         host,
		Dir:          plugin,
		Force:        true,
		IncludeTests: true,
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if res.Manifest.ID != "demo" || res.Source != "dir:"+plugin {
		t.Fatalf("unexpected result: %+v", res)
	}
	// Backend tests kept with -include-tests, shared copied, page patched.
	for _, rel := range []string{
		"backend/plugins/demo/plugin.go",
		"backend/plugins/demo/plugin_test.go",
		"backend/plugins/demo/manifest.json",
		"frontend/admin/src/pages/demo/index.tsx",
		"frontend/admin/src/plugins/demo/shared/api.ts",
	} {
		if _, err := os.Stat(filepath.Join(system, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected %s: %v", rel, err)
		}
	}
	allGo, _ := os.ReadFile(filepath.Join(system, "backend", "plugins", "all", "all.go"))
	if !strings.Contains(string(allGo), "demo.Plugin{}") {
		t.Fatalf("plugins/all not patched:\n%s", allGo)
	}
	pageMap, _ := os.ReadFile(filepath.Join(system, "frontend", "admin", "src", "router", "page-map.tsx"))
	if !strings.Contains(string(pageMap), "'/demo/index'") {
		t.Fatalf("page-map not patched:\n%s", pageMap)
	}
	// Staging manifest records the files.
	raw, err := os.ReadFile(filepath.Join(system, StagingManifestFile))
	if err != nil {
		t.Fatalf("staging manifest: %v", err)
	}
	var sm StagingManifest
	if err := json.Unmarshal(raw, &sm); err != nil {
		t.Fatal(err)
	}
	if len(sm.Plugins) != 1 || sm.Plugins[0].ID != "demo" {
		t.Fatalf("staging manifest = %+v", sm)
	}
	foundShared := false
	for _, f := range sm.Plugins[0].Files {
		if f == "frontend/admin/src/plugins/demo/shared/api.ts" {
			foundShared = true
		}
	}
	if !foundShared {
		t.Fatalf("staging manifest missing shared file: %v", sm.Plugins[0].Files)
	}
}

func TestAssembleWithoutTestsDropsGoTests(t *testing.T) {
	system := makeSystemTree(t)
	plugin := makePluginDir(t, "demo")
	host, _ := ResolveHostPaths(system)
	if _, err := Assemble(AssembleOptions{Host: host, Dir: plugin, Force: true}); err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if _, err := os.Stat(filepath.Join(system, "backend", "plugins", "demo", "plugin_test.go")); !os.IsNotExist(err) {
		t.Fatalf("plugin_test.go should be dropped without -include-tests")
	}
}

func TestValidatePluginDir(t *testing.T) {
	system := makeSystemTree(t)
	plugin := makePluginDir(t, "demo")
	if _, err := ValidatePluginDir(plugin, system); err != nil {
		t.Fatalf("valid plugin rejected: %v", err)
	}

	// Forbidden go.mod inside backend.
	writeFile(t, filepath.Join(plugin, "backend", "go.mod"), "module demo\n")
	if _, err := ValidatePluginDir(plugin, system); err == nil || !strings.Contains(err.Error(), "go.mod") {
		t.Fatalf("want forbidden go.mod error, got %v", err)
	}
	_ = os.Remove(filepath.Join(plugin, "backend", "go.mod"))

	// Undeclared third-party import.
	writeFile(t, filepath.Join(plugin, "backend", "extra.go"), `package demo

import "github.com/acme/lib"
`)
	if _, err := ValidatePluginDir(plugin, system); err == nil || !strings.Contains(err.Error(), "github.com/acme/lib") {
		t.Fatalf("want undeclared import error, got %v", err)
	}
	_ = os.Remove(filepath.Join(plugin, "backend", "extra.go"))

	// Meta.Version mismatch.
	writeFile(t, filepath.Join(plugin, "backend", "plugin.go"), strings.ReplaceAll(`package demo

import "dragz-admin/backend/internal/plugin"

type Plugin struct{}

func (Plugin) Meta() plugin.Meta { return plugin.Meta{ID: "demo", Version: "9.9.9"} }
`, "9.9.9", "9.9.9"))
	if _, err := ValidatePluginDir(plugin, system); err == nil || !strings.Contains(err.Error(), "Meta.Version") {
		t.Fatalf("want version mismatch error, got %v", err)
	}

	// Missing frontend page.
	plugin2 := makePluginDir(t, "demo2")
	_ = os.RemoveAll(filepath.Join(plugin2, "frontend", "pages", "demo2"))
	if _, err := ValidatePluginDir(plugin2, system); err == nil || !strings.Contains(err.Error(), "missing page") {
		t.Fatalf("want missing page error, got %v", err)
	}

	// Engine range incompatible with target system.
	plugin3 := makePluginDir(t, "demo3")
	raw, _ := os.ReadFile(filepath.Join(plugin3, "manifest.json"))
	raw = []byte(strings.Replace(string(raw), ">=1.0.0 <2.0.0", ">=2.0.0", 1))
	_ = os.WriteFile(filepath.Join(plugin3, "manifest.json"), raw, 0o644)
	if _, err := ValidatePluginDir(plugin3, system); err == nil || !strings.Contains(err.Error(), "does not satisfy") {
		t.Fatalf("want engine range error, got %v", err)
	}
}

func TestPackFromPluginDir(t *testing.T) {
	plugin := makePluginDir(t, "demo")
	out := filepath.Join(t.TempDir(), "plugin-demo-v0.1.0.zip")
	path, err := Pack(PackOptions{PluginDir: plugin, OutputZip: out})
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}
	if path != out {
		t.Fatalf("path = %s, want %s", path, out)
	}
	if info, err := os.Stat(out); err != nil || info.Size() == 0 {
		t.Fatalf("zip not created: %v", err)
	}
}

func TestNewPluginIndependentLayout(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	created, err := NewPlugin(NewPluginOptions{ID: "demo", Name: "演示", Dir: dir, WithFrontend: true, WithMigration: true})
	if err != nil {
		t.Fatalf("NewPlugin: %v", err)
	}
	if created != dir {
		t.Fatalf("created = %s", created)
	}
	system := makeSystemTree(t)
	if _, err := ValidatePluginDir(dir, system); err != nil {
		t.Fatalf("scaffolded plugin failed validate: %v", err)
	}
	for _, rel := range []string{
		"manifest.json", "backend/plugin.go", "backend/migrations/001_init.sql",
		"frontend/pages/demo/index.tsx", "frontend/locales/en.json", "frontend/locales/zh.json",
		"frontend/page-map.json",
	} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing %s: %v", rel, err)
		}
	}
	// Second run into a non-empty dir fails.
	if _, err := NewPlugin(NewPluginOptions{ID: "demo", Dir: dir}); err == nil {
		t.Fatalf("want error for non-empty dir")
	}
}

func TestCreateStagingWorkingTreeCopy(t *testing.T) {
	system := makeSystemTree(t)
	writeFile(t, filepath.Join(system, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(system, "frontend", "admin", "node_modules", "x", "index.js"), "junk")
	dst := filepath.Join(t.TempDir(), "staging")
	if err := CreateStaging(StagingOptions{SystemDir: system, Dest: dst}); err != nil {
		t.Fatalf("CreateStaging: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "backend", "contracts", "engine.json")); err != nil {
		t.Fatalf("staging missing contract: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dst, StagingManifestFile))
	if err != nil {
		t.Fatalf("staging manifest: %v", err)
	}
	var sm StagingManifest
	if err := json.Unmarshal(raw, &sm); err != nil {
		t.Fatalf("parse staging manifest: %v", err)
	}
	if sm.SchemaVersion != 1 || len(sm.Plugins) != 0 {
		t.Fatalf("empty staging manifest = %+v", sm)
	}
	if _, err := os.Stat(filepath.Join(dst, ".git")); !os.IsNotExist(err) {
		t.Fatalf(".git should be excluded")
	}
	if _, err := os.Stat(filepath.Join(dst, "frontend", "admin", "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("node_modules should be excluded")
	}
	if err := CreateStaging(StagingOptions{SystemDir: system, Dest: dst}); err == nil {
		t.Fatalf("non-empty dest should fail without Force")
	}
	if err := CreateStaging(StagingOptions{SystemDir: system, Dest: dst, Force: true}); err != nil {
		t.Fatalf("Force recreate: %v", err)
	}
}

func TestLockFileValidationAndWorkspaceDeps(t *testing.T) {
	lock := LockFile{
		LockVersion: 1,
		Edition:     "full",
		System:      LockedRepo{Repo: "dragzer/system", Ref: "0123456789abcdef0123456789abcdef01234567"},
		Plugins: []LockedPlugin{{
			ID: "notice", Repo: "dragzer/notice",
			Ref:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Version: "0.1.0", ManifestSHA256: "deadbeef",
		}},
	}
	if err := ValidateLockRefs(lock); err != nil {
		t.Fatalf("valid lock refs rejected: %v", err)
	}
	edition := Edition{Edition: "full", Plugins: []EditionPlugin{{ID: "notice", Repo: "dragzer/notice", Ref: "main"}}}
	if err := VerifyLockMatchesEdition(lock, edition); err != nil {
		t.Fatalf("edition match failed: %v", err)
	}
	edition.Plugins = append(edition.Plugins, EditionPlugin{ID: "member", Repo: "dragzer/member", Ref: "main"})
	if err := VerifyLockMatchesEdition(lock, edition); err == nil {
		t.Fatalf("edition mismatch not detected")
	}
	bad := lock
	bad.Plugins = append([]LockedPlugin(nil), lock.Plugins...)
	bad.Plugins[0].Ref = "main"
	if err := ValidateLockRefs(bad); err == nil {
		t.Fatalf("branch ref in lock not rejected")
	}

	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "backend", "go.mod"), "module x\n")
	writeFile(t, filepath.Join(ws, "backend", "go.sum"), "")
	writeFile(t, filepath.Join(ws, "frontend", "admin", "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
	lock.Deps.GoModSHA256, _ = FileSHA256(filepath.Join(ws, "backend", "go.mod"))
	lock.Deps.GoSumSHA256, _ = FileSHA256(filepath.Join(ws, "backend", "go.sum"))
	lock.Deps.PnpmLockSHA256, _ = FileSHA256(filepath.Join(ws, "frontend", "admin", "pnpm-lock.yaml"))
	if err := VerifyWorkspaceDeps(ws, lock); err != nil {
		t.Fatalf("matching deps rejected: %v", err)
	}
	writeFile(t, filepath.Join(ws, "backend", "go.mod"), "module changed\n")
	if err := VerifyWorkspaceDeps(ws, lock); err == nil || !strings.Contains(err.Error(), "go.mod") {
		t.Fatalf("drift not detected: %v", err)
	}
}

func TestBuildLockPinsRefsAndHashes(t *testing.T) {
	// System tree with a fake plugin repo assembled from a local dir.
	system := makeSystemTree(t)
	// Add a minimal frontend install step; depRunner is faked.
	oldRunner := depRunner
	t.Cleanup(func() { depRunner = oldRunner })
	depRunner = func(_ context.Context, dir, bin string, args ...string) (string, error) {
		if bin == "go" {
			return "", nil
		}
		if bin == "pnpm" {
			writeFile(t, filepath.Join(dir, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
			return "", nil
		}
		return "", nil
	}
	oldResolve := resolveRefFunc
	t.Cleanup(func() { resolveRefFunc = oldResolve })
	resolveRefFunc = func(repo, ref string) (string, error) {
		if strings.Contains(repo, "system") {
			return "0123456789abcdef0123456789abcdef01234567", nil
		}
		return "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", nil
	}

	pluginDir := makePluginDir(t, "notice")
	// Local system dir is not a git repo, so pass explicit system ref.
	editionPath := filepath.Join(t.TempDir(), "full.yaml")
	writeFile(t, editionPath, `edition: full
system:
  repo: dragzer/system
  ref: main
plugins:
  - id: notice
    repo: dragzer/notice
    ref: main
`)
	lock, err := BuildLock(context.Background(), BuildLockOptions{
		EditionPath: editionPath,
		SystemDir:   system,
		SystemRef:   "0123456789abcdef0123456789abcdef01234567",
		PluginDirs:  map[string]string{"notice": pluginDir},
		PluginRefs:  map[string]string{"notice": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	})
	if err != nil {
		t.Fatalf("BuildLock: %v", err)
	}
	if err := ValidateLockRefs(lock); err != nil {
		t.Fatalf("lock refs not pinned: %v", err)
	}
	if lock.System.Ref != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("system ref = %s", lock.System.Ref)
	}
	if len(lock.Plugins) != 1 || lock.Plugins[0].ID != "notice" || lock.Plugins[0].Ref != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("plugins = %+v", lock.Plugins)
	}
	if lock.Deps.GoModSHA256 == "" || lock.Deps.PnpmLockSHA256 == "" {
		t.Fatalf("deps hashes missing: %+v", lock.Deps)
	}
}

func TestDoctorDetectsProblems(t *testing.T) {
	system := makeSystemTree(t)
	plugin := makePluginDir(t, "notice")
	editionPath := filepath.Join(t.TempDir(), "full.yaml")
	writeFile(t, editionPath, `edition: full
system:
  repo: dragzer/system
  ref: main
plugins:
  - id: notice
    repo: dragzer/notice
    ref: main
`)
	rep := Doctor(DoctorOptions{
		SystemDir:   system,
		EditionPath: editionPath,
		PluginDirs:  map[string]string{"notice": plugin},
	})
	if !rep.OK() {
		t.Fatalf("doctor errors: %v", rep.Errors)
	}
	// A lock missing the plugin is reported.
	lockPath := filepath.Join(t.TempDir(), "release.lock.json")
	lock := LockFile{
		LockVersion: 1, Edition: "full",
		System:  LockedRepo{Repo: "dragzer/system", Ref: "0123456789abcdef0123456789abcdef01234567"},
		Plugins: []LockedPlugin{},
	}
	_ = WriteLock(lockPath, lock)
	rep = Doctor(DoctorOptions{SystemDir: system, EditionPath: editionPath, LockPath: lockPath, PluginDirs: map[string]string{"notice": plugin}})
	if rep.OK() {
		t.Fatalf("doctor should report lock plugin mismatch")
	}
}

func TestSettleDepsNormalisesLockfiles(t *testing.T) {
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "backend", "go.mod"), "module x\n")
	writeFile(t, filepath.Join(ws, "frontend", "admin", "package.json"), "{}\n")
	oldRunner := depRunner
	t.Cleanup(func() { depRunner = oldRunner })
	var calls []string
	depRunner = func(_ context.Context, _ string, bin string, args ...string) (string, error) {
		calls = append(calls, bin+" "+strings.Join(args, " "))
		return "", nil
	}
	if err := SettleDeps(context.Background(), ws); err != nil {
		t.Fatalf("SettleDeps: %v", err)
	}
	if len(calls) != 2 || calls[0] != "go mod tidy" || calls[1] != "pnpm install --lockfile-only" {
		t.Fatalf("calls = %v", calls)
	}
	if err := SettleDeps(context.Background(), t.TempDir()); err == nil {
		t.Fatalf("expected error for workspace without backend/go.mod")
	}
}
