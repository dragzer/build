package pluginpkg

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// AssembleOptions controls Assemble. Provide exactly one source:
//   - ZipPath: a local delivery zip
//   - Repo: a GitHub repository holding the package layout directly
//   - Dir: a local plugin workspace directory (excluding .git/node_modules/dist)
type AssembleOptions struct {
	Host      HostPaths
	ZipPath   string
	Repo      string // GitHub repository URL or owner/repo, alternative to ZipPath/Dir
	Ref       string // branch/tag/commit for Repo (default: repository default branch)
	Dir       string // local plugin directory (alternative to ZipPath/Repo)
	Subdir    string // subdirectory inside the repo/zip/dir holding manifest.json
	Token     string // GitHub token for private repositories
	Force     bool   // overwrite existing plugins/<id> and frontend pages
	SkipPatch bool   // for tests: copy files only
	// SyncDeps installs missing Go/npm dependencies declared in manifest.json.
	SyncDeps bool
	// WithDeps fetches dependency plugins declared in manifest.json
	// dependsOnRepos when they are not installed yet.
	WithDeps bool
	// IncludeTests keeps *_test.go files when copying the plugin backend
	// (test assembly for CI). Production assembly leaves it false.
	IncludeTests bool
	// LockedRefs pins dependency plugins to commit SHAs resolved by the lock
	// file. RequirePinned rejects a dependency without a locked ref.
	LockedRefs    map[string]string
	RequirePinned bool
	// PnpmLockOnly makes SyncDeps resolve npm dependencies with
	// `pnpm install --lockfile-only` instead of `npm install`.
	PnpmLockOnly bool
}

// AssembleResult summarizes what was written into the host tree.
type AssembleResult struct {
	Manifest      Manifest
	PluginDir     string
	InstalledDeps []string // dependency plugin ids installed via dependsOnRepos
	Source        string
}

type assembleState struct {
	visiting  map[string]bool
	installed map[string]bool
}

// StagingManifest records what assemble wrote into a staging tree. It is
// written to <staging>/.dragz-assemble-manifest.json.
type StagingManifest struct {
	SchemaVersion int             `json:"schemaVersion"`
	Plugins       []StagingPlugin `json:"plugins"`
}

// StagingPlugin is one assembled plugin entry in the staging manifest.
type StagingPlugin struct {
	ID      string   `json:"id"`
	Version string   `json:"version"`
	Source  string   `json:"source"`
	Files   []string `json:"files"`
}

// Assemble unpacks a delivery zip, a GitHub repository archive, or a local
// plugin directory into the host monorepo: server/plugins/<id>, plugins/all
// registration, frontend pages/shared, page-map, and locale fragments.
func Assemble(opts AssembleOptions) (AssembleResult, error) {
	return assembleOne(opts, &assembleState{
		visiting:  make(map[string]bool),
		installed: make(map[string]bool),
	})
}

func assembleOne(opts AssembleOptions, st *assembleState) (AssembleResult, error) {
	zipPath := strings.TrimSpace(opts.ZipPath)
	repoRaw := strings.TrimSpace(opts.Repo)
	dirRaw := strings.TrimSpace(opts.Dir)
	sources := 0
	for _, v := range []string{zipPath, repoRaw, dirRaw} {
		if v != "" {
			sources++
		}
	}
	if sources == 0 {
		return AssembleResult{}, fmt.Errorf("assemble: one of zip path, repo, or dir is required")
	}
	if sources > 1 {
		return AssembleResult{}, fmt.Errorf("assemble: zip path, repo and dir are mutually exclusive")
	}
	subdir, err := cleanSubdir(opts.Subdir)
	if err != nil {
		return AssembleResult{}, err
	}
	staging, err := os.MkdirTemp("", "dragz-plugin-assemble-*")
	if err != nil {
		return AssembleResult{}, err
	}
	defer os.RemoveAll(staging)

	var pkgRoot, source string
	switch {
	case dirRaw != "":
		pkgRoot = dirRaw
		if subdir != "" {
			pkgRoot = filepath.Join(pkgRoot, subdir)
		}
		abs, absErr := filepath.Abs(pkgRoot)
		if absErr == nil {
			pkgRoot = abs
		}
		source = "dir:" + pkgRoot
	case repoRaw != "":
		repo, err := ParseRepoRef(repoRaw, opts.Ref)
		if err != nil {
			return AssembleResult{}, err
		}
		source = repo.String()
		if subdir != "" {
			source += " (" + subdir + ")"
		}
		zipPath = filepath.Join(staging, "source.zip")
		if err := DownloadRepoArchive(context.Background(), repo, opts.Token, zipPath); err != nil {
			return AssembleResult{}, fmt.Errorf("assemble: %w", err)
		}
		pkgRoot, err = unzipPlugin(zipPath, staging, subdir)
		if err != nil {
			return AssembleResult{}, err
		}
	default:
		source = "zip:" + filepath.Base(zipPath)
		pkgRoot, err = unzipPlugin(zipPath, staging, subdir)
		if err != nil {
			return AssembleResult{}, err
		}
	}

	manifest, err := loadManifestForHost(filepath.Join(pkgRoot, ManifestFileName), opts.Host)
	if err != nil {
		return AssembleResult{}, err
	}
	if err := validatePackageTree(pkgRoot); err != nil {
		return AssembleResult{}, fmt.Errorf("assemble: %w", err)
	}
	if st.visiting[manifest.ID] {
		return AssembleResult{}, fmt.Errorf("assemble: dependency cycle involving plugin %q", manifest.ID)
	}
	st.visiting[manifest.ID] = true
	defer delete(st.visiting, manifest.ID)

	pluginDir := filepath.Join(opts.Host.BackendRoot, "plugins", manifest.ID)
	if _, err := os.Stat(pluginDir); err == nil && !opts.Force {
		return AssembleResult{}, fmt.Errorf("assemble: plugins/%s already exists (pass -force to overwrite)", manifest.ID)
	} else if err != nil && !os.IsNotExist(err) {
		return AssembleResult{}, err
	}

	installedDeps, err := resolvePluginDeps(opts, manifest, st)
	if err != nil {
		return AssembleResult{}, err
	}

	ctx := context.Background()
	if err := ensureGoRequires(ctx, opts.Host.BackendRoot, manifest.GoRequires, opts.SyncDeps); err != nil {
		return AssembleResult{}, fmt.Errorf("assemble: %w", err)
	}
	if err := ensureNpmDependenciesMode(ctx, opts.Host.RepoRoot, manifest.NpmDependencies, opts.SyncDeps, opts.PnpmLockOnly); err != nil {
		return AssembleResult{}, fmt.Errorf("assemble: %w", err)
	}

	if opts.Force {
		if err := os.RemoveAll(pluginDir); err != nil {
			return AssembleResult{}, err
		}
	}

	backendSrc := filepath.Join(pkgRoot, ServerDirName)
	if _, err := os.Stat(backendSrc); err != nil {
		return AssembleResult{}, fmt.Errorf("assemble: package missing %s/: %w", ServerDirName, err)
	}
	if err := copyDirWithOptions(backendSrc, pluginDir, opts.IncludeTests); err != nil {
		return AssembleResult{}, fmt.Errorf("assemble backend: %w", err)
	}
	if err := WriteManifest(filepath.Join(pluginDir, ManifestFileName), manifest); err != nil {
		return AssembleResult{}, err
	}

	layout := ResolveAdminLayout(pkgRoot)
	hostPagesRoot := filepath.Join(opts.Host.RepoRoot, "admin", "src", "pages")
	components := manifest.AdminComponents()
	for _, component := range components {
		pageRel, err := componentToPageDir(component)
		if err != nil {
			return AssembleResult{}, err
		}
		srcDir := filepath.Join(layout.PagesDir, filepath.FromSlash(pageRel))
		srcFile := srcDir + ".tsx"
		dstDir := filepath.Join(hostPagesRoot, filepath.FromSlash(pageRel))
		dstFile := dstDir + ".tsx"
		srcInfo, srcErr := os.Stat(srcDir)
		_, fileErr := os.Stat(srcFile)
		if srcErr == nil && srcInfo.IsDir() {
			if !opts.Force {
				if _, err := os.Stat(dstDir); err == nil {
					return AssembleResult{}, fmt.Errorf("assemble: frontend page %s already exists (pass -force)", pageRel)
				}
				if _, err := os.Stat(dstFile); err == nil {
					return AssembleResult{}, fmt.Errorf("assemble: frontend page %s already exists (pass -force)", pageRel)
				}
			}
			if err := os.RemoveAll(dstDir); err != nil && !os.IsNotExist(err) {
				return AssembleResult{}, err
			}
			if err := os.Remove(dstFile); err != nil && !os.IsNotExist(err) {
				return AssembleResult{}, err
			}
			if err := copyDirWithOptions(srcDir, dstDir, opts.IncludeTests); err != nil {
				return AssembleResult{}, fmt.Errorf("assemble frontend: %w", err)
			}
			continue
		}
		if fileErr == nil {
			if !opts.Force {
				if _, err := os.Stat(dstDir); err == nil {
					return AssembleResult{}, fmt.Errorf("assemble: frontend page %s already exists (pass -force)", pageRel)
				}
				if _, err := os.Stat(dstFile); err == nil {
					return AssembleResult{}, fmt.Errorf("assemble: frontend page %s already exists (pass -force)", pageRel)
				}
			}
			if err := os.RemoveAll(dstDir); err != nil && !os.IsNotExist(err) {
				return AssembleResult{}, err
			}
			if err := copyFlatPage(layout.PagesDir, hostPagesRoot, pageRel); err != nil {
				return AssembleResult{}, fmt.Errorf("assemble frontend: %w", err)
			}
			continue
		}
		if srcErr != nil {
			return AssembleResult{}, fmt.Errorf("assemble: package missing frontend page for %q: %w", component, srcErr)
		}
		return AssembleResult{}, fmt.Errorf("assemble: package missing frontend page for %q: %w", component, os.ErrNotExist)
	}

	// Shared, non-page frontend code lives in frontend[/admin]/shared and is
	// copied to the shell's src/plugins/<id>/shared/ (never into src/api/).
	sharedDst := filepath.Join(opts.Host.RepoRoot, "admin", "src", "plugins", manifest.ID, "shared")
	if info, err := os.Stat(layout.SharedDir); err == nil && info.IsDir() {
		if err := os.RemoveAll(sharedDst); err != nil && !os.IsNotExist(err) {
			return AssembleResult{}, err
		}
		if err := copyDirWithOptions(layout.SharedDir, sharedDst, true); err != nil {
			return AssembleResult{}, fmt.Errorf("assemble shared: %w", err)
		}
	}

	for _, loc := range []string{"en.json", "zh.json"} {
		fragPath := filepath.Join(layout.LocalesDir, loc)
		fragment, err := os.ReadFile(fragPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return AssembleResult{}, err
		}
		hostLoc := filepath.Join(opts.Host.RepoRoot, "admin", "src", "locales", loc)
		if err := mergePageLocale(hostLoc, fragment, manifest.ID); err != nil {
			return AssembleResult{}, fmt.Errorf("assemble locales %s: %w", loc, err)
		}
	}
	// Plugin center metadata is localized by the host backend translator via
	// plugin.<id>.name / plugin.<id>.desc; write both languages from the
	// manifest so English readers never fall back to the Chinese Meta text.
	if err := mergePluginMetaLocale(opts.Host.BackendRoot, manifest); err != nil {
		return AssembleResult{}, fmt.Errorf("assemble plugin meta locale: %w", err)
	}

	if !opts.SkipPatch {
		if err := PatchAllGo(filepath.Join(opts.Host.BackendRoot, "plugins", "all", "all.go"), manifest.ID); err != nil {
			return AssembleResult{}, err
		}
		entries, err := loadPageMapEntries(pkgRoot, manifest)
		if err != nil {
			return AssembleResult{}, err
		}
		for _, entry := range entries {
			if err := PatchPageMap(
				filepath.Join(opts.Host.RepoRoot, "admin", "src", "router", "page-map.tsx"),
				filepath.Join(opts.Host.RepoRoot, "admin", "src", "router", "page-map.test.tsx"),
				entry.Component,
				entry.Module,
				entry.Export,
			); err != nil {
				return AssembleResult{}, err
			}
		}
		// A plugin that contributes to the admin shell ships a plugin-ui.tsx
		// next to its page; register its default export in the UI registry.
		for _, component := range components {
			pageRel, err := componentToPageDir(component)
			if err != nil {
				return AssembleResult{}, err
			}
			uiPath := filepath.Join(hostPagesRoot, filepath.FromSlash(pageRel), "plugin-ui.tsx")
			if _, err := os.Stat(uiPath); err != nil {
				continue
			}
			if err := PatchPluginUI(
				filepath.Join(opts.Host.RepoRoot, "admin", "src", "plugins", "registry.tsx"),
				manifest.ID,
				pageRel,
			); err != nil {
				return AssembleResult{}, err
			}
		}
	}

	if err := recordStagingPlugin(opts, manifest, source, pluginDir, layout, components, sharedDst); err != nil {
		return AssembleResult{}, err
	}

	return AssembleResult{Manifest: manifest, PluginDir: pluginDir, InstalledDeps: installedDeps, Source: source}, nil
}

func loadManifestForHost(path string, host HostPaths) (Manifest, error) {
	contractPath := filepath.Join(host.BackendRoot, "contracts", "engine.json")
	if data, err := os.ReadFile(contractPath); err == nil {
		var engine EngineContract
		if err := json.Unmarshal(data, &engine); err != nil {
			return Manifest{}, fmt.Errorf("parse %s: %w", contractPath, err)
		}
		if err := engine.Validate(); err != nil {
			return Manifest{}, fmt.Errorf("%s: %w", contractPath, err)
		}
		return LoadManifestWithEngine(path, engine)
	}
	return LoadManifest(path)
}

// recordStagingPlugin writes/updates the staging manifest with every file this
// assembly produced.
func recordStagingPlugin(opts AssembleOptions, manifest Manifest, source, pluginDir string, layout AdminLayout, components []string, sharedDst string) error {
	if strings.TrimSpace(opts.Host.RepoRoot) == "" {
		return nil
	}
	var files []string
	addTree := func(root string) {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, relErr := filepath.Rel(opts.Host.RepoRoot, path)
			if relErr == nil {
				files = append(files, filepath.ToSlash(rel))
			}
			return nil
		})
	}
	addTree(pluginDir)
	hostPagesRoot := filepath.Join(opts.Host.RepoRoot, "admin", "src", "pages")
	for _, component := range components {
		if pageRel, err := componentToPageDir(component); err == nil {
			addTree(filepath.Join(hostPagesRoot, filepath.FromSlash(pageRel)))
			flat := filepath.Join(hostPagesRoot, filepath.FromSlash(pageRel)) + ".tsx"
			if _, err := os.Stat(flat); err == nil {
				if rel, err := filepath.Rel(opts.Host.RepoRoot, flat); err == nil {
					files = append(files, filepath.ToSlash(rel))
				}
			}
		}
	}
	if info, err := os.Stat(sharedDst); err == nil && info.IsDir() {
		addTree(sharedDst)
	}
	for _, patched := range []string{
		"server/plugins/all/all.go",
		"admin/src/router/page-map.tsx",
		"admin/src/router/page-map.test.tsx",
		"admin/src/plugins/registry.tsx",
		"admin/src/locales/en.json",
		"admin/src/locales/zh.json",
		"server/internal/pkg/i18n/locale/en.json",
		"server/internal/pkg/i18n/locale/zh.json",
	} {
		if _, err := os.Stat(filepath.Join(opts.Host.RepoRoot, filepath.FromSlash(patched))); err == nil {
			files = append(files, patched)
		}
	}
	sort.Strings(files)
	files = dedupeStrings(files)

	manifestPath := filepath.Join(opts.Host.RepoRoot, StagingManifestFile)
	var sm StagingManifest
	if raw, err := os.ReadFile(manifestPath); err == nil {
		if err := json.Unmarshal(raw, &sm); err != nil {
			return fmt.Errorf("parse %s: %w", StagingManifestFile, err)
		}
	}
	sm.SchemaVersion = 1
	entry := StagingPlugin{ID: manifest.ID, Version: manifest.Version, Source: source, Files: files}
	replaced := false
	for i := range sm.Plugins {
		if sm.Plugins[i].ID == manifest.ID {
			sm.Plugins[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		sm.Plugins = append(sm.Plugins, entry)
	}
	sort.Slice(sm.Plugins, func(i, j int) bool { return sm.Plugins[i].ID < sm.Plugins[j].ID })
	data, err := json.MarshalIndent(sm, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(manifestPath, append(data, '\n'), 0o644)
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return in
	}
	out := in[:1]
	for _, s := range in[1:] {
		if s != out[len(out)-1] {
			out = append(out, s)
		}
	}
	return out
}

// resolvePluginDeps makes sure every plugin listed in manifest.DependsOn is
// present under plugins/. Missing dependencies with a dependsOnRepos entry are
// fetched recursively when opts.WithDeps is set; otherwise it fails early with
// a hint instead of letting `go build` or startup discovery fail later.
func resolvePluginDeps(opts AssembleOptions, manifest Manifest, st *assembleState) ([]string, error) {
	var installed []string
	for _, dep := range manifest.DependsOn {
		if dep == manifest.ID {
			return nil, fmt.Errorf("assemble: plugin %q lists itself in dependsOn", manifest.ID)
		}
		// "system" is the builtin host plugin compiled into every binary; it is
		// not delivered as a repository under server/plugins/.
		if dep == "system" {
			continue
		}
		if st.installed[dep] {
			continue
		}
		depDir := filepath.Join(opts.Host.BackendRoot, "plugins", dep)
		if _, err := os.Stat(depDir); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		spec, ok := manifest.DependsOnRepos[dep]
		if !ok || strings.TrimSpace(spec) == "" {
			return nil, fmt.Errorf("assemble: plugin %q depends on %q, which is not installed and has no dependsOnRepos entry in manifest.json", manifest.ID, dep)
		}
		lockedRef := ""
		if opts.LockedRefs != nil {
			lockedRef = strings.TrimSpace(opts.LockedRefs[dep])
		}
		if opts.RequirePinned && lockedRef == "" {
			return nil, fmt.Errorf("assemble: plugin %q depends on %q which has no pinned commit in the lock file", manifest.ID, dep)
		}
		if !opts.WithDeps && lockedRef == "" {
			return nil, fmt.Errorf("assemble: plugin %q depends on %q, which is not installed; pass -with-deps to fetch %s automatically", manifest.ID, dep, spec)
		}
		if !opts.WithDeps {
			// A lock-pinned dependency is always fetched; the pin is the
			// reproducibility guarantee.
		}
		depOpts, err := depAssembleOptions(opts, spec, lockedRef)
		if err != nil {
			return nil, fmt.Errorf("assemble: dependsOnRepos[%q]: %w", dep, err)
		}
		res, err := assembleOne(depOpts, st)
		if err != nil {
			return nil, fmt.Errorf("assemble: dependency %q: %w", dep, err)
		}
		if res.Manifest.ID != dep {
			return nil, fmt.Errorf("assemble: dependsOnRepos[%q] resolved to plugin %q", dep, res.Manifest.ID)
		}
		st.installed[dep] = true
		installed = append(installed, res.InstalledDeps...)
		installed = append(installed, dep)
	}
	return installed, nil
}

func depAssembleOptions(opts AssembleOptions, spec, lockedRef string) (AssembleOptions, error) {
	repoPart, sub, _ := strings.Cut(spec, "#")
	clean, err := cleanSubdir(sub)
	if err != nil {
		return AssembleOptions{}, err
	}
	depOpts := opts
	depOpts.ZipPath = ""
	depOpts.Dir = ""
	depOpts.Repo = strings.TrimSpace(repoPart)
	depOpts.Ref = lockedRef
	depOpts.Subdir = clean
	depOpts.Force = false
	return depOpts, nil
}

func unzipPlugin(zipPath, staging, subdir string) (pkgRoot string, err error) {
	clean, err := cleanSubdir(subdir)
	if err != nil {
		return "", err
	}
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", err
	}
	defer r.Close()

	var top string
	for _, f := range r.File {
		if strings.HasPrefix(f.Name, "/") {
			return "", fmt.Errorf("assemble: unsafe zip entry %q", f.Name)
		}
		name := filepath.Clean(filepath.FromSlash(f.Name))
		if name == "." || name == ".." || strings.HasPrefix(name, ".."+string(os.PathSeparator)) || filepath.IsAbs(name) {
			return "", fmt.Errorf("assemble: unsafe zip entry %q", f.Name)
		}
		parts := strings.Split(name, string(os.PathSeparator))
		if len(parts) == 0 {
			continue
		}
		if top == "" {
			top = parts[0]
		} else if parts[0] != top {
			return "", fmt.Errorf("assemble: zip must contain a single top-level directory")
		}
		target := filepath.Join(staging, name)
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return "", err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", err
		}
		if err := writeZipFile(f, target); err != nil {
			return "", err
		}
	}
	if top == "" {
		return "", fmt.Errorf("assemble: empty zip")
	}
	root := filepath.Join(staging, top)
	display := top
	if clean != "" {
		root = filepath.Join(root, clean)
		display = top + "/" + filepath.ToSlash(clean)
	}
	if _, err := os.Stat(filepath.Join(root, ManifestFileName)); err != nil {
		return "", fmt.Errorf("assemble: %s missing under %s", ManifestFileName, display)
	}
	return root, nil
}

// cleanSubdir normalises an optional subdirectory inside the archive and
// rejects absolute or escaping paths.
func cleanSubdir(subdir string) (string, error) {
	sub := strings.TrimSpace(subdir)
	if sub == "" {
		return "", nil
	}
	clean := filepath.Clean(filepath.FromSlash(sub))
	if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("assemble: invalid subdir %q", subdir)
	}
	return clean, nil
}

func writeZipFile(f *zip.File, target string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, rc)
	return err
}

// PatchAllGo registers plugins/<id> in plugins/all/all.go (idempotent).
func PatchAllGo(path, id string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	src := strings.ReplaceAll(string(data), "\r\n", "\n")
	if strings.Contains(src, id+".Plugin{}") && strings.Contains(src, "plugins/"+id+"\"") {
		return nil
	}
	importLine := fmt.Sprintf("\t\"dragz-admin/server/plugins/%s\"\n", id)
	if !strings.Contains(src, "plugins/"+id+"\"") {
		importBlock := regexp.MustCompile(`(?s)(import \(\n)(.*?)(\n\))`)
		m := importBlock.FindStringSubmatch(src)
		if m == nil {
			return fmt.Errorf("cannot find import block in %s", path)
		}
		imports := m[2]
		if !strings.HasSuffix(imports, "\n") {
			imports += "\n"
		}
		imports += importLine
		src = importBlock.ReplaceAllString(src, m[1]+imports+m[3])
	}
	marker := "\t\t// scaffold:insert"
	if !strings.Contains(src, marker) {
		return fmt.Errorf("%s: missing // scaffold:insert marker", path)
	}
	if !strings.Contains(src, id+".Plugin{}") {
		insert := fmt.Sprintf("\t\t%s.Plugin{},\n%s", id, marker)
		src = strings.Replace(src, marker, insert, 1)
	}
	return os.WriteFile(path, []byte(src), 0o644)
}

// PatchPageMap inserts a lazy page-map entry and updates the component test list.
func PatchPageMap(pageMapPath, testPath, component, pageImportRel, exportName string) error {
	pm, err := os.ReadFile(pageMapPath)
	if err != nil {
		return err
	}
	if bytes.Contains(pm, []byte("'"+component+"'")) {
		// already mapped
	} else {
		entry := fmt.Sprintf("  '%s': named(() => import('@/pages/%s'), '%s'),\n", component, filepath.ToSlash(pageImportRel), exportName)
		const anchor = "  '/profile/index':"
		if !bytes.Contains(pm, []byte(anchor)) {
			return fmt.Errorf("page-map.tsx: cannot find insertion anchor %q", anchor)
		}
		pm = bytes.Replace(pm, []byte(anchor), []byte(entry+anchor), 1)
		if err := os.WriteFile(pageMapPath, pm, 0o644); err != nil {
			return err
		}
	}

	if testPath == "" {
		return nil
	}
	testData, err := os.ReadFile(testPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	s := string(testData)
	if strings.Contains(s, "'"+component+"'") {
		return nil
	}
	const needle = "const backendComponents"
	decl := strings.Index(s, needle)
	if decl < 0 {
		return nil
	}
	open := strings.Index(s[decl:], "[")
	if open < 0 {
		return nil
	}
	openAt := decl + open
	closeRel := strings.Index(s[openAt:], "]")
	if closeRel < 0 {
		return nil
	}
	closeAt := openAt + closeRel
	lineStart := strings.LastIndex(s[:closeAt], "\n") + 1
	if strings.TrimSpace(s[lineStart:closeAt]) == "" {
		// Multi-line list: append a line with the same indent as the previous
		// entry, keeping the closing bracket on its own line.
		indent := "  "
		if lineStart > 0 {
			prevEnd := lineStart - 1
			prevStart := strings.LastIndex(s[:prevEnd], "\n") + 1
			prev := s[prevStart:prevEnd]
			if n := len(prev) - len(strings.TrimLeft(prev, " \t")); n > 0 {
				indent = prev[:n]
			}
		}
		s = s[:lineStart] + indent + "'" + component + "',\n" + s[lineStart:]
	} else {
		s = s[:closeAt] + ",'" + component + "'" + s[closeAt:]
	}
	return os.WriteFile(testPath, []byte(s), 0o644)
}

func exportNameFromID(id string) string {
	var b strings.Builder
	upper := true
	for _, r := range id {
		if r == '_' || r == '-' {
			upper = true
			continue
		}
		if upper {
			if r >= 'a' && r <= 'z' {
				b.WriteByte(byte(r - 'a' + 'A'))
			} else {
				b.WriteRune(r)
			}
			upper = false
		} else {
			b.WriteRune(r)
		}
	}
	b.WriteString("Page")
	return b.String()
}
