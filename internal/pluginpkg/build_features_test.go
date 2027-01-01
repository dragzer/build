package pluginpkg

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	writeFile(t, filepath.Join(root, "server", "contracts", "engine.json"), `{
  "engineVersion": "1.0.0",
  "defaultEngineRange": ">=1.0.0 <2.0.0",
  "manifestSchemaVersion": 1,
  "allowedImportPrefixes": [
    "dragz-admin/server/internal/plugin",
    "dragz-admin/server/internal/app",
    "dragz-admin/server/platform/eventbus"
  ]
}`)
	writeFile(t, filepath.Join(root, "server", "contracts", "plugin-manifest.schema.json"), `{
  "properties": {"manifestSchemaVersion": {"maximum": 1, "default": 1}}
}`)
	writeFile(t, filepath.Join(root, "server", "plugins", "all", "all.go"), `package all

import (
	"dragz-admin/server/plugins/system"
)

func All() []any {
	return []any{
		system.Plugin{},
		// scaffold:insert
	}
}
`)
	writeFile(t, filepath.Join(root, "server", "go.mod"), "module dragz-admin/server\n\ngo 1.26.0\n")
	writeFile(t, filepath.Join(root, "admin", "src", "pages", ".keep"), "")
	writeFile(t, filepath.Join(root, "admin", "src", "router", "page-map.tsx"), `export const pageMap = {
  '/profile/index': named(() => import('@/pages/profile'), 'ProfilePage'),
};
`)
	writeFile(t, filepath.Join(root, "admin", "src", "router", "page-map.test.tsx"), `const backendComponents = [
  '/profile/index',
]
`)
	writeFile(t, filepath.Join(root, "admin", "src", "plugins", "registry.tsx"), `// scaffold:imports
export const pluginUI = [
  // scaffold:insert
];
`)
	writeFile(t, filepath.Join(root, "admin", "src", "locales", "en.json"), `{
  "pages": {
    "dashboard": {
      "title": "Dashboard"
    }
  }
}
`)
	writeFile(t, filepath.Join(root, "admin", "src", "locales", "zh.json"), `{
  "pages": {
    "dashboard": {
      "title": "仪表盘"
    }
  }
}
`)
	writeFile(t, filepath.Join(root, "admin", "package.json"), `{
  "name": "admin",
  "dependencies": {}
}
`)
	writeFile(t, filepath.Join(root, "server", "internal", "pkg", "i18n", "locale", "en.json"), `{
  "plugin.system.name": "System Core",
  "plugin.system.desc": "Core platform"
}
`)
	writeFile(t, filepath.Join(root, "server", "internal", "pkg", "i18n", "locale", "zh.json"), `{
  "plugin.system.name": "系统核心",
  "plugin.system.desc": "平台核心"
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
  "nameEn": "Demo",
  "description": "Demo plugin",
  "descriptionEn": "Demo plugin",
  "version": "0.1.0",
  "dependsOn": ["system"],
  "engineRange": ">=1.0.0 <2.0.0",
  "components": ["/`+id+`/index"]
}`)
	writeFile(t, filepath.Join(dir, "server", "plugin.go"), `package `+id+`

import (
	"net/http"

	"dragz-admin/server/internal/app"
	"dragz-admin/server/internal/plugin"
)

type Plugin struct{}

func (Plugin) Meta() plugin.Meta { return plugin.Meta{ID: "`+id+`", Version: "0.1.0"} }
func (Plugin) Routes() []plugin.Route { return nil }
func (Plugin) TestHelper(*app.Context) http.HandlerFunc { return nil }
`)
	writeFile(t, filepath.Join(dir, "server", "plugin_test.go"), `package `+id+`
`)
	writeFile(t, filepath.Join(dir, "admin", "pages", id, "index.tsx"), `export function DemoPage() { return null; }
`)
	writeFile(t, filepath.Join(dir, "admin", "shared", "api.ts"), `export const api = {};
`)
	writeFile(t, filepath.Join(dir, "admin", "locales", "en.json"), `{
  "pages": {
    "`+id+`": { "title": "Demo" }
  }
}
`)
	writeFile(t, filepath.Join(dir, "admin", "page-map.json"), `[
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
		"server/plugins/demo/plugin.go",
		"server/plugins/demo/plugin_test.go",
		"server/plugins/demo/manifest.json",
		"admin/src/pages/demo/index.tsx",
		"admin/src/plugins/demo/shared/api.ts",
	} {
		if _, err := os.Stat(filepath.Join(system, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected %s: %v", rel, err)
		}
	}
	allGo, _ := os.ReadFile(filepath.Join(system, "server", "plugins", "all", "all.go"))
	if !strings.Contains(string(allGo), "demo.Plugin{}") {
		t.Fatalf("plugins/all not patched:\n%s", allGo)
	}
	pageMap, _ := os.ReadFile(filepath.Join(system, "admin", "src", "router", "page-map.tsx"))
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
		if f == "admin/src/plugins/demo/shared/api.ts" {
			foundShared = true
		}
	}
	if !foundShared {
		t.Fatalf("staging manifest missing shared file: %v", sm.Plugins[0].Files)
	}
	// Manifest name/description (zh + en) are written into the host backend
	// locale packs so the plugin center localizes its metadata.
	for _, tc := range []struct{ file, name, desc string }{
		{"zh.json", "Demo", "Demo plugin"},
		{"en.json", "Demo", "Demo plugin"},
	} {
		raw, err := os.ReadFile(filepath.Join(system, "server", "internal", "pkg", "i18n", "locale", tc.file))
		if err != nil {
			t.Fatalf("read %s: %v", tc.file, err)
		}
		var flat map[string]string
		if err := json.Unmarshal(raw, &flat); err != nil {
			t.Fatalf("parse %s: %v\n%s", tc.file, err, raw)
		}
		if flat["plugin.demo.name"] != tc.name || flat["plugin.demo.desc"] != tc.desc {
			t.Fatalf("%s plugin.demo entries = %q / %q, want %q / %q", tc.file, flat["plugin.demo.name"], flat["plugin.demo.desc"], tc.name, tc.desc)
		}
	}
}

func TestAssembleWithoutTestsDropsGoTests(t *testing.T) {
	system := makeSystemTree(t)
	plugin := makePluginDir(t, "demo")
	host, _ := ResolveHostPaths(system)
	if _, err := Assemble(AssembleOptions{Host: host, Dir: plugin, Force: true}); err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if _, err := os.Stat(filepath.Join(system, "server", "plugins", "demo", "plugin_test.go")); !os.IsNotExist(err) {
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
	writeFile(t, filepath.Join(plugin, "server", "go.mod"), "module demo\n")
	if _, err := ValidatePluginDir(plugin, system); err == nil || !strings.Contains(err.Error(), "go.mod") {
		t.Fatalf("want forbidden go.mod error, got %v", err)
	}
	_ = os.Remove(filepath.Join(plugin, "server", "go.mod"))

	// Undeclared third-party import.
	writeFile(t, filepath.Join(plugin, "server", "extra.go"), `package demo

import "github.com/acme/lib"
`)
	if _, err := ValidatePluginDir(plugin, system); err == nil || !strings.Contains(err.Error(), "github.com/acme/lib") {
		t.Fatalf("want undeclared import error, got %v", err)
	}
	_ = os.Remove(filepath.Join(plugin, "server", "extra.go"))

	// Meta.Version mismatch.
	writeFile(t, filepath.Join(plugin, "server", "plugin.go"), strings.ReplaceAll(`package demo

import "dragz-admin/server/internal/plugin"

type Plugin struct{}

func (Plugin) Meta() plugin.Meta { return plugin.Meta{ID: "demo", Version: "9.9.9"} }
`, "9.9.9", "9.9.9"))
	if _, err := ValidatePluginDir(plugin, system); err == nil || !strings.Contains(err.Error(), "Meta.Version") {
		t.Fatalf("want version mismatch error, got %v", err)
	}

	// Missing frontend page.
	plugin2 := makePluginDir(t, "demo2")
	_ = os.RemoveAll(filepath.Join(plugin2, "admin", "pages", "demo2"))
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
		"manifest.json", "server/plugin.go", "server/migrations/001_init.sql",
		"admin/pages/demo/index.tsx", "admin/locales/en.json", "admin/locales/zh.json",
		"admin/page-map.json",
	} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing %s: %v", rel, err)
		}
	}
	manifest, err := LoadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("scaffolded manifest: %v", err)
	}
	if manifest.NameEN == "" || manifest.Description == "" || manifest.DescriptionEN == "" {
		t.Fatalf("scaffolded manifest missing bilingual metadata: %+v", manifest)
	}
	// Second run into a non-empty dir fails.
	if _, err := NewPlugin(NewPluginOptions{ID: "demo", Dir: dir}); err == nil {
		t.Fatalf("want error for non-empty dir")
	}
}

func TestUpsertFlatLocaleStringReplacesExistingKey(t *testing.T) {
	in := "{\n  \"plugin.demo.name\": \"旧名称\",\n  \"plugin.demo.desc\": \"旧说明\",\n  \"other\": \"x\"\n}\n"
	out, err := upsertFlatLocaleString(in, "plugin.demo.name", "New \"Name\"")
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	want := "{\n  \"plugin.demo.name\": \"New \\\"Name\\\"\",\n  \"plugin.demo.desc\": \"旧说明\",\n  \"other\": \"x\"\n}\n"
	if out != want {
		t.Fatalf("upsert =\n%s\nwant\n%s", out, want)
	}
	var flat map[string]string
	if err := json.Unmarshal([]byte(out), &flat); err != nil {
		t.Fatalf("result is not valid JSON: %v", err)
	}
	if flat["plugin.demo.name"] != `New "Name"` {
		t.Fatalf("value = %q", flat["plugin.demo.name"])
	}
}

func TestCreateStagingWorkingTreeCopy(t *testing.T) {
	system := makeSystemTree(t)
	writeFile(t, filepath.Join(system, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(system, "admin", "node_modules", "x", "index.js"), "junk")
	dst := filepath.Join(t.TempDir(), "staging")
	if err := CreateStaging(StagingOptions{SystemDir: system, Dest: dst}); err != nil {
		t.Fatalf("CreateStaging: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "server", "contracts", "engine.json")); err != nil {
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
	if _, err := os.Stat(filepath.Join(dst, "admin", "node_modules")); !os.IsNotExist(err) {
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
	writeFile(t, filepath.Join(ws, "server", "go.mod"), "module x\n")
	writeFile(t, filepath.Join(ws, "server", "go.sum"), "")
	writeFile(t, filepath.Join(ws, "admin", "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
	lock.Deps.GoModSHA256, _ = FileSHA256(filepath.Join(ws, "server", "go.mod"))
	lock.Deps.GoSumSHA256, _ = FileSHA256(filepath.Join(ws, "server", "go.sum"))
	lock.Deps.PnpmLockSHA256, _ = FileSHA256(filepath.Join(ws, "admin", "pnpm-lock.yaml"))
	if err := VerifyWorkspaceDeps(ws, lock); err != nil {
		t.Fatalf("matching deps rejected: %v", err)
	}
	writeFile(t, filepath.Join(ws, "server", "go.mod"), "module changed\n")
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

func TestNewPluginDevWorkspaceFiles(t *testing.T) {
	parent := t.TempDir()
	// Sibling checkout with manifest (like dragzer/notice).
	writeFile(t, filepath.Join(parent, "notice", "manifest.json"), `{"id":"notice","version":"0.1.0"}`)
	// Sibling checkout without manifest (like dragzer/system core).
	if err := os.MkdirAll(filepath.Join(parent, "system"), 0o755); err != nil {
		t.Fatal(err)
	}
	created, err := NewPlugin(NewPluginOptions{
		ID: "demo", Dir: filepath.Join(parent, "demo"),
		WithFrontend: true, WithMigration: true,
		WithPlugins: []string{"notice"},
	})
	if err != nil {
		t.Fatalf("NewPlugin: %v", err)
	}
	if filepath.Dir(created) != parent {
		t.Fatalf("unexpected repo dir %s", created)
	}

	gitignore, err := os.ReadFile(filepath.Join(created, ".gitignore"))
	if err != nil || !strings.Contains(string(gitignore), ".dragz-work/") {
		t.Fatalf(".gitignore must ignore .dragz-work/: %v %q", err, gitignore)
	}

	data, err := os.ReadFile(filepath.Join(created, ".dragz-work", "dev-plugins.json"))
	if err != nil {
		t.Fatalf("dev-plugins.json: %v", err)
	}
	var doc struct {
		Version int `json:"version"`
		Plugins []struct {
			ID       string `json:"id"`
			Path     string `json:"path"`
			Resolved bool   `json:"resolved"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse dev-plugins.json: %v", err)
	}
	if doc.Version != 1 || len(doc.Plugins) != 2 {
		t.Fatalf("unexpected doc: %s", data)
	}
	byID := map[string]struct {
		Path     string `json:"path"`
		Resolved bool   `json:"resolved"`
	}{}
	for _, p := range doc.Plugins {
		byID[p.ID] = struct {
			Path     string `json:"path"`
			Resolved bool   `json:"resolved"`
		}{p.Path, p.Resolved}
	}
	if e := byID["notice"]; !e.Resolved || e.Path != "../notice" {
		t.Fatalf("notice entry: %+v", e)
	}
	if e := byID["system"]; e.Path != "../system" || !e.Resolved {
		t.Fatalf("system entry: %+v", e)
	}
}

func TestNewPluginCopiesSelectedPluginsToSibling(t *testing.T) {
	parent := t.TempDir()
	srcRoot := t.TempDir()
	noticeSrc := filepath.Join(srcRoot, "notice")
	writeFile(t, filepath.Join(noticeSrc, "manifest.json"), `{"manifestSchemaVersion":1,"id":"notice","name":"Notice","nameEn":"Notice","version":"0.1.0","engineRange":">=1.0.0 <2.0.0","components":["/notice/index"]}`)
	writeFile(t, filepath.Join(noticeSrc, "server", "plugin.go"), "package notice\n")
	writeFile(t, filepath.Join(noticeSrc, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(noticeSrc, ".dragz-work", "dev-plugins.json"), `{"version":1,"plugins":[]}`)

	created, err := NewPlugin(NewPluginOptions{
		ID: "demo", Dir: filepath.Join(parent, "demo"),
		WithPlugins:   []string{"notice"},
		PluginSources: []string{srcRoot},
	})
	if err != nil {
		t.Fatalf("NewPlugin: %v", err)
	}
	sibling := filepath.Join(parent, "notice")
	for _, rel := range []string{"manifest.json", filepath.Join("server", "plugin.go")} {
		if _, err := os.Stat(filepath.Join(sibling, rel)); err != nil {
			t.Fatalf("copied sibling missing %s: %v", rel, err)
		}
	}
	for _, rel := range []string{".git", ".dragz-work"} {
		if _, err := os.Stat(filepath.Join(sibling, rel)); !os.IsNotExist(err) {
			t.Fatalf("copied sibling must exclude %s", rel)
		}
	}
	data, err := os.ReadFile(filepath.Join(created, ".dragz-work", "dev-plugins.json"))
	if err != nil || !strings.Contains(string(data), `"path": "../notice"`) {
		t.Fatalf("dev-plugins.json should point to sibling copy: %v %s", err, data)
	}
	// Existing sibling checkout is never overwritten.
	writeFile(t, filepath.Join(sibling, "marker.txt"), "keep\n")
	if _, err := NewPlugin(NewPluginOptions{
		ID: "other", Dir: filepath.Join(parent, "other"),
		WithPlugins: []string{"notice=" + noticeSrc},
	}); err != nil {
		t.Fatalf("NewPlugin(other): %v", err)
	}
	if _, err := os.Stat(filepath.Join(sibling, "marker.txt")); err != nil {
		t.Fatalf("existing sibling checkout was overwritten: %v", err)
	}
}

func pluginSourceZip(t *testing.T, id, marker string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		id + "-abc123/manifest.json":    `{"manifestSchemaVersion":1,"id":"` + id + `","name":"Notice","nameEn":"Notice","version":"0.1.0","engineRange":">=1.0.0 <2.0.0","components":["/` + id + `/index"]}`,
		id + "-abc123/server/plugin.go": marker,
	}
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestNewPluginSourcesFileAndURL(t *testing.T) {
	// 1. file:// URI source.
	parent := t.TempDir()
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "manifest.json"), `{"id":"notice"}`)
	writeFile(t, filepath.Join(src, "server", "plugin.go"), "package notice\n")
	uri := "file://" + filepath.ToSlash(absDir(src))
	if runtime.GOOS == "windows" {
		uri = "file:///" + filepath.ToSlash(absDir(src))
	}
	created, err := NewPlugin(NewPluginOptions{
		ID: "demo", Dir: filepath.Join(parent, "demo"),
		WithPlugins: []string{"notice=" + uri},
	})
	if err != nil {
		t.Fatalf("file:// source: %v", err)
	}
	if _, err := os.Stat(filepath.Join(parent, "notice", "server", "plugin.go")); err != nil {
		t.Fatalf("file:// copy missing: %v", err)
	}
	if !strings.Contains(string(mustRead(t, filepath.Join(created, ".dragz-work", "dev-plugins.json"))), `"path": "../notice"`) {
		t.Fatal("file:// source not recorded as sibling")
	}

	// 2. .zip URL source.
	zipBytes := pluginSourceZip(t, "notice", "package notice // zip")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/notice.zip" {
			_, _ = w.Write(zipBytes)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	parent2 := t.TempDir()
	if _, err := NewPlugin(NewPluginOptions{
		ID: "demo2", Dir: filepath.Join(parent2, "demo2"),
		WithPlugins: []string{"notice=" + srv.URL + "/notice.zip"},
	}); err != nil {
		t.Fatalf("zip URL source: %v", err)
	}
	if got := string(mustRead(t, filepath.Join(parent2, "notice", "server", "plugin.go"))); !strings.Contains(got, "zip") {
		t.Fatalf("zip URL copy mismatch: %q", got)
	}

	// 3. Git repository URL pinned via release.lock.json.
	sha := "1111111111111111111111111111111111111111"
	serveRepoMap(t, map[string][]byte{
		"/dragzer/notice/archive/" + sha + ".zip": pluginSourceZip(t, "notice", "package notice // git"),
	})
	parent3 := t.TempDir()
	writeFile(t, filepath.Join(parent3, "release.lock.json"), `{"lockVersion":1,"edition":"full","system":{"repo":"dragzer/system","ref":"2222222222222222222222222222222222222222"},"plugins":[{"id":"notice","repo":"dragzer/notice","ref":"`+sha+`"}]}`)
	if _, err := NewPlugin(NewPluginOptions{
		ID: "demo3", Dir: filepath.Join(parent3, "demo3"),
		WithPlugins: []string{"notice=https://github.com/dragzer/notice"},
	}); err != nil {
		t.Fatalf("git URL source: %v", err)
	}
	if got := string(mustRead(t, filepath.Join(parent3, "notice", "server", "plugin.go"))); !strings.Contains(got, "git") {
		t.Fatalf("git URL copy mismatch: %q", got)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDoctorVerifiesSystemCheckout(t *testing.T) {
	system := makeSystemTree(t)
	lockPath := filepath.Join(t.TempDir(), "release.lock.json")

	// Non-git system dir: warning only, not an error.
	lock := LockFile{LockVersion: 1, Edition: "full",
		System: LockedRepo{Repo: "dragzer/system", Ref: "0123456789abcdef0123456789abcdef01234567"}}
	_ = WriteLock(lockPath, lock)
	rep := Doctor(DoctorOptions{SystemDir: system, LockPath: lockPath})
	if !rep.OK() {
		t.Fatalf("non-git system must warn, not error: %v", rep.Errors)
	}
	if len(rep.Warnings) == 0 {
		t.Fatalf("expected a warning for non-git system checkout")
	}

	// Real git repo: HEAD equal to lock ref passes clean.
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", system}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	writeFile(t, filepath.Join(system, "marker.txt"), "one\n")
	git("init")
	git("add", ".")
	git("commit", "-m", "init")
	out, err := exec.Command("git", "-C", system, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	head := strings.TrimSpace(string(out))
	lock = LockFile{LockVersion: 1, Edition: "full", System: LockedRepo{Repo: "dragzer/system", Ref: head}}
	_ = WriteLock(lockPath, lock)
	rep = Doctor(DoctorOptions{SystemDir: system, LockPath: lockPath})
	if !rep.OK() || len(rep.Warnings) != 0 {
		t.Fatalf("matching HEAD should be clean: errors=%v warnings=%v", rep.Errors, rep.Warnings)
	}

	// HEAD ahead of lock ref: warning.
	writeFile(t, filepath.Join(system, "marker.txt"), "two\n")
	git("add", ".")
	git("commit", "-m", "second")
	rep = Doctor(DoctorOptions{SystemDir: system, LockPath: lockPath})
	if !rep.OK() || len(rep.Warnings) == 0 {
		t.Fatalf("ahead HEAD should warn: errors=%v warnings=%v", rep.Errors, rep.Warnings)
	}

	// Diverged HEAD (orphan commit, lock ref not an ancestor): error.
	git("checkout", "--orphan", "side")
	git("rm", "-rf", ".", "--quiet")
	writeFile(t, filepath.Join(system, "marker.txt"), "side\n")
	git("add", ".")
	git("commit", "-m", "side")
	rep = Doctor(DoctorOptions{SystemDir: system, LockPath: lockPath})
	if rep.OK() {
		t.Fatalf("diverged HEAD should error: warnings=%v", rep.Warnings)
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
	writeFile(t, filepath.Join(ws, "server", "go.mod"), "module x\n")
	writeFile(t, filepath.Join(ws, "admin", "package.json"), "{}\n")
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
		t.Fatalf("expected error for workspace without server/go.mod")
	}
}

func TestLoadEditionSetAndSelector(t *testing.T) {
	setPath := filepath.Join(t.TempDir(), "editions.yaml")
	writeFile(t, setPath, `editions:
  core:
    system: { repo: dragzer/system, ref: main }
    plugins: []
  full:
    system: { repo: dragzer/system, ref: main }
    plugins:
      - id: notice
        repo: dragzer/notice
        ref: main
`)
	set, err := LoadEditionSet(setPath)
	if err != nil {
		t.Fatalf("LoadEditionSet: %v", err)
	}
	if len(set) != 2 || set["core"].Edition != "core" || set["full"].Edition != "full" {
		t.Fatalf("unexpected edition set: %+v", set)
	}
	e, err := LoadEditionSelector(setPath, "full")
	if err != nil {
		t.Fatalf("LoadEditionSelector(full): %v", err)
	}
	if e.Edition != "full" || len(e.Plugins) != 1 || e.Plugins[0].ID != "notice" {
		t.Fatalf("unexpected full edition: %+v", e)
	}
	if _, err := LoadEditionSelector(setPath, "unknown"); err == nil || !strings.Contains(err.Error(), "available: core, full") {
		t.Fatalf("expected unknown edition error with available list, got %v", err)
	}
	legacy := filepath.Join(t.TempDir(), "standard.yaml")
	writeFile(t, legacy, `edition: standard
system:
  repo: dragzer/system
  ref: main
plugins: []
`)
	e, err = LoadEditionSelector(setPath, legacy)
	if err != nil || e.Edition != "standard" {
		t.Fatalf("legacy path selector: %+v, %v", e, err)
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	writeFile(t, bad, `editions:
  full:
    edition: standard
    system: { repo: dragzer/system, ref: main }
`)
	if _, err := LoadEditionSet(bad); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("expected key/edition mismatch error, got %v", err)
	}
}
