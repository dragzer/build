package pluginpkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

// NewPluginOptions controls NewPlugin. The primary mode writes an independent
// plugin repository layout into Dir (manifest.json, server/, admin/).
// WithPlugins lists extra plugin ids to reference for local co-development;
// entries may be "id" or "id=SOURCE", where SOURCE is a local directory,
// file:// URI, Git repository URL, or .zip URL. Selected plugins are copied
// into sibling directories of Dir (when not already present) so the dev CLI
// discovers them and air/Vite hot-reload their files immediately.
// PluginSources supplies extra directories/URLs to search for plugin sources.
// Token is used for private remote repositories.
// InHost reproduces the legacy development scaffold inside a system checkout.
type NewPluginOptions struct {
	ID            string
	Name          string
	NameEN        string
	Description   string
	DescriptionEN string
	Dir           string
	WithFrontend  bool
	WithMigration bool
	WithPlugins   []string
	PluginSources []string
	Token         string
	InHost        bool
	Host          HostPaths
}

// NewPlugin scaffolds a new plugin and returns the created directory.
func NewPlugin(opts NewPluginOptions) (string, error) {
	id := strings.TrimSpace(opts.ID)
	if !ValidID(id) {
		return "", fmt.Errorf("invalid id %q (want ^[a-z][a-z0-9]{2,15}$)", id)
	}
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = titleFromID(id)
	}
	nameEN := strings.TrimSpace(opts.NameEN)
	if nameEN == "" {
		nameEN = titleFromID(id)
	}
	description := strings.TrimSpace(opts.Description)
	if description == "" {
		description = name + " plugin"
	}
	descriptionEN := strings.TrimSpace(opts.DescriptionEN)
	if descriptionEN == "" {
		descriptionEN = nameEN + " plugin"
	}
	if opts.InHost {
		return newPluginInHost(opts, id, name, nameEN, description, descriptionEN)
	}
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		dir = id
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if entries, err := os.ReadDir(abs); err == nil && len(entries) > 0 {
		return "", fmt.Errorf("target directory %s is not empty", abs)
	} else if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", err
	}
	table := id + "_item"
	pageCode := id + "_page"
	component := "/" + id + "/index"
	exportName := exportNameFromID(id)

	manifest := Manifest{
		ManifestSchemaVersion: 1,
		ID:                    id,
		Name:                  name,
		NameEN:                nameEN,
		Version:               "0.1.0",
		Description:           description,
		DescriptionEN:         descriptionEN,
		DependsOn:             []string{"system"},
		EngineRange:           DefaultEngineRange,
		Components:            []string{component},
		Frontends: &Frontends{
			Admin: &TargetComponents{Components: []string{component}},
		},
	}
	if err := WriteManifest(filepath.Join(abs, ManifestFileName), manifest); err != nil {
		return "", err
	}

	backendDir := filepath.Join(abs, ServerDirName)
	if err := os.MkdirAll(backendDir, 0o755); err != nil {
		return "", err
	}
	pluginSrc := renderPluginGo(id, name, pageCode, component, table, opts.WithMigration)
	if err := os.WriteFile(filepath.Join(backendDir, "plugin.go"), []byte(pluginSrc), 0o644); err != nil {
		return "", err
	}
	if opts.WithMigration {
		migDir := filepath.Join(backendDir, "migrations")
		if err := os.MkdirAll(migDir, 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(migDir, "001_init.sql"), []byte(bootstrapMigrationSQL(id, table)), 0o644); err != nil {
			return "", err
		}
	}

	if opts.WithFrontend {
		pageDir := filepath.Join(abs, "admin", "pages", id)
		if err := os.MkdirAll(pageDir, 0o755); err != nil {
			return "", err
		}
		page := fmt.Sprintf(`import { Typography } from "antd";
import { useTranslation } from "react-i18next";
import { Page } from "@/components/Page";

/** Scaffolded by dzb new-plugin — replace with real UI. */
export function %s() {
  const { t } = useTranslation();
  return (
    <Page title={t("pages.%s.title")}>
      <Typography.Paragraph>{t("pages.%s.intro")}</Typography.Paragraph>
    </Page>
  );
}
`, exportName, id, id)
		if err := os.WriteFile(filepath.Join(pageDir, "index.tsx"), []byte(page), 0o644); err != nil {
			return "", err
		}
		locDir := filepath.Join(abs, "admin", "locales")
		if err := os.MkdirAll(locDir, 0o755); err != nil {
			return "", err
		}
		zh := fmt.Sprintf("{\n  \"pages\": {\n    \"%s\": {\n      \"title\": %q,\n      \"intro\": %q\n    }\n  }\n}\n", id, name, name+" 插件页面（由 dzb 生成）")
		en := fmt.Sprintf("{\n  \"pages\": {\n    \"%s\": {\n      \"title\": %q,\n      \"intro\": %q\n    }\n  }\n}\n", id, titleFromID(id), titleFromID(id)+" plugin page (scaffolded by dzb)")
		if err := os.WriteFile(filepath.Join(locDir, "zh.json"), []byte(zh), 0o644); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(locDir, "en.json"), []byte(en), 0o644); err != nil {
			return "", err
		}
		entries := []PageMapEntry{{Component: component, Module: id, Export: exportName}}
		if err := writePageMapFile(filepath.Join(abs, "admin", "page-map.json"), entries); err != nil {
			return "", err
		}
	}
	if err := writeDevWorkspaceFiles(abs, manifest.DependsOn, opts.WithPlugins, opts.PluginSources, opts.Token); err != nil {
		return "", err
	}
	return abs, nil
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// copySkipDirs are never copied into a sibling development checkout.
var copySkipDirs = map[string]bool{
	".git":             true,
	".dragz-work":      true,
	"node_modules":     true,
	".air-admin-api":   true,
	".air-jobs-runner": true,
	".dev-local":       true,
	"dist":             true,
	"tmp":              true,
	"bin":              true,
}

// copyPluginTree copies a plugin source checkout into dst, excluding VCS and
// generated state. Existing dst directories are never overwritten.
func copyPluginTree(src, dst string) error {
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	absDst, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	if absSrc == absDst {
		return nil
	}
	return filepath.WalkDir(absSrc, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(absSrc, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(absDst, 0o755)
		}
		if d.IsDir() && copySkipDirs[d.Name()] {
			return filepath.SkipDir
		}
		target := filepath.Join(absDst, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
}

// writeDevWorkspaceFiles seeds the local co-development files of a freshly
// scaffolded plugin repository: a .gitignore covering .dragz-work/ (matching
// the official plugin repos) and .dragz-work/dev-plugins.json, which records
// where each dependency plugin lives locally. Selected plugins are copied into
// sibling directories of repoDir so the dev CLI discovers them automatically
// and air/Vite hot-reload their files; .gitignore stays untouched for siblings
// because they live outside the new plugin's git worktree.
func writeDevWorkspaceFiles(repoDir string, dependsOn, withPlugins, sources []string, token string) error {
	// .gitignore: keep parity with the official plugin repos.
	gitignore := filepath.Join(repoDir, ".gitignore")
	data, err := os.ReadFile(gitignore)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	content := string(data)
	if !strings.Contains(content, ".dragz-work/") {
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		content += ".dragz-work/\n"
		if err := os.WriteFile(gitignore, []byte(content), 0o644); err != nil {
			return err
		}
	}

	// Collect dependency ids: manifest dependsOn first, then -with-plugins.
	// Entries of -with-plugins may carry an explicit "id=path" source.
	var ids []string
	explicit := map[string]string{}
	seen := map[string]bool{}
	for _, raw := range append(append([]string{}, dependsOn...), withPlugins...) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		id, src, hasSrc := strings.Cut(raw, "=")
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		if hasSrc {
			explicit[id] = strings.TrimSpace(src)
		}
	}

	// Resolve each id against sibling checkouts of the repo directory, then
	// explicit sources and -plugin-source directories. Copies land next to
	// repoDir so dev's DiscoverPlugins and air/Vite watch them directly.
	type entry struct {
		ID       string `json:"id"`
		Path     string `json:"path,omitempty"`
		Repo     string `json:"repo,omitempty"`
		Resolved bool   `json:"resolved"`
	}
	plugins := make([]entry, 0, len(ids))
	missing := []string{}
	copied := []string{}
	parent := filepath.Dir(repoDir)
	lockRefs := pluginLockRefs(parent)
	for _, id := range ids {
		e := entry{ID: id, Resolved: false}
		sibling := filepath.Join(parent, id)
		if !dirExists(sibling) {
			src, cleanup, err := resolvePluginSource(id, parent, explicit[id], sources, lockRefs[id], token)
			if err != nil {
				return err
			}
			if src != "" {
				if err := copyPluginTree(src, sibling); err != nil {
					cleanup()
					return fmt.Errorf("copy plugin %s from %s: %w", id, src, err)
				}
				cleanup()
				copied = append(copied, id)
			}
		}
		if dirExists(sibling) {
			rel, err := filepath.Rel(repoDir, sibling)
			if err != nil {
				rel = sibling
			}
			e.Path = filepath.ToSlash(rel)
			e.Resolved = true
		} else {
			missing = append(missing, id)
		}
		plugins = append(plugins, e)
	}

	doc := struct {
		Version int     `json:"version"`
		Plugins []entry `json:"plugins"`
	}{Version: 1, Plugins: plugins}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	workDir := filepath.Join(repoDir, ".dragz-work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(workDir, "dev-plugins.json"), append(out, '\n'), 0o644); err != nil {
		return err
	}
	if len(copied) > 0 {
		fmt.Fprintf(os.Stderr, "new-plugin: copied sibling plugin checkout(s): %s\n", strings.Join(copied, ", "))
	}
	if len(missing) > 0 {
		fmt.Fprintf(os.Stderr,
			"new-plugin: note — no local checkout found for %s (recorded as unresolved in .dragz-work/dev-plugins.json; pass -with-plugins id=path or -plugin-source to copy them next to %s)\n",
			strings.Join(missing, ", "), filepath.Base(repoDir))
	}
	return nil
}

// pluginLockRefs walks up from start looking for release.lock.json and returns
// pinned refs keyed by plugin id (plus "system"). Remote sources use these
// refs when the URL does not carry an explicit ref.
func pluginLockRefs(start string) map[string]string {
	refs := map[string]string{}
	dir := start
	for i := 0; i < 8; i++ {
		data, err := os.ReadFile(filepath.Join(dir, "release.lock.json"))
		if err == nil {
			var lock LockFile
			if json.Unmarshal(data, &lock) == nil {
				for _, p := range lock.Plugins {
					if p.Ref != "" {
						refs[p.ID] = p.Ref
					}
				}
				if lock.System.Ref != "" {
					refs["system"] = lock.System.Ref
				}
			}
			return refs
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return refs
}

// looksLikeRepoURL reports whether raw should be treated as a remote source:
// http(s) URL, git SSH URL, or host/owner/repo shorthand.
func looksLikeRepoURL(raw string) bool {
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "git@") {
		return true
	}
	first, _, _ := strings.Cut(raw, "/")
	return isHostLike(first)
}

func fileURIPath(raw string) (string, error) {
	p := strings.TrimPrefix(raw, "file://")
	if strings.HasPrefix(p, "localhost/") {
		p = strings.TrimPrefix(p, "localhost")
	}
	if runtime.GOOS == "windows" {
		p = strings.TrimPrefix(p, "/")
	}
	p = filepath.FromSlash(p)
	return filepath.Clean(p), nil
}

func absDir(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// expandSourceRoot turns a -plugin-source root into a plugin-specific source.
// Organisation URLs gain "/<id>"; a URL already naming the repo or a .zip is
// left intact; local roots gain the id as a subdirectory.
func expandSourceRoot(id, base string) string {
	if strings.HasPrefix(base, "file://") || looksLikeRepoURL(base) {
		trimmed := strings.TrimRight(base, "/")
		_, last, _ := strings.Cut(strings.TrimRight(trimmed, "?"), "/")
		if last == id || strings.HasSuffix(last, ".zip") {
			return trimmed
		}
		return trimmed + "/" + id
	}
	return filepath.Join(base, id)
}

// resolvePluginSource resolves a plugin checkout from an explicit source,
// -plugin-source roots, or a sibling directory. Remote sources are downloaded
// into a temporary directory whose cleanup is returned to the caller.
func resolvePluginSource(id, parent, explicit string, sources []string, lockRef, token string) (string, func(), error) {
	noop := func() {}
	if explicit != "" {
		src, cleanup, err := loadPluginSource(id, explicit, lockRef, token)
		if err != nil {
			return "", noop, err
		}
		if src != "" {
			return src, cleanup, nil
		}
	}
	for _, s := range sources {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		src, cleanup, err := loadPluginSource(id, expandSourceRoot(id, s), lockRef, token)
		if err != nil {
			return "", noop, err
		}
		if src != "" {
			return src, cleanup, nil
		}
	}
	if sibling := filepath.Join(parent, id); dirExists(sibling) {
		return absDir(sibling), noop, nil
	}
	return "", noop, nil
}

// loadPluginSource materialises a local directory, file:// URI, Git repository
// URL, or .zip URL into a local plugin directory. Remote downloads are pinned
// to the URL's ref when present, otherwise to the release.lock.json ref.
func loadPluginSource(id, raw, lockRef, token string) (string, func(), error) {
	noop := func() {}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", noop, nil
	}
	if strings.HasPrefix(raw, "file://") {
		p, err := fileURIPath(raw)
		if err != nil {
			return "", noop, err
		}
		if dirExists(p) {
			return absDir(p), noop, nil
		}
		return "", noop, nil
	}
	if !looksLikeRepoURL(raw) {
		if dirExists(raw) {
			return absDir(raw), noop, nil
		}
		return "", noop, nil
	}

	tmp, err := os.MkdirTemp("", "dzb-plugin-src-*")
	if err != nil {
		return "", noop, err
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }
	zipPath := filepath.Join(tmp, "source.zip")
	if strings.HasSuffix(strings.SplitN(raw, "?", 2)[0], ".zip") {
		if err := downloadPluginZip(raw, token, zipPath); err != nil {
			cleanup()
			return "", noop, fmt.Errorf("plugin %s source %q: %w", id, raw, err)
		}
	} else {
		repo, err := ParseRepoRef(raw, "")
		if err != nil {
			cleanup()
			return "", noop, fmt.Errorf("plugin %s source %q: %w", id, raw, err)
		}
		if repo.Ref == "" && lockRef != "" {
			if !validRepoRef(lockRef) {
				cleanup()
				return "", noop, fmt.Errorf("plugin %s: invalid lock ref %q", id, lockRef)
			}
			repo.Ref = lockRef
		}
		if err := DownloadRepoArchive(context.Background(), repo, token, zipPath); err != nil {
			cleanup()
			return "", noop, fmt.Errorf("plugin %s source %q: %w", id, raw, err)
		}
	}
	root, err := unzipPlugin(zipPath, tmp, "")
	if err != nil {
		cleanup()
		return "", noop, fmt.Errorf("plugin %s source %q: %w", id, raw, err)
	}
	return root, cleanup, nil
}

func downloadPluginZip(raw, token, dest string) error {
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(f, resp.Body)
	return err
}

func newPluginInHost(opts NewPluginOptions, id, name, nameEN, description, descriptionEN string) (string, error) {
	backendRoot := opts.Host.BackendRoot
	repoRoot := opts.Host.RepoRoot
	if backendRoot == "" {
		var err error
		host, err2 := ResolveHostPaths("")
		if err2 != nil {
			return "", err2
		}
		backendRoot, repoRoot = host.BackendRoot, host.RepoRoot
		_ = err
	}
	pluginDir := filepath.Join(backendRoot, "plugins", id)
	if _, err := os.Stat(pluginDir); err == nil {
		return "", fmt.Errorf("plugin directory already exists: %s", pluginDir)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		return "", err
	}
	table := id + "_item"
	pageCode := id + "_page"
	component := "/" + id + "/index"
	exportName := exportNameFromID(id)
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.go"), []byte(renderPluginGo(id, name, pageCode, component, table, opts.WithMigration)), 0o644); err != nil {
		return "", err
	}
	manifest := Manifest{
		ManifestSchemaVersion: 1,
		ID:                    id,
		Name:                  name,
		NameEN:                nameEN,
		Version:               "0.1.0",
		Description:           description,
		DescriptionEN:         descriptionEN,
		DependsOn:             []string{"system"},
		EngineRange:           DefaultEngineRange,
		Components:            []string{component},
	}
	if err := WriteManifest(filepath.Join(pluginDir, ManifestFileName), manifest); err != nil {
		return "", err
	}
	if opts.WithMigration {
		migDir := filepath.Join(pluginDir, "migrations")
		if err := os.MkdirAll(migDir, 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(migDir, "001_init.sql"), []byte(bootstrapMigrationSQL(id, table)), 0o644); err != nil {
			return "", err
		}
	}
	if err := PatchAllGo(filepath.Join(backendRoot, "plugins", "all", "all.go"), id); err != nil {
		return "", err
	}
	if opts.WithFrontend {
		pageDir := filepath.Join(repoRoot, "admin", "src", "pages", id)
		if err := os.MkdirAll(pageDir, 0o755); err != nil {
			return "", err
		}
		page := fmt.Sprintf(`import { Typography } from "antd";
import { useTranslation } from "react-i18next";
import { Page } from "@/components/Page";

/** Scaffolded by dzb new-plugin — replace with real UI. */
export function %s() {
  const { t } = useTranslation();
  return (
    <Page title={t("pages.%s.title")}>
      <Typography.Paragraph>{t("pages.%s.intro")}</Typography.Paragraph>
    </Page>
  );
}
`, exportName, id, id)
		if err := os.WriteFile(filepath.Join(pageDir, "index.tsx"), []byte(page), 0o644); err != nil {
			return "", err
		}
		if err := PatchPageMap(
			filepath.Join(repoRoot, "admin", "src", "router", "page-map.tsx"),
			filepath.Join(repoRoot, "admin", "src", "router", "page-map.test.tsx"),
			component, id, exportName,
		); err != nil {
			return "", err
		}
		for _, loc := range []struct{ file, title, intro string }{
			{"zh.json", name, name + " 插件页面（由 dzb 生成）"},
			{"en.json", titleFromID(id), titleFromID(id) + " plugin page (scaffolded by dzb)"},
		} {
			locPath := filepath.Join(repoRoot, "admin", "src", "locales", loc.file)
			raw, err := os.ReadFile(locPath)
			if err != nil {
				return "", err
			}
			s := strings.ReplaceAll(string(raw), "\r\n", "\n")
			keyBlock := fmt.Sprintf("    \"%s\": {\n      \"title\": %q,\n      \"intro\": %q\n    }", id, loc.title, loc.intro)
			if strings.Contains(s, `"`+id+`": {`) {
				continue
			}
			marker := `"dashboard": {`
			if i := strings.Index(s, marker); i >= 0 {
				rest := s[i:]
				closeIdx := strings.Index(rest, "\n    },\n")
				if closeIdx < 0 {
					return "", fmt.Errorf("%s: cannot find end of pages.dashboard", loc.file)
				}
				insertAt := i + closeIdx + len("\n    },\n")
				s = s[:insertAt] + keyBlock + ",\n" + s[insertAt:]
			} else if j := strings.Index(s, `"pages": {`); j >= 0 {
				insertAt := j + len(`"pages": {`)
				s = s[:insertAt] + "\n" + keyBlock + "," + s[insertAt:]
			} else {
				return "", fmt.Errorf("%s: cannot find pages object", loc.file)
			}
			if err := os.WriteFile(locPath, []byte(s), 0o644); err != nil {
				return "", err
			}
		}
	}
	return pluginDir, nil
}

func bootstrapMigrationSQL(id, table string) string {
	return fmt.Sprintf(`-- %s bootstrap table.
-- Plugin enable requires the host multitenant schema. app_rls_bypass,
-- app_current_tenant_id, and app_fill_tenant_id are installed by the core
-- multitenant migration; this file does not create them.
CREATE TABLE IF NOT EXISTS %s (
  id BIGSERIAL PRIMARY KEY,
  tenant_id BIGINT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
ALTER TABLE %s ENABLE ROW LEVEL SECURITY;
ALTER TABLE %s FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON %s;
CREATE POLICY tenant_isolation ON %s
  USING (app_rls_bypass() OR tenant_id = app_current_tenant_id())
  WITH CHECK (app_rls_bypass() OR tenant_id = app_current_tenant_id());
DROP TRIGGER IF EXISTS trg_fill_tenant_id ON %s;
CREATE TRIGGER trg_fill_tenant_id BEFORE INSERT ON %s
  FOR EACH ROW EXECUTE FUNCTION app_fill_tenant_id();
`, id, table, table, table, table, table, table, table)
}

func titleFromID(id string) string {
	var b strings.Builder
	upper := true
	for _, r := range id {
		if r == '_' || r == '-' {
			upper = true
			continue
		}
		if upper {
			b.WriteRune(unicode.ToUpper(r))
			upper = false
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func renderPluginGo(id, name, pageCode, component, table string, withMigration bool) string {
	var b strings.Builder
	b.WriteString("// Code generated by dzb new-plugin; edit as needed.\n")
	b.WriteString("package " + id + "\n\n")
	if withMigration {
		b.WriteString("import (\n")
		b.WriteString("\t\"embed\"\n")
		b.WriteString("\t\"io/fs\"\n")
		b.WriteString("\t\"net/http\"\n")
		b.WriteString("\t\"path\"\n")
		b.WriteString("\t\"strings\"\n\n")
		b.WriteString("\t\"dragz-admin/server/internal/app\"\n")
		b.WriteString("\t\"dragz-admin/server/internal/plugin\"\n")
		b.WriteString(")\n\n")
		b.WriteString("//go:embed migrations/*.sql\nvar migrationFS embed.FS\n\n")
	} else {
		b.WriteString("import (\n")
		b.WriteString("\t\"net/http\"\n\n")
		b.WriteString("\t\"dragz-admin/server/internal/app\"\n")
		b.WriteString("\t\"dragz-admin/server/internal/plugin\"\n")
		b.WriteString(")\n\n")
	}
	b.WriteString("// Plugin implements plugin.Plugin")
	if withMigration {
		b.WriteString(" and plugin.Migrator")
	}
	b.WriteString(".\ntype Plugin struct{}\n\n")
	b.WriteString("func (Plugin) Meta() plugin.Meta {\n")
	b.WriteString("\treturn plugin.Meta{\n")
	b.WriteString(fmt.Sprintf("\t\tID:          %q,\n", id))
	b.WriteString(fmt.Sprintf("\t\tName:        %q,\n", name))
	b.WriteString("\t\tVersion:     \"0.1.0\",\n")
	b.WriteString(fmt.Sprintf("\t\tDescription: %q,\n", name+" plugin"))
	b.WriteString("\t\tDependsOn:   []string{\"system\"},\n")
	b.WriteString("\t\tOrder:       100,\n")
	b.WriteString("\t\tBuiltin:     false,\n")
	b.WriteString("\t\tMenus: []plugin.Menu{{\n")
	b.WriteString(fmt.Sprintf("\t\t\tCode:      %q,\n", pageCode))
	b.WriteString(fmt.Sprintf("\t\t\tName:      %q,\n", name))
	b.WriteString(fmt.Sprintf("\t\t\tRoutePath: %q,\n", "/"+id))
	b.WriteString(fmt.Sprintf("\t\t\tComponent: %q,\n", component))
	b.WriteString("\t\t\tIcon:      \"lucide:box\",\n")
	b.WriteString("\t\t\tSort:      900,\n")
	b.WriteString("\t\t}},\n")
	if withMigration {
		b.WriteString(fmt.Sprintf("\t\tDropTables: []string{%q},\n", table))
	}
	b.WriteString("\t}\n}\n\n")
	b.WriteString("func (Plugin) Routes() []plugin.Route {\n")
	b.WriteString("\treturn []plugin.Route{{\n")
	b.WriteString("\t\tMethod:     http.MethodGet,\n")
	b.WriteString(fmt.Sprintf("\t\tPath:       %q,\n", "/api/"+id+"/ping"))
	b.WriteString(fmt.Sprintf("\t\tPermission: %q,\n", id+":ping"))
	b.WriteString(fmt.Sprintf("\t\tMenuCode:   %q,\n", pageCode))
	b.WriteString("\t\tMenuName:   \"连通性检查\",\n")
	b.WriteString("\t\tHandler:    pingHandler,\n")
	b.WriteString("\t}}\n}\n\n")
	if withMigration {
		b.WriteString(`func (Plugin) Migrations() []plugin.Migration {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		panic("` + id + `: read embedded migrations: " + err.Error())
	}
	migrations := make([]plugin.Migration, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		base := strings.TrimSuffix(entry.Name(), ".sql")
		version, migName, found := strings.Cut(base, "_")
		if !found || version == "" {
			panic("` + id + `: migration " + entry.Name() + " must be named <version>_<name>.sql")
		}
		body, err := migrationFS.ReadFile(path.Join("migrations", entry.Name()))
		if err != nil {
			panic("` + id + `: read migration " + entry.Name() + ": " + err.Error())
		}
		migrations = append(migrations, plugin.Migration{Version: version, Name: migName, SQL: string(body)})
	}
	return migrations
}

`)
	}
	b.WriteString(`func pingHandler(*app.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(` + "`" + `{"code":0,"message":"ok","data":{"pong":true,"plugin":"` + id + `"}}` + "`" + `))
	}
}
`)
	return b.String()
}
