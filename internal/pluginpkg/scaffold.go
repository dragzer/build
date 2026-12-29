package pluginpkg

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// NewPluginOptions controls NewPlugin. The primary mode writes an independent
// plugin repository layout into Dir (manifest.json, server/, admin/).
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
	return abs, nil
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
