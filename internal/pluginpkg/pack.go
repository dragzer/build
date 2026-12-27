package pluginpkg

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// HostPaths locates the monorepo roots pack/assemble need.
type HostPaths struct {
	RepoRoot    string
	BackendRoot string
}

// ResolveHostPaths finds the backend root (directory that contains
// plugins/all/all.go) and the repository root (parent of backend/).
func ResolveHostPaths(start string) (HostPaths, error) {
	if start == "" {
		wd, err := os.Getwd()
		if err != nil {
			return HostPaths{}, err
		}
		start = wd
	}
	dir := start
	for {
		if _, err := os.Stat(filepath.Join(dir, "plugins", "all", "all.go")); err == nil {
			return HostPaths{BackendRoot: dir, RepoRoot: filepath.Dir(dir)}, nil
		}
		candidate := filepath.Join(dir, "backend")
		if _, err := os.Stat(filepath.Join(candidate, "plugins", "all", "all.go")); err == nil {
			return HostPaths{BackendRoot: candidate, RepoRoot: dir}, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return HostPaths{}, fmt.Errorf("cannot find backend root from %s", start)
		}
		dir = parent
	}
}

// PackOptions controls Pack.
type PackOptions struct {
	Host HostPaths
	// PluginDir packages an independent plugin repository directly. When set,
	// Host is not required.
	PluginDir string
	PluginID  string
	OutputZip string // empty → <cwd>/plugin-<id>-v<ver>.zip
	// OutputDir writes an unpacked repository layout (manifest.json at the
	// root, ready to push to a GitHub repository) instead of a zip.
	OutputDir string
	Manifest  *Manifest
}

// Pack builds a delivery zip (or repository directory). In the primary mode
// (PluginDir) it packages an independent plugin repository; in the legacy
// host mode (Host + PluginID) it extracts a plugin already assembled into the
// host tree (backend/plugins/<id> + admin pages/locales).
func Pack(opts PackOptions) (string, error) {
	id := strings.TrimSpace(opts.PluginID)
	if strings.TrimSpace(opts.PluginDir) != "" {
		return packFromPluginDir(opts, id)
	}
	if id == "" {
		return "", fmt.Errorf("pack: plugin id is required")
	}
	if strings.TrimSpace(opts.OutputDir) != "" && strings.TrimSpace(opts.OutputZip) != "" {
		return "", fmt.Errorf("pack: output dir and output zip are mutually exclusive")
	}
	pluginDir := filepath.Join(opts.Host.BackendRoot, "plugins", id)
	if _, err := os.Stat(pluginDir); err != nil {
		return "", fmt.Errorf("pack: plugin directory: %w", err)
	}

	manifest, err := resolvePackManifest(pluginDir, opts.Manifest)
	if err != nil {
		return "", err
	}
	if manifest.ID != id {
		return "", fmt.Errorf("pack: manifest id %q does not match -id %q", manifest.ID, id)
	}
	if err := manifest.Validate(); err != nil {
		return "", err
	}

	staging, err := os.MkdirTemp("", "dragz-plugin-pack-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)

	rootName := manifest.PackageDirName()
	pkgRoot := filepath.Join(staging, rootName)
	if err := os.MkdirAll(pkgRoot, 0o755); err != nil {
		return "", err
	}

	if err := WriteManifest(filepath.Join(pkgRoot, ManifestFileName), manifest); err != nil {
		return "", err
	}
	if err := copyDir(pluginDir, filepath.Join(pkgRoot, BackendDirName)); err != nil {
		return "", fmt.Errorf("pack backend: %w", err)
	}
	// Prefer a clean manifest at package root; drop a nested copy if present.
	_ = os.Remove(filepath.Join(pkgRoot, BackendDirName, ManifestFileName))

	pagesRoot := filepath.Join(opts.Host.RepoRoot, "frontend", "admin", "src", "pages")
	pkgPagesRoot := filepath.Join(pkgRoot, FrontendPagesDir)
	for _, component := range manifest.AdminComponents() {
		pageRel, err := componentToPageDir(component)
		if err != nil {
			return "", err
		}
		src, flat, err := resolvePageSource(pagesRoot, pageRel)
		if err != nil {
			return "", fmt.Errorf("pack: frontend page for component %q: %w", component, err)
		}
		if flat {
			if err := copyFlatPage(pagesRoot, pkgPagesRoot, pageRel); err != nil {
				return "", fmt.Errorf("pack frontend pages: %w", err)
			}
			continue
		}
		dst := filepath.Join(pkgPagesRoot, filepath.FromSlash(pageRel))
		if err := copyDir(src, dst); err != nil {
			return "", fmt.Errorf("pack frontend pages: %w", err)
		}
	}

	// Record every page-map entry pointing into the plugin's page directories,
	// so assemble can restore fixed-route entries (e.g. the inbox page) that
	// are not derivable from manifest components alone.
	pageDirs := make([]string, 0, len(manifest.Components))
	for _, component := range manifest.AdminComponents() {
		pageRel, err := componentToPageDir(component)
		if err != nil {
			return "", err
		}
		pageDirs = append(pageDirs, filepath.ToSlash(pageRel))
	}
	pageMapEntries, err := scanPageMapEntries(
		filepath.Join(opts.Host.RepoRoot, "frontend", "admin", "src", "router", "page-map.tsx"),
		pageDirs,
	)
	if err != nil {
		return "", fmt.Errorf("pack page-map entries: %w", err)
	}
	if err := writePageMapFile(filepath.Join(pkgRoot, FrontendPageMapFile), pageMapEntries); err != nil {
		return "", fmt.Errorf("pack page-map entries: %w", err)
	}

	localeDir := filepath.Join(pkgRoot, FrontendLocalesDir)
	if err := os.MkdirAll(localeDir, 0o755); err != nil {
		return "", err
	}
	for _, loc := range []string{"en.json", "zh.json"} {
		hostLoc := filepath.Join(opts.Host.RepoRoot, "frontend", "admin", "src", "locales", loc)
		fragment, err := extractPageLocale(hostLoc, id)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(localeDir, loc), fragment, 0o644); err != nil {
			return "", err
		}
	}

	if err := validatePackageTree(pkgRoot); err != nil {
		return "", fmt.Errorf("pack: %w", err)
	}
	return emitPackage(pkgRoot, rootName, opts.OutputDir, opts.OutputZip)
}

func packFromPluginDir(opts PackOptions, id string) (string, error) {
	srcDir, err := filepath.Abs(strings.TrimSpace(opts.PluginDir))
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(opts.OutputDir) != "" && strings.TrimSpace(opts.OutputZip) != "" {
		return "", fmt.Errorf("pack: output dir and output zip are mutually exclusive")
	}
	manifest, err := resolvePackManifest(srcDir, opts.Manifest)
	if err != nil {
		return "", err
	}
	if id != "" && manifest.ID != id {
		return "", fmt.Errorf("pack: manifest id %q does not match -id %q", manifest.ID, id)
	}
	if err := manifest.Validate(); err != nil {
		return "", err
	}
	if err := validatePackageTree(srcDir); err != nil {
		return "", fmt.Errorf("pack: %w", err)
	}
	if _, err := os.Stat(filepath.Join(srcDir, BackendDirName)); err != nil {
		return "", fmt.Errorf("pack: plugin dir missing %s/: %w", BackendDirName, err)
	}

	staging, err := os.MkdirTemp("", "dragz-plugin-pack-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	rootName := manifest.PackageDirName()
	pkgRoot := filepath.Join(staging, rootName)
	if err := os.MkdirAll(pkgRoot, 0o755); err != nil {
		return "", err
	}
	if err := WriteManifest(filepath.Join(pkgRoot, ManifestFileName), manifest); err != nil {
		return "", err
	}
	if err := copyDirWithOptions(filepath.Join(srcDir, BackendDirName), filepath.Join(pkgRoot, BackendDirName), false); err != nil {
		return "", fmt.Errorf("pack backend: %w", err)
	}
	_ = os.Remove(filepath.Join(pkgRoot, BackendDirName, ManifestFileName))
	// Copy the frontend tree verbatim (preserving the legacy or namespaced
	// layout the plugin uses), then ensure a page-map.json exists.
	if info, err := os.Stat(filepath.Join(srcDir, FrontendDirName)); err == nil && info.IsDir() {
		if err := copyDirWithOptions(filepath.Join(srcDir, FrontendDirName), filepath.Join(pkgRoot, FrontendDirName), false); err != nil {
			return "", fmt.Errorf("pack frontend: %w", err)
		}
	}
	layout := ResolveAdminFrontendLayout(pkgRoot)
	if _, err := os.Stat(layout.PageMapFile); os.IsNotExist(err) {
		entries := make([]PageMapEntry, 0, len(manifest.AdminComponents()))
		exportName := exportNameFromID(manifest.ID)
		for _, component := range manifest.AdminComponents() {
			pageRel, err := componentToPageDir(component)
			if err != nil {
				return "", err
			}
			entries = append(entries, PageMapEntry{Component: component, Module: filepath.ToSlash(pageRel), Export: exportName})
		}
		if err := writePageMapFile(layout.PageMapFile, entries); err != nil {
			return "", fmt.Errorf("pack page-map entries: %w", err)
		}
	}
	if err := validatePackageTree(pkgRoot); err != nil {
		return "", fmt.Errorf("pack: %w", err)
	}
	return emitPackage(pkgRoot, rootName, opts.OutputDir, opts.OutputZip)
}

func emitPackage(pkgRoot, rootName, outputDir, outputZip string) (string, error) {
	if dir := strings.TrimSpace(outputDir); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return dir, nil
		}
		if entries, err := os.ReadDir(abs); err == nil && len(entries) > 0 {
			return "", fmt.Errorf("pack: output dir %s is not empty", abs)
		} else if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		if err := copyDir(pkgRoot, abs); err != nil {
			return "", fmt.Errorf("pack output dir: %w", err)
		}
		return abs, nil
	}
	out := strings.TrimSpace(outputZip)
	if out == "" {
		out = filepath.Join(".", rootName+".zip")
	}
	if err := zipDir(pkgRoot, out, rootName); err != nil {
		return "", err
	}
	abs, err := filepath.Abs(out)
	if err != nil {
		return out, nil
	}
	return abs, nil
}

func resolvePackManifest(pluginDir string, override *Manifest) (Manifest, error) {
	if override != nil {
		return *override, nil
	}
	path := filepath.Join(pluginDir, ManifestFileName)
	return LoadManifest(path)
}

func zipDir(srcDir, zipPath, rootName string) error {
	if err := os.MkdirAll(filepath.Dir(zipPath), 0o755); err != nil && !os.IsExist(err) {
		// Dir may be "."
		_ = err
	}
	f, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	defer zw.Close()

	return filepath.WalkDir(srcDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(filepath.Join(rootName, rel))
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			_, err := zw.Create(name + "/")
			return err
		}
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(w, in)
		return err
	})
}
