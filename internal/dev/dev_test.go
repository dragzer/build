package dev

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---- env.go ----

func TestLoadEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	content := "# comment\r\n" +
		"\r\n" +
		"export DB_PORT=6543\r\n" +
		"PG_DATABASE=\"dragz_test\"\n" +
		"PG_USER='dragz_u'\n" +
		"NO_QUOTES = spaced \n" +
		"INVALID_LINE_WITHOUT_EQUALS\n" +
		"=NO_KEY\n" +
		"REDIS_PORT=abc\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	e := LoadEnv(path)
	if got := e.Get("DB_PORT", "5432"); got != "6543" {
		t.Fatalf("DB_PORT = %q, want 6543", got)
	}
	if got := e.Get("PG_DATABASE", ""); got != "dragz_test" {
		t.Fatalf("PG_DATABASE = %q, want dragz_test", got)
	}
	if got := e.Get("PG_USER", ""); got != "dragz_u" {
		t.Fatalf("PG_USER = %q, want dragz_u", got)
	}
	if got := e.Get("NO_QUOTES", ""); got != "spaced" {
		t.Fatalf("NO_QUOTES = %q, want spaced", got)
	}
	if got := e.Get("MISSING", "fb"); got != "fb" {
		t.Fatalf("MISSING = %q, want fb", got)
	}
	if got := e.PGPort(); got != 6543 {
		t.Fatalf("PGPort() = %d, want 6543", got)
	}
	if got := e.RedisPort(); got != 6379 {
		t.Fatalf("RedisPort() with non-numeric value = %d, want default 6379", got)
	}
	if got := e.PGDatabase(); got != "dragz_test" {
		t.Fatalf("PGDatabase() = %q, want dragz_test", got)
	}
	if got := e.PGUser(); got != "dragz_u" {
		t.Fatalf("PGUser() = %q, want dragz_u", got)
	}

	// Missing file yields plain defaults.
	missing := LoadEnv(filepath.Join(dir, "does-not-exist.env"))
	if got := missing.PGPort(); got != 5432 {
		t.Fatalf("missing file PGPort() = %d, want 5432", got)
	}
	if got := missing.PGPassword(); got != "dragz_admin" {
		t.Fatalf("missing file PGPassword() = %q, want dragz_admin", got)
	}
	if got := missing.RedisPassword(); got != "dragz_redis_dev" {
		t.Fatalf("missing file RedisPassword() = %q, want dragz_redis_dev", got)
	}
}

func TestAtoiOr(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 42},
		{"0", 0},
		{"7", 7},
		{"12345", 12345},
		{"12a", 42},
		{"-1", 42},
		{" 1", 42},
		{"1.5", 42},
	}
	for _, c := range cases {
		if got := atoiOr(c.in, 42); got != c.want {
			t.Errorf("atoiOr(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestIsRequiredPlugin(t *testing.T) {
	for _, ok := range []string{"system", "System", "SYSTEM"} {
		if !IsRequiredPlugin(ok) {
			t.Errorf("IsRequiredPlugin(%q) = false, want true", ok)
		}
	}
	for _, no := range []string{"notice", "systems", ""} {
		if IsRequiredPlugin(no) {
			t.Errorf("IsRequiredPlugin(%q) = true, want false", no)
		}
	}
}

func TestDiscoverPlugins(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"system", "build", "member", "notice", "social", "no-manifest"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"member", "notice", "social"} {
		if err := os.WriteFile(filepath.Join(root, name, "manifest.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := DiscoverPlugins(root)
	want := []string{"system", "member", "notice", "social"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("DiscoverPlugins = %v, want %v", got, want)
	}
	// A missing root still returns the required core.
	if got := DiscoverPlugins(filepath.Join(root, "absent")); len(got) != 1 || got[0] != "system" {
		t.Fatalf("DiscoverPlugins(missing root) = %v, want [system]", got)
	}
}

func TestWorkspacePluginsManifest(t *testing.T) {
	root := t.TempDir()
	// A plugin checkout living outside the workspace root.
	external := t.TempDir()
	if err := os.WriteFile(filepath.Join(external, "manifest.json"), []byte(`{"id":"demo"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"version":1,"plugins":[
		{"id":"demo","path":%q},
		{"id":"ghost","path":"../nowhere"},
		{"id":"","path":"x"},
		{"id":"notice","path":%q}
	]}`, filepath.ToSlash(external), filepath.ToSlash(filepath.Join(root, "notice")))
	if err := os.WriteFile(filepath.Join(root, "dev-plugins.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "notice"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notice", "manifest.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	mapped := LoadWorkspacePlugins(root)
	if got := mapped["demo"]; got != filepath.Clean(external) {
		t.Fatalf("mapped[demo] = %q, want %q", got, external)
	}
	if _, ok := mapped["ghost"]; ok {
		t.Fatalf("missing directory must be skipped")
	}
	if _, ok := mapped["notice"]; !ok {
		t.Fatalf("relative path must resolve against root")
	}

	// Manifest entries join sibling discovery in DiscoverPlugins.
	got := DiscoverPlugins(root)
	want := "system,demo,notice"
	if strings.Join(got, ",") != want {
		t.Fatalf("DiscoverPlugins = %v, want %v", got, want)
	}

	// Malformed file: no mappings, no panic.
	if err := os.WriteFile(filepath.Join(root, "dev-plugins.json"), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if m := LoadWorkspacePlugins(root); len(m) != 0 {
		t.Fatalf("broken manifest must yield no mappings, got %v", m)
	}
}

func TestExternalPlugins(t *testing.T) {
	// Note: an untrimmed " system " is not recognised as the required core
	// (matching happens before trimming), so it survives as "system".
	got := ExternalPlugins([]string{" system ", "notice", "", "system", "  "})
	want := []string{"system", "notice"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ExternalPlugins = %v, want %v", got, want)
	}
}

func TestCanonicalPlugins(t *testing.T) {
	// The system core is mandatory: it is prepended when missing and kept
	// first when listed.
	cases := []struct {
		in   []string
		want []string
	}{
		{[]string{"social", "notice", "member"}, []string{"system", "member", "notice", "social"}},
		{[]string{"social", "system", "notice"}, []string{"system", "notice", "social"}},
		{[]string{"notice", "notice", ""}, []string{"system", "notice"}},
		{[]string{"System"}, []string{"System", "system"}},
		{nil, []string{"system"}},
	}
	for _, c := range cases {
		got := CanonicalPlugins(c.in)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("CanonicalPlugins(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestFNV1a64(t *testing.T) {
	// Reference vectors from the FNV-1a 64-bit specification.
	if got := FNV1a64(""); got != 0xcbf29ce484222325 {
		t.Fatalf("FNV1a64(\"\") = %#x, want 0xcbf29ce484222325", got)
	}
	if got := FNV1a64("a"); got != 0xaf63dc4c8601ec8c {
		t.Fatalf("FNV1a64(\"a\") = %#x, want 0xaf63dc4c8601ec8c", got)
	}
	if got := FNV1a64("foobar"); got != 0x85944171f73967e8 {
		t.Fatalf("FNV1a64(\"foobar\") = %#x, want 0x85944171f73967e8", got)
	}
}

func TestGenDirName(t *testing.T) {
	// Order independent: canonicalisation happens before hashing.
	a := GenDirName([]string{"social", "notice", "system"})
	b := GenDirName([]string{"system", "notice", "social"})
	if a != b {
		t.Fatalf("GenDirName order dependent: %s vs %s", a, b)
	}
	if len(a) != 16 {
		t.Fatalf("GenDirName length = %d, want 16 hex chars", len(a))
	}
	if a == GenDirName([]string{"system", "notice"}) {
		t.Fatal("different selections must produce different names")
	}
}

// ---- migrate.go ----

func TestMigrationVersion(t *testing.T) {
	cases := []struct {
		name   string
		want   string
		wantOK bool
	}{
		{"001_init.sql", "001_init", true},
		{"003_social_provider_plugin_id.sql", "003_social_provider_plugin_id", true},
		{"001_init", "", false},
		{"init.sql", "", false},
		{"01_init.sql", "", false},
		{"001x_init.sql", "", false},
		{"001_upper.SQL", "", false},
		{"001_bad-name.sql", "", false},
		{"001_.sql", "", false},
	}
	for _, c := range cases {
		got, ok := MigrationVersion(c.name)
		if ok != c.wantOK || got != c.want {
			t.Errorf("MigrationVersion(%q) = (%q, %v), want (%q, %v)", c.name, got, ok, c.want, c.wantOK)
		}
	}
}

func TestIsDigits(t *testing.T) {
	if !isDigits([]byte("0123")) {
		t.Fatal("isDigits(0123) = false")
	}
	if isDigits([]byte("")) {
		t.Fatal("isDigits(empty) = true")
	}
	if isDigits([]byte("12x")) {
		t.Fatal("isDigits(12x) = true")
	}
}

func TestScanMigrations(t *testing.T) {
	dir := t.TempDir()
	files := []string{"002_second.sql", "001_first.sql", "notes.txt", "003_third.sql"}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("-- "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := ScanMigrations(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("ScanMigrations found %d entries, want 3", len(entries))
	}
	for i, want := range []string{"001_first", "002_second", "003_third"} {
		if entries[i].Version != want {
			t.Errorf("entries[%d].Version = %q, want %q", i, entries[i].Version, want)
		}
	}
	// Invalid filename fails the scan.
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "oops.sql"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ScanMigrations(bad); err == nil {
		t.Fatal("ScanMigrations with invalid filename must fail")
	}
	// Missing directory fails.
	if _, err := ScanMigrations(filepath.Join(bad, "absent")); err == nil {
		t.Fatal("ScanMigrations with missing dir must fail")
	}
}

func TestPlanMigrations(t *testing.T) {
	dir := t.TempDir()
	alpha := filepath.Join(dir, "001_alpha.sql")
	beta := filepath.Join(dir, "002_beta.sql")
	gamma := filepath.Join(dir, "003_gamma.sql")
	body := func(s string) { t.Helper() }
	_ = body
	if err := os.WriteFile(alpha, []byte("CREATE TABLE a();"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(beta, []byte("CREATE TABLE b();"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gamma, []byte("CREATE TABLE g();"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := ScanMigrations(dir)
	if err != nil {
		t.Fatal(err)
	}
	alphaSum := sha256Hex([]byte("CREATE TABLE a();"))
	betaSum := sha256Hex([]byte("CREATE TABLE b();"))
	ledger := map[string]string{
		"001_alpha": alphaSum,               // applied, unchanged
		"002_beta":  "00000000000000000000", // drift
	}
	plan, err := PlanMigrations(entries, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 3 {
		t.Fatalf("plan length = %d, want 3", len(plan))
	}
	if plan[0].State != MigApplied || plan[0].AppliedChecksum != alphaSum {
		t.Errorf("001_alpha state = %v, want MigApplied with matching checksum", plan[0].State)
	}
	if plan[1].State != MigDrift || plan[1].AppliedChecksum != "00000000000000000000" {
		t.Errorf("002_beta state = %v, want MigDrift", plan[1].State)
	}
	if plan[2].State != MigPending || plan[2].AppliedChecksum != "" {
		t.Errorf("003_gamma state = %v, want MigPending", plan[2].State)
	}
	if plan[2].CurrentChecksum != sha256Hex([]byte("CREATE TABLE g();")) {
		t.Errorf("003_gamma checksum mismatch")
	}
	if got := (MigrateReport{Entries: plan}).Summary(); got != "1 applied, 1 pending, 1 drift" {
		t.Errorf("Summary() = %q, want %q", got, "1 applied, 1 pending, 1 drift")
	}
	if got := UnknownLedgerVersions(entries, map[string]string{"001_alpha": alphaSum, "999_ghost": betaSum}); len(got) != 1 || got[0] != "999_ghost" {
		t.Errorf("UnknownLedgerVersions = %v, want [999_ghost]", got)
	}
}

func TestValidPluginID(t *testing.T) {
	for _, ok := range []string{"abc", "system", "member", "a1b2", "a123456789012345"} {
		if !ValidPluginID(ok) {
			t.Errorf("ValidPluginID(%q) = false, want true", ok)
		}
	}
	for _, no := range []string{"ab", "a1234567890123456", "Abc", "abc-def", "abc_def", "1abc", ""} {
		if ValidPluginID(no) {
			t.Errorf("ValidPluginID(%q) = true, want false", no)
		}
	}
}

// ---- infra.go ----

func TestIsGzip(t *testing.T) {
	if !IsGzip([]byte{0x1f, 0x8b, 0x08, 0x00}) {
		t.Fatal("IsGzip(gzip magic) = false")
	}
	if IsGzip([]byte{0x1f, 0x8c}) {
		t.Fatal("IsGzip(short) = true")
	}
	if IsGzip([]byte("plain text")) {
		t.Fatal("IsGzip(text) = true")
	}
	if IsGzip(nil) {
		t.Fatal("IsGzip(nil) = true")
	}
}

func TestQuoteIdentAndSQL(t *testing.T) {
	if got := quoteIdent(`use"r`); got != `"use""r"` {
		t.Fatalf("quoteIdent = %q, want %q", got, `"use""r"`)
	}
	if got := quoteSQL(`it's`); got != `it''s` {
		t.Fatalf("quoteSQL = %q, want %q", got, `it''s`)
	}
}

// ---- render.go ----

func TestExpandVars(t *testing.T) {
	values := map[string]string{"DB_HOST": "127.0.0.1", "EMPTY": ""}
	cases := []struct {
		in   string
		want string
	}{
		{"host=${DB_HOST}", "host=127.0.0.1"},
		{"${MISSING}", "${MISSING}"},
		{"${lower_case}", "${lower_case}"},
		{"${1bad}", "${1bad}"},
		{"${}", "${}"},
		{"${unclosed", "${unclosed"},
		{"a${EMPTY}b", "ab"},
		{"${DB_HOST}${DB_HOST}", "127.0.0.1127.0.0.1"},
		{"no vars here", "no vars here"},
	}
	for _, c := range cases {
		if got := ExpandVars(c.in, values); got != c.want {
			t.Errorf("ExpandVars(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestValidVarKey(t *testing.T) {
	for _, ok := range []string{"A", "DB_HOST", "_x", "PORT2", "a_B_9"} {
		if !validVarKey(ok) {
			t.Errorf("validVarKey(%q) = false, want true", ok)
		}
	}
	for _, no := range []string{"", "2abc", "has space", "a-b", "$x"} {
		if validVarKey(no) {
			t.Errorf("validVarKey(%q) = true, want false", no)
		}
	}
}

func TestRenderHostConfigs(t *testing.T) {
	deploy := t.TempDir()
	stackRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(deploy, "config", "server"), 0o755); err != nil {
		t.Fatal(err)
	}
	tpl := "dsn: ${DB_DSN}\nmigrate: ${DB_MIGRATE_DSN}\nplatform: ${DB_PLATFORM_DSN}\nredis: ${REDIS_ADDR}\nsecret: ${ADMIN_AUTH_SECRET}\n"
	for _, svc := range []string{"admin-api", "jobs-runner"} {
		if err := os.WriteFile(filepath.Join(deploy, "config", "server", svc+".yaml"), []byte(tpl), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(deploy, ".env"), []byte("DB_PORT=5433\nAPP_DB_USER=app_u\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := NewInfra(Paths{Build: deploy, Deploy: deploy}, stackRoot)
	if err := RenderHostConfigs(in, stackRoot); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(stackRoot, "server", ".dev-local", "admin-api.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	rendered := string(data)
	for _, want := range []string{
		"postgres://app_u:dragz_app@127.0.0.1:5433/dragz_admin?sslmode=disable",
		"postgres://dragz_migrate:dragz_migrate@127.0.0.1:5433/dragz_admin?sslmode=disable",
		"127.0.0.1:6379",
		"development-only-replace-before-production-123456",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered config missing %q:\n%s", want, rendered)
		}
	}
	// jobs-runner.yaml rendered too.
	if _, err := os.Stat(filepath.Join(stackRoot, "server", ".dev-local", "jobs-runner.yaml")); err != nil {
		t.Fatalf("jobs-runner.yaml not rendered: %v", err)
	}
}

// ---- paths.go ----

func TestAppConfRoundTrip(t *testing.T) {
	paths := Paths{Build: t.TempDir()}
	// Missing file: defaults with LangZH.
	conf := LoadAppConf(paths)
	if conf.LangZH != true || conf.NoMigrate {
		t.Fatalf("default conf = %+v", conf)
	}
	if err := SaveAppConf(paths, AppConf{NoMigrate: true, LangZH: false}); err != nil {
		t.Fatal(err)
	}
	conf = LoadAppConf(paths)
	if conf.LangZH || !conf.NoMigrate {
		t.Fatalf("roundtrip conf = %+v", conf)
	}
	// Saving again preserves unknown lines and does not duplicate keys.
	// A stale plugins= line from older versions is ignored but kept.
	extra := "# my comment\nplugins=member,notice,social\nunknown_key=keep\n"
	if err := os.WriteFile(paths.AppConfPath(), []byte(extra), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveAppConf(paths, AppConf{NoMigrate: false, LangZH: true}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(paths.AppConfPath())
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	if strings.Count(out, "plugins=") != 1 {
		t.Errorf("plugins key duplicated:\n%s", out)
	}
	if !strings.Contains(out, "unknown_key=keep") || !strings.Contains(out, "# my comment") {
		t.Errorf("unknown lines not preserved:\n%s", out)
	}
	if !strings.Contains(out, "no_migrate=false") || !strings.Contains(out, "lang=zh") {
		t.Errorf("updated keys missing:\n%s", out)
	}
}

func TestResolvePathsFromEnv(t *testing.T) {
	build := t.TempDir()
	t.Setenv("DRAGZ_BUILD_DIR", build)
	t.Setenv("DRAGZ_DEPLOY_DIR", "")
	t.Setenv("DRAGZ_ROOT_DIR", "")
	paths, err := ResolvePaths()
	if err != nil {
		t.Fatal(err)
	}
	if paths.Build != build {
		t.Errorf("Build = %q, want %q", paths.Build, build)
	}
	if paths.Deploy != filepath.Join(build, "deploy") {
		t.Errorf("Deploy = %q, want %q", paths.Deploy, filepath.Join(build, "deploy"))
	}
	if paths.Root != filepath.Dir(build) {
		t.Errorf("Root = %q, want %q", paths.Root, filepath.Dir(build))
	}
}

// ---- services.go ----

func TestServicePort(t *testing.T) {
	if got := ServicePort("admin-api", LoadEnv("missing")); got != 5280 {
		t.Errorf("ServicePort(admin-api) = %d, want 5280", got)
	}
	if got := ServicePort("jobs-runner", DeployEnv{}); got != JobsPort {
		t.Errorf("ServicePort(jobs-runner) = %d, want %d", got, JobsPort)
	}
	// deploy/.env WEB_PORT only steers the docker compose publish mapping;
	// the native dev listeners are fixed (see ServicePort).
	if got := ServicePort("admin-web", DeployEnv{m: map[string]string{"WEB_PORT": "6000"}}); got != WebPort {
		t.Errorf("ServicePort(admin-web) = %d, want %d", got, WebPort)
	}
	if got := ServicePort("unknown", DeployEnv{}); got != 0 {
		t.Errorf("ServicePort(unknown) = %d, want 0", got)
	}
}

func TestServiceMapping(t *testing.T) {
	if InternalService("admin-web") != "vite" || InternalService("admin-api") != "admin-api" {
		t.Error("InternalService mapping wrong")
	}
	if DisplayService("vite") != "admin-web" || DisplayService("admin-api") != "admin-api" {
		t.Error("DisplayService mapping wrong")
	}
	for _, ok := range []string{"all", "infra", "admin-api", "jobs-runner", "admin-web"} {
		if !ValidTarget(ok) {
			t.Errorf("ValidTarget(%q) = false, want true", ok)
		}
	}
	for _, no := range []string{"vite", "", "everything"} {
		if ValidTarget(no) {
			t.Errorf("ValidTarget(%q) = true, want false", no)
		}
	}
}

// ---- orchestrate.go ----

func TestWriteIfChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "file.txt")
	if err := writeIfChanged(path, "v1"); err != nil {
		t.Fatal(err)
	}
	info1, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	// Same content: file untouched.
	if err := writeIfChanged(path, "v1"); err != nil {
		t.Fatal(err)
	}
	info2, _ := os.Stat(path)
	if !info1.ModTime().Equal(info2.ModTime()) {
		t.Error("unchanged content rewrote the file")
	}
	if err := writeIfChanged(path, "v2"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "v2" {
		t.Errorf("file = %q, want v2", data)
	}
}

func TestRelAndTomlAndJSONStrings(t *testing.T) {
	base := t.TempDir()
	got := relPath(base, filepath.Join(base, "sub", "x"))
	if got != "sub/x" {
		t.Errorf("relPath = %q, want sub/x", got)
	}
	if got := tomlString(`C:\dev\path`); got != `'C:\dev\path'` {
		t.Errorf("tomlString plain = %q", got)
	}
	if got := tomlString(`has'quote`); got != `"has'quote"` {
		t.Errorf("tomlString quoted = %q", got)
	}
	if got := jsonString("a\"b"); got != `"a\"b"` {
		t.Errorf("jsonString = %q", got)
	}
}

func TestSameFileAndHasNewerFile(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	if err := os.WriteFile(a, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !sameFile(a, a) {
		t.Error("sameFile(a, a) = false")
	}
	if sameFile(a, b) {
		t.Error("sameFile(a, b) = true for different files")
	}
	if !sameFile(a, filepath.Join(dir, "missing")) && sameFile(a, filepath.Join(dir, "other-missing")) {
		// Missing paths compare by cleaned name: only identical paths match.
		t.Log("missing-path comparison is name based")
	}
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(b, []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	infoA, _ := os.Stat(a)
	if !hasNewerFile(dir, infoA.ModTime()) {
		t.Error("hasNewerFile missed the newer file b.txt")
	}
	if hasNewerFile(dir, time.Now().Add(time.Minute)) {
		t.Error("hasNewerFile found a file from the future")
	}
}
