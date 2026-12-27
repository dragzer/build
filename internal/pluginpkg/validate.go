package pluginpkg

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
)

// ValidationIssue is one problem found by ValidatePluginDir.
type ValidationIssue struct {
	Path    string
	Message string
}

func (i ValidationIssue) String() string {
	if i.Path != "" {
		return i.Path + ": " + i.Message
	}
	return i.Message
}

var metaVersionPattern = regexp.MustCompile(`Version:\s*"([^"]+)"`)

// ValidatePluginDir runs the pre-assembly checks on an independent plugin
// directory: manifest schema + engine range against the target system,
// layout, forbidden files, path escapes, frontend pages and import prefixes.
// systemRoot is the target system checkout (required so validation uses that
// host's engine.json rather than CLI constants).
func ValidatePluginDir(pluginDir, systemRoot string) (Manifest, error) {
	if strings.TrimSpace(systemRoot) == "" {
		return Manifest{}, fmt.Errorf("validate: target system checkout is required (-system or DRAGZ_SYSTEM_DIR)")
	}
	engine, err := LoadEngineContract(systemRoot)
	if err != nil {
		return Manifest{}, err
	}
	return validatePluginDirWithEngine(pluginDir, engine, systemRoot)
}

func validatePluginDirWithEngine(pluginDir string, engine EngineContract, systemRoot string) (Manifest, error) {
	dir, err := filepath.Abs(pluginDir)
	if err != nil {
		return Manifest{}, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return Manifest{}, fmt.Errorf("validate: plugin dir: %w", err)
	}
	if !info.IsDir() {
		return Manifest{}, fmt.Errorf("validate: %s is not a directory", dir)
	}
	issues := collectPluginIssues(dir, engine, systemRoot)
	manifestPath := filepath.Join(dir, ManifestFileName)
	manifest, mErr := LoadManifestWithEngine(manifestPath, engine)
	if mErr != nil {
		issues = append([]ValidationIssue{{Path: ManifestFileName, Message: mErr.Error()}}, issues...)
	}
	if len(issues) > 0 {
		lines := make([]string, 0, len(issues))
		for _, issue := range issues {
			lines = append(lines, issue.String())
		}
		return manifest, fmt.Errorf("validate: %d issue(s) in %s:\n  - %s", len(issues), dir, strings.Join(lines, "\n  - "))
	}
	return manifest, nil
}

func collectPluginIssues(dir string, engine EngineContract, systemRoot string) []ValidationIssue {
	var issues []ValidationIssue
	add := func(path, msg string) {
		issues = append(issues, ValidationIssue{Path: path, Message: msg})
	}

	// The target system's contract must not be newer than this CLI supports.
	if engine.ManifestSchemaVersion != ManifestSchemaVersion {
		add("", fmt.Sprintf("target system manifestSchemaVersion=%d, CLI supports %d (upgrade dragzer-build)", engine.ManifestSchemaVersion, ManifestSchemaVersion))
	}

	// Symlinks escaping the plugin directory are a path-escape risk.
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink == 0 {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		target, err := os.Readlink(path)
		if err != nil {
			add(filepath.ToSlash(rel), "unreadable symlink")
			return nil
		}
		resolved := target
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(filepath.Dir(path), target)
		}
		relToDir, err := filepath.Rel(dir, resolved)
		if err != nil || relToDir == ".." || strings.HasPrefix(relToDir, ".."+string(os.PathSeparator)) || filepath.IsAbs(relToDir) {
			add(filepath.ToSlash(rel), fmt.Sprintf("symlink escapes plugin directory (%s)", target))
		}
		return nil
	})

	// Forbidden nested module/project manifests.
	if err := validatePackageTree(dir); err != nil {
		add("", err.Error())
	}

	// Backend layout.
	backendDir := filepath.Join(dir, BackendDirName)
	goFiles := 0
	if info, err := os.Stat(backendDir); err != nil || !info.IsDir() {
		add(BackendDirName, "backend/ directory is required")
	} else {
		_ = filepath.WalkDir(backendDir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if noiseDirs[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(d.Name(), ".go") && !strings.HasSuffix(d.Name(), "_test.go") {
				goFiles++
			}
			return nil
		})
		if goFiles == 0 {
			add(BackendDirName, "no Go source files found")
		}
	}

	// Manifest-dependent checks (best effort even when the manifest is broken).
	manifest, mErr := LoadManifestWithEngine(filepath.Join(dir, ManifestFileName), engine)
	if mErr == nil {
		layout := ResolveAdminFrontendLayout(dir)
		for _, component := range manifest.AdminComponents() {
			pageRel, err := componentToPageDir(component)
			if err != nil {
				add("manifest.json", err.Error())
				continue
			}
			if _, _, err := resolvePageSource(layout.PagesDir, pageRel); err != nil {
				add("frontend", fmt.Sprintf("missing page for component %q: %v", component, err))
			}
		}
		// Meta.Version must match manifest.version.
		if metaVersion, metaFile, ok := findMetaVersion(backendDir); ok && metaVersion != manifest.Version {
			rel, _ := filepath.Rel(dir, metaFile)
			add(filepath.ToSlash(rel), fmt.Sprintf("Meta.Version %q does not match manifest version %q", metaVersion, manifest.Version))
		}
		// Dependency cycles / missing dependsOnRepos are checked at lock time;
		// here we reject self-dependency and duplicate entries (Validate already
		// covers duplicates).
		for _, dep := range manifest.DependsOn {
			if dep == manifest.ID {
				add("manifest.json", "plugin lists itself in dependsOn")
			}
		}
		// Import prefixes.
		allowed := append([]string(nil), engine.AllowedImportPrefixes...)
		allowed = append(allowed, "dragz-admin/backend/plugins/"+manifest.ID)
		goRequires := map[string]bool{}
		for _, entry := range manifest.GoRequires {
			if at := strings.LastIndex(entry, "@"); at > 0 {
				goRequires[strings.TrimSpace(entry[:at])] = true
			}
		}
		hostMods := hostGoModules(systemRoot)
		if info, err := os.Stat(backendDir); err == nil && info.IsDir() {
			_ = filepath.WalkDir(backendDir, func(path string, d os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() {
					if noiseDirs[d.Name()] {
						return filepath.SkipDir
					}
					return nil
				}
				if !strings.HasSuffix(d.Name(), ".go") {
					return nil
				}
				rel, _ := filepath.Rel(dir, path)
				relSlash := filepath.ToSlash(rel)
				imports, impErr := parseGoImports(path)
				if impErr != nil {
					add(relSlash, fmt.Sprintf("parse imports: %v", impErr))
					return nil
				}
				for _, imp := range imports {
					if strings.HasPrefix(imp, "dragz-admin/backend/") {
						if !hasAnyPrefix(imp, allowed) {
							add(relSlash, fmt.Sprintf("import %q is not in the host allowedImportPrefixes", imp))
						}
						continue
					}
					first := imp
					if i := strings.Index(imp, "/"); i >= 0 {
						first = imp[:i]
					}
					if !strings.Contains(first, ".") {
						continue // standard library
					}
					// Third-party imports must be either provided by the host
					// go.mod (already compiled into the binary) or declared in
					// manifest.goRequires so assemble can verify/pin them.
					declared := false
					for mod := range goRequires {
						if imp == mod || strings.HasPrefix(imp, mod+"/") {
							declared = true
							break
						}
					}
					if !declared {
						for mod := range hostMods {
							if imp == mod || strings.HasPrefix(imp, mod+"/") {
								declared = true
								break
							}
						}
					}
					if !declared {
						add(relSlash, fmt.Sprintf("third-party import %q is neither in the host go.mod nor declared in manifest.goRequires", imp))
					}
				}
				return nil
			})
		}
	}
	return issues
}

func hasAnyPrefix(imp string, prefixes []string) bool {
	for _, p := range prefixes {
		if imp == p || strings.HasPrefix(imp, p+"/") || strings.HasPrefix(imp, p) {
			return true
		}
	}
	return false
}

func parseGoImports(path string) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	imports := make([]string, 0, len(f.Imports))
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		imports = append(imports, p)
	}
	return imports, nil
}

func findMetaVersion(backendDir string) (string, string, bool) {
	entries, err := os.ReadDir(backendDir)
	if err != nil {
		return "", "", false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		path := filepath.Join(backendDir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if m := metaVersionPattern.FindSubmatch(data); m != nil {
			return string(m[1]), path, true
		}
	}
	return "", "", false
}

// hostGoModules returns the module paths required by the target system's
// backend/go.mod. Plugins are compiled inside that module, so these packages
// are available without a manifest goRequires entry.
func hostGoModules(systemRoot string) map[string]bool {
	out := map[string]bool{}
	if strings.TrimSpace(systemRoot) == "" {
		return out
	}
	path := filepath.Join(systemRoot, "backend", "go.mod")
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	f, err := modfile.ParseLax(path, data, nil)
	if err != nil {
		return out
	}
	for _, r := range f.Require {
		out[r.Mod.Path] = true
	}
	return out
}
