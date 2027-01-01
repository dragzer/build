package pluginpkg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDevGenWritesGeneratedTreeAndOverlay(t *testing.T) {
	system := makeSystemTree(t)
	pluginDir := makePluginDir(t, "demo")
	// A plugin-ui module next to the page registers the UI plugin; a zh locale
	// fragment exercises the merge into the admin locale copy.
	writeFile(t, filepath.Join(pluginDir, "admin", "pages", "demo", "plugin-ui.tsx"), "export default function DemoUI() { return null; }\n")
	writeFile(t, filepath.Join(pluginDir, "admin", "locales", "zh.json"), `{
  "pages": {
    "demo": { "title": "演示" }
  }
}
`)
	gen := filepath.Join(t.TempDir(), "gen")

	res, err := DevGen(DevGenOptions{
		SystemDir: system,
		GenDir:    gen,
		Plugins:   []DevGenPlugin{{ID: "demo", Dir: pluginDir}},
	})
	if err != nil {
		t.Fatalf("DevGen: %v", err)
	}
	if res.UpdatedFiles == 0 || res.OverlayEntries == 0 {
		t.Fatalf("unexpected result: %+v", res)
	}

	read := func(rel string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(gen, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(data)
	}
	if !strings.Contains(read("admin/page-map.tsx"), "'/demo/index': named(() => import('@/pages/demo'), 'DemoPage')") {
		t.Fatalf("page-map not patched: %s", read("admin/page-map.tsx"))
	}
	if !strings.Contains(read("admin/registry.tsx"), "import demoPluginUI from '@/pages/demo/plugin-ui';") {
		t.Fatalf("registry not patched: %s", read("admin/registry.tsx"))
	}
	// Admin locales are no longer merged into the gen tree: the Vite dev
	// plugin re-merges host file and fragments at request time.
	if _, err := os.Stat(filepath.Join(gen, "admin", "locales", "zh.json")); !os.IsNotExist(err) {
		t.Fatalf("gen admin locale copy should not exist: %v", err)
	}
	if !strings.Contains(read("server/plugins/all/all.go"), "demo.Plugin{}") {
		t.Fatalf("all.go not patched: %s", read("server/plugins/all/all.go"))
	}
	if !strings.Contains(read("server/i18n/en.json"), `"plugin.demo.name": "Demo"`) {
		t.Fatalf("plugin meta locale not merged: %s", read("server/i18n/en.json"))
	}
	if _, err := os.Stat(filepath.Join(gen, "server", "plugins", "demo", "manifest.json")); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}

	raw, err := os.ReadFile(res.OverlayPath)
	if err != nil {
		t.Fatal(err)
	}
	var overlay struct {
		Replace map[string]string `json:"Replace"`
	}
	if err := json.Unmarshal(raw, &overlay); err != nil {
		t.Fatal(err)
	}
	slash := func(p string) string { return filepath.ToSlash(p) }
	absSystem, _ := filepath.Abs(system)
	absPlugin, _ := filepath.Abs(pluginDir)
	absGen, _ := filepath.Abs(gen)

	cases := map[string]string{
		filepath.Join(absSystem, "server", "plugins", "demo", "plugin.go"):                 filepath.Join(absPlugin, "server", "plugin.go"),
		filepath.Join(absSystem, "server", "plugins", "demo", "manifest.json"):             filepath.Join(absGen, "server", "plugins", "demo", "manifest.json"),
		filepath.Join(absSystem, "server", "plugins", "all", "all.go"):                     filepath.Join(absGen, "server", "plugins", "all", "all.go"),
		filepath.Join(absSystem, "server", "internal", "pkg", "i18n", "locale", "zh.json"): filepath.Join(absGen, "server", "i18n", "zh.json"),
	}
	for target, wantSource := range cases {
		got, ok := overlay.Replace[slash(target)]
		if !ok {
			t.Fatalf("overlay missing target %s (have %d entries)", target, len(overlay.Replace))
		}
		if got != slash(wantSource) {
			t.Fatalf("overlay %s -> %s, want %s", target, got, wantSource)
		}
	}
	for key := range overlay.Replace {
		if strings.HasSuffix(key, "_test.go") {
			t.Fatalf("test file leaked into overlay: %s", key)
		}
	}

	meta, err := ReadDevGenMeta(gen)
	if err != nil {
		t.Fatal(err)
	}
	if meta.SystemDir != slash(absSystem) && filepath.ToSlash(meta.SystemDir) != slash(absSystem) {
		t.Fatalf("meta systemDir = %q", meta.SystemDir)
	}
	if len(meta.Plugins) != 1 || meta.Plugins[0].ID != "demo" || filepath.Clean(meta.Plugins[0].Dir) != filepath.Clean(absPlugin) {
		t.Fatalf("meta plugins = %+v", meta.Plugins)
	}
}

func TestDevGenSecondRunRewritesNothing(t *testing.T) {
	system := makeSystemTree(t)
	pluginDir := makePluginDir(t, "demo")
	gen := filepath.Join(t.TempDir(), "gen")
	opts := DevGenOptions{
		SystemDir: system,
		GenDir:    gen,
		Plugins:   []DevGenPlugin{{ID: "demo", Dir: pluginDir}},
	}
	if _, err := DevGen(opts); err != nil {
		t.Fatalf("first DevGen: %v", err)
	}
	before, err := os.ReadFile(filepath.Join(gen, "overlay.json"))
	if err != nil {
		t.Fatal(err)
	}
	info1, err := os.Stat(filepath.Join(gen, "overlay.json"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := DevGen(opts)
	if err != nil {
		t.Fatalf("second DevGen: %v", err)
	}
	if res.UpdatedFiles != 0 {
		t.Fatalf("second run updated %d files, want 0", res.UpdatedFiles)
	}
	info2, err := os.Stat(filepath.Join(gen, "overlay.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !info1.ModTime().Equal(info2.ModTime()) {
		t.Fatalf("overlay mtime changed on identical run: %v -> %v", info1.ModTime(), info2.ModTime())
	}
	after, _ := os.ReadFile(filepath.Join(gen, "overlay.json"))
	if string(before) != string(after) {
		t.Fatalf("overlay content changed on identical run")
	}
}

func TestDevGenRejectsPluginDeclaringDependencies(t *testing.T) {
	system := makeSystemTree(t)
	pluginDir := makePluginDir(t, "demo")
	writeFile(t, filepath.Join(pluginDir, "manifest.json"), `{
  "manifestSchemaVersion": 1,
  "id": "demo",
  "name": "Demo",
  "nameEn": "Demo",
  "description": "Demo plugin",
  "descriptionEn": "Demo plugin",
  "version": "0.1.0",
  "dependsOn": ["system"],
  "engineRange": ">=1.0.0 <2.0.0",
  "components": ["/demo/index"],
  "goRequires": ["github.com/example/dep@v1.0.0"]
}`)
	_, err := DevGen(DevGenOptions{
		SystemDir: system,
		GenDir:    filepath.Join(t.TempDir(), "gen"),
		Plugins:   []DevGenPlugin{{ID: "demo", Dir: pluginDir}},
	})
	if err == nil || !strings.Contains(err.Error(), "goRequires") {
		t.Fatalf("expected goRequires rejection, got %v", err)
	}
}

func TestDevGenRejectsPluginIDMismatch(t *testing.T) {
	system := makeSystemTree(t)
	pluginDir := makePluginDir(t, "demo")
	_, err := DevGen(DevGenOptions{
		SystemDir: system,
		GenDir:    filepath.Join(t.TempDir(), "gen"),
		Plugins:   []DevGenPlugin{{ID: "other", Dir: pluginDir}},
	})
	if err == nil || !strings.Contains(err.Error(), `declares id "demo"`) {
		t.Fatalf("expected id mismatch error, got %v", err)
	}
}

func TestDevGenWaitsForActiveLock(t *testing.T) {
	system := makeSystemTree(t)
	pluginDir := makePluginDir(t, "demo")
	gen := filepath.Join(t.TempDir(), "gen")
	lock := filepath.Join(gen, devGenLockDir)
	if err := os.MkdirAll(lock, 0o755); err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = os.RemoveAll(lock)
		close(released)
	}()
	start := time.Now()
	if _, err := DevGen(DevGenOptions{
		SystemDir: system,
		GenDir:    gen,
		Plugins:   []DevGenPlugin{{ID: "demo", Dir: pluginDir}},
	}); err != nil {
		t.Fatalf("DevGen: %v", err)
	}
	<-released
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Fatalf("DevGen finished in %v; expected it to wait for the active lock", elapsed)
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatalf("lock directory not released: %v", err)
	}
	if _, err := os.Stat(filepath.Join(gen, ".tmp")); !os.IsNotExist(err) {
		t.Fatalf("publish temp directory not cleaned: %v", err)
	}
}

func TestDevGenRecoversStaleLock(t *testing.T) {
	system := makeSystemTree(t)
	pluginDir := makePluginDir(t, "demo")
	gen := filepath.Join(t.TempDir(), "gen")
	lock := filepath.Join(gen, devGenLockDir)
	if err := os.MkdirAll(lock, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * devGenLockStale)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	res, err := DevGen(DevGenOptions{
		SystemDir: system,
		GenDir:    gen,
		Plugins:   []DevGenPlugin{{ID: "demo", Dir: pluginDir}},
	})
	if err != nil {
		t.Fatalf("DevGen did not recover stale lock: %v", err)
	}
	if res.UpdatedFiles == 0 {
		t.Fatalf("expected generated files to be published, got %+v", res)
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatalf("stale lock not removed: %v", err)
	}
}

func TestDevGenHandlesConcurrentRuns(t *testing.T) {
	system := makeSystemTree(t)
	pluginDir := makePluginDir(t, "demo")
	gen := filepath.Join(t.TempDir(), "gen")
	var wg sync.WaitGroup
	errCh := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := DevGen(DevGenOptions{
				SystemDir: system,
				GenDir:    gen,
				Plugins:   []DevGenPlugin{{ID: "demo", Dir: pluginDir}},
			})
			if err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent DevGen: %v", err)
	}
	if _, err := ReadDevGenMeta(gen); err != nil {
		t.Fatalf("gen metadata unreadable after concurrent runs: %v", err)
	}
	if _, err := os.Stat(filepath.Join(gen, devGenLockDir)); !os.IsNotExist(err) {
		t.Fatalf("lock directory left behind: %v", err)
	}
}
