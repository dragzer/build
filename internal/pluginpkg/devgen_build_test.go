package pluginpkg

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// writeBuildableHost adds the minimum Go surface a zero-copy build needs on
// top of makeSystemTree: the internal plugin/app interfaces referenced by
// plugin server files, the built-in system plugin, an embeddable locale file
// and a small devcheck binary that prints every registered plugin's Meta ID
// plus the embedded locale text.
func writeBuildableHost(t *testing.T, system string) {
	t.Helper()
	writeFile(t, filepath.Join(system, "server", "internal", "plugin", "plugin.go"), `package plugin

type Meta struct {
	ID      string
	Version string
}

type Route struct{}
`)
	writeFile(t, filepath.Join(system, "server", "internal", "app", "app.go"), `package app

type Context struct{}
`)
	writeFile(t, filepath.Join(system, "server", "plugins", "system", "system.go"), `package system

import "dragz-admin/server/internal/plugin"

type Plugin struct{}

func (Plugin) Meta() plugin.Meta { return plugin.Meta{ID: "system", Version: "1.0.0"} }
`)
	writeFile(t, filepath.Join(system, "server", "internal", "pkg", "i18n", "locale", "i18n.go"), `package locale

import _ "embed"

//go:embed zh.json
var ZH string
`)
	writeFile(t, filepath.Join(system, "server", "cmd", "devcheck", "main.go"), `package main

import (
	"fmt"

	"dragz-admin/server/internal/pkg/i18n/locale"
	"dragz-admin/server/internal/plugin"
	"dragz-admin/server/plugins/all"
)

func main() {
	for _, p := range all.All() {
		if m, ok := p.(interface{ Meta() plugin.Meta }); ok {
			fmt.Printf("plugin:%s\n", m.Meta().ID)
		}
	}
	fmt.Printf("locale:%s\n", locale.ZH)
}
`)
}

// TestDevGenOverlayBuildsAndRuns proves the generated overlay really drives
// `go build -overlay`: the host checkout has no plugins/demo directory at all,
// so compilation only succeeds when the overlay adds the plugin's server
// sources, the patched plugins/all/all.go and the merged locale JSON. Editing
// the plugin checkout afterwards and re-running DevGen must flow into the next
// build without touching the host tree.
func TestDevGenOverlayBuildsAndRuns(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available")
	}
	system := makeSystemTree(t)
	writeBuildableHost(t, system)
	pluginDir := makePluginDir(t, "demo")
	// An intentionally invalid test file must be excluded from the overlay;
	// otherwise compilation would fail.
	writeFile(t, filepath.Join(pluginDir, "server", "plugin_test.go"), "package demo\nfunc broken( {\n")
	gen := filepath.Join(t.TempDir(), "gen")

	buildAndRun := func(genDir string) string {
		t.Helper()
		outFile := filepath.Join(t.TempDir(), "devcheck.exe")
		cmd := exec.Command(
			"go", "build", "-buildvcs=false",
			"-overlay", filepath.Join(genDir, "overlay.json"),
			"-o", outFile, "./cmd/devcheck",
		)
		cmd.Dir = filepath.Join(system, "server")
		if combined, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build with overlay failed: %v\n%s", err, combined)
		}
		run := exec.Command(outFile)
		run.Dir = cmd.Dir
		combined, err := run.CombinedOutput()
		if err != nil {
			t.Fatalf("running devcheck failed: %v\n%s", err, combined)
		}
		return string(combined)
	}

	opts := DevGenOptions{
		SystemDir: system,
		GenDir:    gen,
		Plugins:   []DevGenPlugin{{ID: "demo", Dir: pluginDir}},
	}
	if _, err := DevGen(opts); err != nil {
		t.Fatalf("DevGen: %v", err)
	}
	first := buildAndRun(gen)
	for _, want := range []string{
		"plugin:system",
		"plugin:demo",
		`"plugin.demo.name": "Demo"`,
		`"plugin.demo.desc": "Demo plugin"`,
	} {
		if !strings.Contains(first, want) {
			t.Fatalf("devcheck output missing %q:\n%s", want, first)
		}
	}

	// Host tree must stay untouched: no plugin directory or patched files.
	for _, rel := range []string{
		filepath.Join("server", "plugins", "demo"),
		filepath.Join("server", "plugins", "all", "all.go"),
	} {
		hostPath := filepath.Join(system, rel)
		if rel == filepath.Join("server", "plugins", "demo") {
			if _, err := os.Stat(hostPath); !os.IsNotExist(err) {
				t.Fatalf("DevGen must not write into the host checkout: %s", hostPath)
			}
		}
	}

	// Edit only the plugin checkout; the next DevGen + overlay build must pick
	// the updated source up without any host file change.
	pluginGo := filepath.Join(pluginDir, "server", "plugin.go")
	raw, err := os.ReadFile(pluginGo)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(raw), `ID: "demo"`, `ID: "demo-edited"`, 1)
	if edited == string(raw) {
		t.Fatal("fixture plugin.go did not contain the expected ID literal")
	}
	writeFile(t, pluginGo, edited)
	if _, err := DevGen(opts); err != nil {
		t.Fatalf("second DevGen: %v", err)
	}
	second := buildAndRun(gen)
	if !strings.Contains(second, "plugin:demo-edited") {
		t.Fatalf("edited plugin source not picked up:\n%s", second)
	}
}

// TestDevGenWithoutPluginsPublishesHostCopies covers selecting only the
// built-in system plugin: devgen still produces a complete gen tree and an
// overlay that maps the host's embedded locale/all.go to its copies, so a
// single mode (zero-copy) works for every plugin selection.
func TestDevGenWithoutPluginsPublishesHostCopies(t *testing.T) {
	system := makeSystemTree(t)
	gen := filepath.Join(t.TempDir(), "gen")
	res, err := DevGen(DevGenOptions{SystemDir: system, GenDir: gen})
	if err != nil {
		t.Fatalf("DevGen without plugins: %v", err)
	}
	if len(res.Plugins) != 0 {
		t.Fatalf("expected no plugins, got %v", res.Plugins)
	}
	for _, rel := range []string{
		"admin/page-map.tsx",
		"admin/registry.tsx",
		"admin/locales/en.json",
		"admin/locales/zh.json",
		"server/i18n/en.json",
		"server/i18n/zh.json",
		"server/plugins/all/all.go",
		"overlay.json",
		"devgen.json",
	} {
		if _, err := os.Stat(filepath.Join(gen, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("generated file %s missing: %v", rel, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(gen, "overlay.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	absSystem, _ := filepath.Abs(system)
	absGen, _ := filepath.Abs(gen)
	for _, rel := range []string{
		"server/plugins/all/all.go",
		"server/internal/pkg/i18n/locale/en.json",
		"server/internal/pkg/i18n/locale/zh.json",
	} {
		target := filepath.ToSlash(filepath.Join(absSystem, filepath.FromSlash(rel)))
		if !strings.Contains(text, target) {
			t.Fatalf("overlay missing host mapping for %s:\n%s", rel, text)
		}
	}
	for _, rel := range []string{"server/plugins/all/all.go", "server/i18n/en.json", "server/i18n/zh.json"} {
		source := filepath.ToSlash(filepath.Join(absGen, filepath.FromSlash(rel)))
		if !strings.Contains(text, source) {
			t.Fatalf("overlay missing generated source for %s:\n%s", rel, text)
		}
	}
}
