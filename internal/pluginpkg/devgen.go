package pluginpkg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DevGenPlugin names one external plugin repository mapped into the host
// module during zero-copy development.
type DevGenPlugin struct {
	ID  string
	Dir string
}

// DevGenOptions controls DevGen.
type DevGenOptions struct {
	// SystemDir is the host system checkout (contains server/ and admin/).
	SystemDir string
	// GenDir receives every generated file plus overlay.json / devgen.json.
	// It is safe to point at an existing gen dir: only files whose bytes
	// changed are rewritten.
	GenDir string
	// Plugins are the external plugin repositories selected for this session.
	Plugins []DevGenPlugin
}

// DevGenResult summarizes one DevGen run.
type DevGenResult struct {
	GenDir         string   `json:"genDir"`
	OverlayPath    string   `json:"overlayPath"`
	Plugins        []string `json:"plugins"`
	OverlayEntries int      `json:"overlayEntries"`
	UpdatedFiles   int      `json:"updatedFiles"`
}

// DevGenMeta is written to <gen>/devgen.json so `dzb devbuild` can refresh the
// generated tree without the caller repeating the plugin selection.
type DevGenMeta struct {
	Version   int               `json:"version"`
	SystemDir string            `json:"systemDir"`
	Plugins   []DevGenMetaEntry `json:"plugins"`
}

// DevGenMetaEntry pins one plugin id to its local repository.
type DevGenMetaEntry struct {
	ID  string `json:"id"`
	Dir string `json:"dir"`
}

// goOverlay mirrors the JSON document consumed by `go build -overlay`.
type goOverlay struct {
	Replace map[string]string `json:"Replace"`
}

const devGenMetaFile = "devgen.json"

// DevGen can run from more than one process at once (dev-gui's watcher or
// refresh button vs. `dzb devbuild` invoked by air). A lock directory inside
// the gen dir serializes publishers; locks older than devGenLockStale are
// treated as abandoned by a crashed run.
const (
	devGenLockDir     = ".devgen.lock"
	devGenLockStale   = 60 * time.Second
	devGenLockTimeout = 15 * time.Second
)

func acquireDevGenLock(genDir string) (func(), error) {
	if err := os.MkdirAll(genDir, 0o755); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(genDir, devGenLockDir)
	deadline := time.Now().Add(devGenLockTimeout)
	for {
		err := os.Mkdir(lockPath, 0o755)
		if err == nil {
			return func() { _ = os.RemoveAll(lockPath) }, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("devgen: lock %s: %w", lockPath, err)
		}
		if info, statErr := os.Stat(lockPath); statErr == nil && time.Since(info.ModTime()) > devGenLockStale {
			_ = os.RemoveAll(lockPath)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("devgen: timed out waiting for lock %s", lockPath)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// DevGen writes the generated (patched) host files for zero-copy development:
// page-map, plugin UI registry, merged admin/server locales, plugins/all/all.go
// and plugin manifests, plus a `go build -overlay` mapping that points every
// plugin server file and every generated file at its real location. The host
// checkout itself is never modified.
func DevGen(opts DevGenOptions) (DevGenResult, error) {
	systemDir := strings.TrimSpace(opts.SystemDir)
	genDir := strings.TrimSpace(opts.GenDir)
	if systemDir == "" || genDir == "" {
		return DevGenResult{}, fmt.Errorf("devgen: system dir and gen dir are required")
	}
	absSystem, err := filepath.Abs(systemDir)
	if err != nil {
		return DevGenResult{}, err
	}
	absGen, err := filepath.Abs(genDir)
	if err != nil {
		return DevGenResult{}, err
	}
	unlock, err := acquireDevGenLock(absGen)
	if err != nil {
		return DevGenResult{}, err
	}
	defer unlock()
	host := HostPaths{RepoRoot: absSystem, BackendRoot: filepath.Join(absSystem, "server")}
	hostAdminSrc := filepath.Join(absSystem, "admin", "src")
	pageMapSrc := filepath.Join(hostAdminSrc, "router", "page-map.tsx")
	registrySrc := filepath.Join(hostAdminSrc, "plugins", "registry.tsx")
	hostAdminLocales := filepath.Join(hostAdminSrc, "locales")
	hostServerLocales := filepath.Join(host.BackendRoot, "internal", "pkg", "i18n", "locale")
	allGoSrc := filepath.Join(host.BackendRoot, "plugins", "all", "all.go")
	for _, required := range []string{
		pageMapSrc,
		registrySrc,
		filepath.Join(hostAdminLocales, "en.json"),
		filepath.Join(hostAdminLocales, "zh.json"),
		allGoSrc,
		filepath.Join(hostServerLocales, "en.json"),
		filepath.Join(hostServerLocales, "zh.json"),
	} {
		if _, err := os.Stat(required); err != nil {
			return DevGenResult{}, fmt.Errorf("devgen: host file %s: %w", required, err)
		}
	}

	if err := os.MkdirAll(filepath.Dir(absGen), 0o755); err != nil {
		return DevGenResult{}, err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(absGen), ".devgen-*")
	if err != nil {
		return DevGenResult{}, err
	}
	defer os.RemoveAll(tmp)

	seed := func(src, rel string) (string, error) {
		dst := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", err
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return "", err
		}
		return dst, os.WriteFile(dst, data, 0o644)
	}
	tmpPageMap, err := seed(pageMapSrc, "admin/page-map.tsx")
	if err != nil {
		return DevGenResult{}, err
	}
	tmpRegistry, err := seed(registrySrc, "admin/registry.tsx")
	if err != nil {
		return DevGenResult{}, err
	}
	tmpAdminLocales := map[string]string{}
	for _, loc := range []string{"en.json", "zh.json"} {
		p, err := seed(filepath.Join(hostAdminLocales, loc), "admin/locales/"+loc)
		if err != nil {
			return DevGenResult{}, err
		}
		tmpAdminLocales[loc] = p
	}
	serverI18nDir := filepath.Join(tmp, "server", "i18n")
	for _, loc := range []string{"en.json", "zh.json"} {
		if _, err := seed(filepath.Join(hostServerLocales, loc), "server/i18n/"+loc); err != nil {
			return DevGenResult{}, err
		}
	}
	tmpAllGo, err := seed(allGoSrc, "server/plugins/all/all.go")
	if err != nil {
		return DevGenResult{}, err
	}

	overlay := goOverlay{Replace: map[string]string{}}
	addOverlay := func(target, source string) {
		overlay.Replace[slashAbs(target)] = slashAbs(source)
	}

	seen := map[string]bool{}
	ids := make([]string, 0, len(opts.Plugins))
	metaPlugins := make([]DevGenMetaEntry, 0, len(opts.Plugins))
	for _, p := range opts.Plugins {
		id := strings.TrimSpace(p.ID)
		dir := strings.TrimSpace(p.Dir)
		if id == "" || dir == "" {
			return DevGenResult{}, fmt.Errorf("devgen: -plugin expects id=dir")
		}
		if seen[id] {
			return DevGenResult{}, fmt.Errorf("devgen: plugin %q selected twice", id)
		}
		seen[id] = true
		absDir, err := filepath.Abs(dir)
		if err != nil {
			return DevGenResult{}, err
		}
		manifest, err := loadManifestForHost(filepath.Join(absDir, ManifestFileName), host)
		if err != nil {
			return DevGenResult{}, fmt.Errorf("devgen: plugin %s: %w", id, err)
		}
		if manifest.ID != id {
			return DevGenResult{}, fmt.Errorf("devgen: plugin %q declares id %q", id, manifest.ID)
		}
		if len(manifest.GoRequires) > 0 || len(manifest.NpmDependencies) > 0 {
			return DevGenResult{}, fmt.Errorf(
				"devgen: plugin %s declares goRequires/npmDependencies; zero-copy mode does not rewrite go.mod/package.json (use staging mode)",
				id,
			)
		}
		if err := validatePackageTree(absDir); err != nil {
			return DevGenResult{}, fmt.Errorf("devgen: %w", err)
		}
		serverSrc := filepath.Join(absDir, ServerDirName)
		if info, err := os.Stat(serverSrc); err != nil || !info.IsDir() {
			return DevGenResult{}, fmt.Errorf("devgen: plugin %s is missing %s/", id, ServerDirName)
		}

		manifestRel := fmt.Sprintf("server/plugins/%s/%s", id, ManifestFileName)
		tmpManifest := filepath.Join(tmp, filepath.FromSlash(manifestRel))
		if err := os.MkdirAll(filepath.Dir(tmpManifest), 0o755); err != nil {
			return DevGenResult{}, err
		}
		if err := WriteManifest(tmpManifest, manifest); err != nil {
			return DevGenResult{}, err
		}
		addOverlay(
			filepath.Join(host.BackendRoot, "plugins", id, ManifestFileName),
			filepath.Join(absGen, filepath.FromSlash(manifestRel)),
		)

		// Map every production server file straight from the plugin checkout.
		// _test.go files are excluded like production assembly does.
		err = filepath.WalkDir(serverSrc, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() != "." && noiseDirs[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(serverSrc, path)
			if err != nil {
				return err
			}
			addOverlay(filepath.Join(host.BackendRoot, "plugins", id, rel), path)
			return nil
		})
		if err != nil {
			return DevGenResult{}, fmt.Errorf("devgen: scan %s: %w", id, err)
		}

		if err := PatchAllGo(tmpAllGo, id); err != nil {
			return DevGenResult{}, fmt.Errorf("devgen: %w", err)
		}
		entries, err := loadPageMapEntries(absDir, manifest)
		if err != nil {
			return DevGenResult{}, fmt.Errorf("devgen: %w", err)
		}
		for _, entry := range entries {
			if err := PatchPageMap(tmpPageMap, "", entry.Component, entry.Module, entry.Export); err != nil {
				return DevGenResult{}, fmt.Errorf("devgen: %w", err)
			}
		}
		layout := ResolveAdminLayout(absDir)
		for _, component := range manifest.AdminComponents() {
			pageRel, err := componentToPageDir(component)
			if err != nil {
				return DevGenResult{}, err
			}
			uiPath := filepath.Join(layout.PagesDir, filepath.FromSlash(pageRel), "plugin-ui.tsx")
			if _, err := os.Stat(uiPath); err != nil {
				continue
			}
			if err := PatchPluginUI(tmpRegistry, manifest.ID, pageRel); err != nil {
				return DevGenResult{}, fmt.Errorf("devgen: %w", err)
			}
		}
		for _, loc := range []string{"en.json", "zh.json"} {
			fragment, err := os.ReadFile(filepath.Join(layout.LocalesDir, loc))
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				return DevGenResult{}, err
			}
			if err := mergePageLocale(tmpAdminLocales[loc], fragment, manifest.ID); err != nil {
				return DevGenResult{}, fmt.Errorf("devgen: admin locales %s: %w", loc, err)
			}
		}
		if err := mergePluginMetaLocaleInto(serverI18nDir, manifest); err != nil {
			return DevGenResult{}, fmt.Errorf("devgen: plugin meta locale: %w", err)
		}
		ids = append(ids, id)
		metaPlugins = append(metaPlugins, DevGenMetaEntry{ID: id, Dir: absDir})
	}

	addOverlay(allGoSrc, filepath.Join(absGen, "server/plugins/all/all.go"))
	addOverlay(filepath.Join(hostServerLocales, "en.json"), filepath.Join(absGen, "server/i18n/en.json"))
	addOverlay(filepath.Join(hostServerLocales, "zh.json"), filepath.Join(absGen, "server/i18n/zh.json"))

	overlayData, err := json.MarshalIndent(overlay, "", "  ")
	if err != nil {
		return DevGenResult{}, err
	}
	if err := os.WriteFile(filepath.Join(tmp, "overlay.json"), append(overlayData, '\n'), 0o644); err != nil {
		return DevGenResult{}, err
	}
	meta := DevGenMeta{Version: 1, SystemDir: absSystem, Plugins: metaPlugins}
	metaData, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return DevGenResult{}, err
	}
	if err := os.WriteFile(filepath.Join(tmp, devGenMetaFile), append(metaData, '\n'), 0o644); err != nil {
		return DevGenResult{}, err
	}

	updated, err := syncTree(tmp, absGen)
	if err != nil {
		return DevGenResult{}, err
	}
	return DevGenResult{
		GenDir:         absGen,
		OverlayPath:    filepath.Join(absGen, "overlay.json"),
		Plugins:        ids,
		OverlayEntries: len(overlay.Replace),
		UpdatedFiles:   updated,
	}, nil
}

// ReadDevGenMeta loads <gen>/devgen.json written by DevGen.
func ReadDevGenMeta(genDir string) (DevGenMeta, error) {
	path := filepath.Join(genDir, devGenMetaFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DevGenMeta{}, fmt.Errorf("devgen: %s not found; run `dzb devgen` first", path)
		}
		return DevGenMeta{}, err
	}
	var meta DevGenMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return DevGenMeta{}, fmt.Errorf("devgen: parse %s: %w", path, err)
	}
	if strings.TrimSpace(meta.SystemDir) == "" {
		return DevGenMeta{}, fmt.Errorf("devgen: %s has no systemDir", path)
	}
	return meta, nil
}

// syncTree copies src into dst, rewriting a file only when its bytes differ
// so repeated builds never bump mtimes of unchanged generated files. Each
// changed file is written to a temp file inside dst and renamed into place, so
// concurrent readers (Vite, go build) never see a truncated generated file.
func syncTree(src, dst string) (int, error) {
	tmpDir := filepath.Join(dst, ".tmp")
	defer os.RemoveAll(tmpDir)
	updated := 0
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if old, err := os.ReadFile(target); err == nil && bytes.Equal(old, data) {
			return nil
		}
		if err := publishFile(target, data, tmpDir); err != nil {
			return err
		}
		updated++
		return nil
	})
	return updated, err
}

// publishFile atomically replaces target with data: the bytes are written to a
// temp file under tmpDir (same volume) and renamed over target.
func publishFile(target string, data []byte, tmpDir string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(tmpDir, "gen-*")
	if err != nil {
		return err
	}
	name := f.Name()
	cleanup := func() { _ = os.Remove(name) }
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(name, target); err != nil {
		cleanup()
		return err
	}
	return nil
}

func slashAbs(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	return filepath.ToSlash(abs)
}
