// Command dzb is the standalone build CLI for the dragzer repository
// family. It assembles plugin repositories into a system checkout, validates
// plugin repositories, packs delivery zips, scaffolds new plugins, checks
// contracts/locks, and generates/compares per-edition OpenAPI golden files.
//
// It never imports the host module; it talks to a system checkout through
// files (server/contracts/*.json, plugins/all/all.go, page-map.tsx, ...).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/dragzer/build/internal/pluginpkg"
)

// buildVersion is injected by release builds via -ldflags -X main.buildVersion=...
var buildVersion = ""

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	var err error
	switch cmd {
	case "staging":
		err = cmdStaging(args)
	case "assemble":
		err = cmdAssemble(args)
	case "devgen":
		err = cmdDevGen(args)
	case "devbuild":
		err = cmdDevBuild(args)
	case "local":
		err = cmdLocal("local", args)
	case "wsl":
		err = cmdWSL(args)
	case "validate":
		err = cmdValidate(args)
	case "pack":
		err = cmdPack(args)
	case "new-plugin":
		err = cmdNewPlugin(args)
	case "doctor":
		err = cmdDoctor(args)
	case "version-check":
		err = cmdVersionCheck(args)
	case "lock":
		err = cmdLock(args)
	case "settle":
		err = cmdSettle(args)
	case "gen-openapi":
		err = cmdGenOpenAPI(args)
	case "edition":
		err = cmdEdition(args)
	case "version", "--version", "-v":
		v := pluginpkg.EngineVersion
		if buildVersion != "" {
			v += " (" + buildVersion + ")"
		}
		fmt.Println("dzb", v)
		return
	case "help", "--help", "-h":
		usage()
		return
	default:
		// Bare dev verbs resolve to the platform default mode: wsl on
		// Windows, local elsewhere.
		if DevVerbs[cmd] {
			if runtime.GOOS == "windows" {
				err = cmdWSL(append([]string{cmd}, args...))
			} else {
				err = cmdLocal("local", append([]string{cmd}, args...))
			}
			break
		}
		fmt.Fprintf(os.Stderr, "dzb: unknown command %q\n", cmd)
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "dzb %s: %v\n", cmd, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: dzb <command> [flags]

commands:
  staging        create a clean staging tree from a system checkout
  assemble       assemble plugin sources into a system/staging tree
  devgen         generate patched host files + go overlay for zero-copy dev
  devbuild       refresh devgen output and run go build with the overlay
  local          run the local dev stack (postgres/redis + air/Vite); bare "dzb local" opens the panel
  wsl            Windows-only: forward local into WSL (default mode on Windows)
  validate       pre-check an independent plugin repository
  pack           build a delivery zip from a plugin repository (or host tree)
  new-plugin     scaffold a new independent plugin repository
  doctor         check contracts, edition/lock integrity and plugin dependencies
  version-check  check manifest/Meta/engine/lock version consistency
  lock           resolve refs to commit SHAs and write release.lock.json
  settle         normalise go.mod/go.sum/pnpm-lock.yaml of an assembled workspace
  edition        inspect an explicit single-file edition manifest (-file)
  gen-openapi    generate/compare per-edition OpenAPI golden files
  version        print the CLI contract version
`)
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func parseKeyValues(items []string) (map[string]string, error) {
	out := map[string]string{}
	for _, item := range items {
		k, v, ok := strings.Cut(item, "=")
		if !ok || strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("invalid key=value %q", item)
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out, nil
}

func resolveHost(workspace string) (pluginpkg.HostPaths, error) {
	if strings.TrimSpace(workspace) == "" {
		return pluginpkg.ResolveHostPaths("")
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return pluginpkg.HostPaths{}, err
	}
	backend := filepath.Join(abs, "server")
	if _, err := os.Stat(filepath.Join(backend, "plugins", "all", "all.go")); err != nil {
		return pluginpkg.HostPaths{}, fmt.Errorf("workspace %s is not a system tree (missing server/plugins/all/all.go)", abs)
	}
	return pluginpkg.HostPaths{RepoRoot: abs, BackendRoot: backend}, nil
}

func cmdStaging(args []string) error {
	fs := newFlagSet("staging")
	system := fs.String("system", defaultSystemDir(), "system checkout to export")
	ref := fs.String("ref", "", "git commit/tag to export (default: clean working-tree copy)")
	workspace := fs.String("workspace", "", "destination staging root (required)")
	force := fs.Bool("force", false, "replace a non-empty destination")
	buildDir := fs.String("build-dir", "", "dragzer/build checkout for copying non-source build assets")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb staging -system SYSTEM_DIR -workspace DIR [-ref REF] [-force] [-build-dir DIR]")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*workspace) == "" {
		return errors.New("-workspace is required")
	}
	if err := pluginpkg.CreateStaging(pluginpkg.StagingOptions{
		SystemDir: *system, Ref: *ref, Dest: *workspace, Force: *force,
	}); err != nil {
		return err
	}
	if strings.TrimSpace(*buildDir) != "" {
		if err := pluginpkg.PrepareBuildAssets(*workspace, *buildDir); err != nil {
			return err
		}
	}
	fmt.Printf("staging: ready at %s\n", *workspace)
	return nil
}

func cmdAssemble(args []string) error {
	fs := newFlagSet("assemble")
	workspace := fs.String("workspace", "", "staging/workspace root (contains server/); defaults to the enclosing system checkout")
	systemDir := fs.String("system", "", "system checkout to export into -workspace when the workspace does not exist yet")
	systemRef := fs.String("system-ref", "", "git commit/tag for -system export (default: working tree copy)")
	zipPath := fs.String("zip", "", "plugin delivery zip")
	repo := fs.String("repo", "", "Git repository URL (any host) or GitHub owner/repo")
	ref := fs.String("ref", "", "branch/tag/commit for -repo")
	dir := fs.String("dir", "", "local plugin workspace directory")
	subdir := fs.String("subdir", "", "subdirectory holding manifest.json")
	token := fs.String("token", "", "Git token for private repositories (default: $DZB_TOKEN, $GITHUB_TOKEN or $GH_TOKEN)")
	force := fs.Bool("force", false, "overwrite existing plugin sources/admin pages")
	includeTests := fs.Bool("include-tests", false, "keep *_test.go files when copying the plugin backend")
	syncDeps := fs.Bool("sync-deps", false, "install missing Go/npm dependencies declared in manifest.json")
	withDeps := fs.Bool("with-deps", false, "fetch missing dependency plugins declared in manifest.json dependsOnRepos")
	skipPatch := fs.Bool("skip-patch", false, "copy files without patching host registrations")
	requirePinned := fs.Bool("require-pinned", false, "reject dependency plugins without a pinned commit")
	lockedRefsFlag := multiFlag{}
	fs.Var(&lockedRefsFlag, "locked-ref", "id=sha commit pin for dependency plugins (repeatable)")
	buildDir := fs.String("build-dir", "", "dragzer/build checkout for copying non-source build assets into the staging tree")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb assemble (-workspace DIR) (-dir PLUGIN | -repo REPO [-ref REF] | -zip ZIP) [flags]")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	ws := strings.TrimSpace(*workspace)
	if ws != "" {
		if _, err := os.Stat(filepath.Join(ws, "server", "plugins", "all", "all.go")); os.IsNotExist(err) && strings.TrimSpace(*systemDir) != "" {
			if err := pluginpkg.CreateStaging(pluginpkg.StagingOptions{
				SystemDir: *systemDir, Ref: *systemRef, Dest: ws, Force: *force,
			}); err != nil {
				return err
			}
		}
	}
	host, err := resolveHost(ws)
	if err != nil {
		return err
	}
	lockedRefs, err := parseKeyValues(lockedRefsFlag)
	if err != nil {
		return err
	}
	tok := strings.TrimSpace(*token)
	for _, env := range []string{"DZB_TOKEN", "GITHUB_TOKEN", "GH_TOKEN"} {
		if tok != "" {
			break
		}
		tok = strings.TrimSpace(os.Getenv(env))
	}
	res, err := pluginpkg.Assemble(pluginpkg.AssembleOptions{
		Host:          host,
		ZipPath:       *zipPath,
		Repo:          *repo,
		Ref:           *ref,
		Dir:           *dir,
		Subdir:        *subdir,
		Token:         tok,
		Force:         *force,
		SkipPatch:     *skipPatch,
		SyncDeps:      *syncDeps,
		WithDeps:      *withDeps,
		IncludeTests:  *includeTests,
		LockedRefs:    lockedRefs,
		RequirePinned: *requirePinned,
		PnpmLockOnly:  true,
	})
	if err != nil {
		return err
	}
	if strings.TrimSpace(*buildDir) != "" {
		if err := pluginpkg.PrepareBuildAssets(host.RepoRoot, *buildDir); err != nil {
			return err
		}
	}
	fmt.Printf("assemble: installed %s@%s from %s into %s\n", res.Manifest.ID, res.Manifest.Version, res.Source, res.PluginDir)
	if len(res.InstalledDeps) > 0 {
		fmt.Printf("assemble: also installed dependency plugins: %s\n", strings.Join(res.InstalledDeps, ", "))
	}
	return nil
}

func defaultSystemDir() string {
	if v := strings.TrimSpace(os.Getenv("DRAGZ_SYSTEM_DIR")); v != "" {
		return v
	}
	return "."
}

func cmdValidate(args []string) error {
	fs := newFlagSet("validate")
	dir := fs.String("dir", ".", "plugin repository directory")
	system := fs.String("system", defaultSystemDir(), "target system checkout (its server/contracts/engine.json is authoritative)")
	fs.Usage = func() { fmt.Fprintln(os.Stderr, "usage: dzb validate -dir PLUGIN_DIR -system SYSTEM_DIR") }
	if err := fs.Parse(args); err != nil {
		return err
	}
	manifest, err := pluginpkg.ValidatePluginDir(*dir, *system)
	if err != nil {
		return err
	}
	fmt.Printf("validate: ok — %s@%s (engineRange %s)\n", manifest.ID, manifest.Version, manifest.EngineRange)
	return nil
}

func cmdPack(args []string) error {
	fs := newFlagSet("pack")
	pluginDir := fs.String("plugin-dir", "", "independent plugin repository directory (primary mode)")
	fromHost := fs.Bool("from-host", false, "legacy mode: package a plugin already assembled in a host tree")
	id := fs.String("id", "", "plugin id (required for -from-host, optional check for -plugin-dir)")
	out := fs.String("o", "", "output zip path (default: ./plugin-<id>-v<ver>.zip)")
	outDir := fs.String("dir", "", "write an unpacked repository layout to this directory instead of a zip")
	workspace := fs.String("workspace", "", "host/staging workspace root for -from-host")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb pack -plugin-dir PLUGIN_DIR [-o ZIP] [-dir OUT_DIR]")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	var host pluginpkg.HostPaths
	var err error
	if !*fromHost && strings.TrimSpace(*pluginDir) == "" {
		return errors.New("either -plugin-dir or -from-host is required")
	}
	if *fromHost {
		host, err = resolveHost(*workspace)
		if err != nil {
			return err
		}
	}
	path, err := pluginpkg.Pack(pluginpkg.PackOptions{
		Host:      host,
		PluginDir: *pluginDir,
		PluginID:  *id,
		OutputZip: *out,
		OutputDir: *outDir,
	})
	if err != nil {
		return err
	}
	fmt.Printf("pack: wrote %s\n", path)
	return nil
}

func cmdNewPlugin(args []string) error {
	fs := newFlagSet("new-plugin")
	id := fs.String("id", "", "plugin id (required), ^[a-z][a-z0-9]{2,15}$")
	name := fs.String("name", "", "Chinese display name (default: derived from id)")
	nameEN := fs.String("name-en", "", "English display name (default: derived from id)")
	description := fs.String("description", "", "Chinese description (default: <name> plugin)")
	descriptionEN := fs.String("description-en", "", "English description (default: <name-en> plugin)")
	dir := fs.String("dir", "", "target directory for the independent plugin repository (default: ./<id>)")
	withFrontend := fs.Bool("with-frontend", false, "scaffold admin page, page-map.json and locale fragments")
	withMigration := fs.Bool("with-migration", false, "embed migrations/001_init.sql and implement Migrator")
	inHost := fs.Bool("in-host", false, "legacy development mode: scaffold inside a system checkout")
	workspace := fs.String("workspace", "", "host/staging workspace root for -in-host")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb new-plugin -id ID [-dir DIR] [-with-frontend] [-with-migration]")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	var host pluginpkg.HostPaths
	var err error
	if *inHost {
		host, err = resolveHost(*workspace)
		if err != nil {
			return err
		}
	}
	created, err := pluginpkg.NewPlugin(pluginpkg.NewPluginOptions{
		ID:            *id,
		Name:          *name,
		NameEN:        *nameEN,
		Description:   *description,
		DescriptionEN: *descriptionEN,
		Dir:           *dir,
		WithFrontend:  *withFrontend,
		WithMigration: *withMigration,
		InHost:        *inHost,
		Host:          host,
	})
	if err != nil {
		return err
	}
	fmt.Printf("new-plugin: created %s\n", created)
	fmt.Println("new-plugin: next — dzb validate -dir " + created + " -system <system>")
	return nil
}

func cmdDoctor(args []string) error {
	fs := newFlagSet("doctor")
	system := fs.String("system", defaultSystemDir(), "target system checkout")
	edition := fs.String("edition", "", "edition name in -edition-file (or a standalone YAML path)")
	editionFile := fs.String("edition-file", pluginpkg.DefaultEditionFile, "single-file edition manifest")
	lock := fs.String("lock", "", "release.lock.json")
	workspace := fs.String("workspace", "", "staging workspace whose dependency lockfile hashes are verified against -lock")
	pluginDirFlags := multiFlag{}
	fs.Var(&pluginDirFlags, "plugin-dir", "id=dir local plugin directory (repeatable)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb doctor -system SYSTEM_DIR [-edition NAME] [-edition-file FILE] [-lock FILE] [-plugin-dir id=dir]...")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pluginDirs, err := parseKeyValues(pluginDirFlags)
	if err != nil {
		return err
	}
	rep := pluginpkg.Doctor(pluginpkg.DoctorOptions{
		SystemDir:       *system,
		EditionSelector: *edition,
		EditionFile:     *editionFile,
		LockPath:        *lock,
		PluginDirs:      pluginDirs,
		Workspace:       *workspace,
	})
	for _, w := range rep.Warnings {
		fmt.Fprintln(os.Stderr, "doctor: warning:", w)
	}
	if !rep.OK() {
		for _, e := range rep.Errors {
			fmt.Fprintln(os.Stderr, "doctor: error:", e)
		}
		return fmt.Errorf("%d issue(s) found", len(rep.Errors))
	}
	fmt.Println("doctor: ok")
	return nil
}

func cmdVersionCheck(args []string) error {
	fs := newFlagSet("version-check")
	system := fs.String("system", defaultSystemDir(), "target system checkout")
	lock := fs.String("lock", "", "release.lock.json")
	pluginDirFlags := multiFlag{}
	fs.Var(&pluginDirFlags, "plugin-dir", "id=dir local plugin directory (repeatable)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb version-check -system SYSTEM_DIR [-lock FILE] [-plugin-dir id=dir]...")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pluginDirs, err := parseKeyValues(pluginDirFlags)
	if err != nil {
		return err
	}
	issues, err := pluginpkg.VersionCheck(*system, pluginDirs, *lock)
	if err != nil {
		return err
	}
	if len(issues) > 0 {
		for _, issue := range issues {
			fmt.Fprintln(os.Stderr, "version-check:", issue)
		}
		return fmt.Errorf("%d version issue(s) found", len(issues))
	}
	fmt.Println("version-check: ok")
	return nil
}

func cmdEdition(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: dzb edition <list|plugins> -file FILE [-name NAME]")
	}
	sub := args[0]
	fs := newFlagSet("edition " + sub)
	file := fs.String("file", pluginpkg.DefaultEditionFile, "single-file edition manifest (required)")
	name := fs.String("name", "", "edition name (required for plugins)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb edition <list|plugins> -file FILE [-name NAME]")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if strings.TrimSpace(*file) == "" {
		return errors.New("-file is required (edition manifests are no longer shipped in the build repo)")
	}
	set, err := pluginpkg.LoadEditionSet(*file)
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		names := make([]string, 0, len(set))
		for k := range set {
			names = append(names, k)
		}
		sort.Strings(names)
		data, err := json.Marshal(names)
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	case "plugins":
		if strings.TrimSpace(*name) == "" {
			return errors.New("-name is required for dzb edition plugins")
		}
		e, ok := set[*name]
		if !ok {
			return fmt.Errorf("edition %q not found in %s", *name, *file)
		}
		type pluginRef struct {
			ID     string `json:"id"`
			Repo   string `json:"repo"`
			Ref    string `json:"ref"`
			Subdir string `json:"subdir,omitempty"`
		}
		items := make([]pluginRef, 0, len(e.Plugins))
		for _, p := range e.Plugins {
			items = append(items, pluginRef{ID: p.ID, Repo: p.Repo, Ref: p.Ref, Subdir: p.Subdir})
		}
		data, err := json.Marshal(items)
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	default:
		return fmt.Errorf("unknown edition subcommand %q (expected list or plugins)", sub)
	}
}

func cmdLock(args []string) error {
	fs := newFlagSet("lock")
	edition := fs.String("edition", "", "edition name in -edition-file (or a standalone YAML path; required)")
	editionFile := fs.String("edition-file", pluginpkg.DefaultEditionFile, "single-file edition manifest")
	systemDir := fs.String("system-dir", defaultSystemDir(), "target system checkout")
	systemRef := fs.String("system-ref", "", "explicit system commit SHA (default: resolve edition ref / git HEAD)")
	pluginDirFlags := multiFlag{}
	fs.Var(&pluginDirFlags, "plugin-dir", "id=dir local plugin directory (repeatable; for offline/local lock resolution)")
	pluginRefFlags := multiFlag{}
	fs.Var(&pluginRefFlags, "plugin-ref", "id=sha explicit commit SHA for a local plugin dir (repeatable)")
	out := fs.String("out", "release.lock.json", "output lock file")
	update := fs.Bool("update", false, "overwrite an existing lock file")
	buildDir := fs.String("build-dir", "", "build repository directory (for commit metadata)")
	token := fs.String("token", "", "Git token for private repositories (default: $DZB_TOKEN, $GITHUB_TOKEN or $GH_TOKEN)")
	workDir := fs.String("work-dir", "", "parent directory for the temporary staging tree")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb lock -edition full -edition-file FILE -system-dir SYSTEM_DIR -out release.lock.json [-update]")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*edition) == "" {
		return errors.New("-edition is required")
	}
	if _, err := os.Stat(*out); err == nil && !*update {
		return fmt.Errorf("%s already exists (pass -update to replace it)", *out)
	}
	pluginDirs, err := parseKeyValues(pluginDirFlags)
	if err != nil {
		return err
	}
	pluginRefs, err := parseKeyValues(pluginRefFlags)
	if err != nil {
		return err
	}
	tok := strings.TrimSpace(*token)
	for _, env := range []string{"DZB_TOKEN", "GITHUB_TOKEN", "GH_TOKEN"} {
		if tok != "" {
			break
		}
		tok = strings.TrimSpace(os.Getenv(env))
	}
	buildCommit := ""
	if strings.TrimSpace(*buildDir) != "" {
		if o, err := exec.Command("git", "-C", *buildDir, "rev-parse", "HEAD").Output(); err == nil {
			buildCommit = strings.TrimSpace(string(o))
		}
	}
	selector := strings.TrimSpace(*edition)
	manifestFile := strings.TrimSpace(*editionFile)
	var inlineEdition pluginpkg.Edition
	isPath := strings.HasSuffix(selector, ".yaml") || strings.HasSuffix(selector, ".yml")
	if manifestFile == "" && !isPath && !strings.ContainsAny(selector, `/\`) {
		// No edition manifest in the build repo: inherit the plugin set from
		// the existing lock (or require an explicit -edition-file).
		prev, err := pluginpkg.LoadLock(*out)
		if err != nil {
			return fmt.Errorf("-edition-file is required (or an existing %s to inherit from)", *out)
		}
		if prev.Edition != selector {
			return fmt.Errorf("existing %s declares edition %q, requested %q", *out, prev.Edition, selector)
		}
		inlineEdition = pluginpkg.Edition{
			Edition: prev.Edition,
			System: pluginpkg.EditionRef{
				Repo:   prev.System.Repo,
				Ref:    prev.System.Ref,
				Subdir: prev.System.Subdir,
			},
		}
		for _, p := range prev.Plugins {
			inlineEdition.Plugins = append(inlineEdition.Plugins, pluginpkg.EditionPlugin{
				ID: p.ID, Repo: p.Repo, Ref: p.Ref, Subdir: p.Subdir,
			})
		}
		selector = ""
	}
	lock, err := pluginpkg.BuildLock(context.Background(), pluginpkg.BuildLockOptions{
		Edition:         inlineEdition,
		EditionSelector: selector,
		EditionFile:     manifestFile,
		SystemDir:       *systemDir,
		SystemRef:       *systemRef,
		PluginDirs:      pluginDirs,
		PluginRefs:      pluginRefs,
		BuildDir:        *buildDir,
		BuildCommit:     buildCommit,
		Token:           tok,
		WorkDir:         *workDir,
	})
	if err != nil {
		return err
	}
	if err := pluginpkg.WriteLock(*out, lock); err != nil {
		return err
	}
	fmt.Printf("lock: wrote %s (edition %s, %d plugin(s))\n", *out, lock.Edition, len(lock.Plugins))
	return nil
}

func cmdSettle(args []string) error {
	fs := newFlagSet("settle")
	workspace := fs.String("workspace", "", "assembled staging workspace root (required)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb settle -workspace DIR")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	ws := strings.TrimSpace(*workspace)
	if ws == "" {
		return errors.New("-workspace is required")
	}
	abs, err := filepath.Abs(ws)
	if err != nil {
		return err
	}
	if err := pluginpkg.SettleDeps(context.Background(), abs); err != nil {
		return err
	}
	fmt.Printf("settle: dependency lockfiles normalised in %s\n", abs)
	return nil
}

func cmdGenOpenAPI(args []string) error {
	fs := newFlagSet("gen-openapi")
	workspace := fs.String("workspace", "", "staging workspace root (required)")
	edition := fs.String("edition", "", "edition name (used for golden file name)")
	goldenDir := fs.String("golden-dir", "", "build repository website/openapi directory")
	updateGolden := fs.Bool("update-golden", false, "write the generated output into -golden-dir")
	out := fs.String("out", "", "explicit output path for the generated OpenAPI file")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dzb gen-openapi -workspace DIR -edition NAME [-golden-dir DIR [-update-golden]] [-out FILE]")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*workspace) == "" {
		return errors.New("-workspace is required")
	}
	if strings.TrimSpace(*edition) == "" && *goldenDir != "" {
		return errors.New("-edition is required with -golden-dir")
	}
	tmp, err := os.CreateTemp("", "dragz-openapi-*.json")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	cmd := exec.Command("go", "run", "./cmd/gen-api", "-out", tmpPath)
	cmd.Dir = filepath.Join(*workspace, "server")
	cmd.Env = os.Environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go run ./cmd/gen-api: %w: %s", err, strings.TrimSpace(stderr.String()+stdout.String()))
	}
	generated, err := os.ReadFile(tmpPath)
	if err != nil {
		return err
	}
	target := strings.TrimSpace(*out)
	if strings.TrimSpace(*goldenDir) != "" {
		target = filepath.Join(*goldenDir, *edition+".json")
	}
	if target == "" {
		return errors.New("either -golden-dir or -out is required")
	}
	if strings.TrimSpace(*goldenDir) != "" && *updateGolden {
		if err := os.MkdirAll(*goldenDir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, generated, 0o644); err != nil {
			return err
		}
		fmt.Printf("gen-openapi: updated %s\n", target)
		return nil
	}
	if strings.TrimSpace(*goldenDir) != "" {
		want, err := os.ReadFile(target)
		if err != nil {
			return fmt.Errorf("read golden %s: %w (run with -update-golden in the build repo)", target, err)
		}
		if !bytes.Equal(want, generated) {
			return fmt.Errorf("OpenAPI golden drift for edition %s: %s differs from generated output; update the build repo golden first (see docs/golden-sop.md)", *edition, target)
		}
		fmt.Printf("gen-openapi: %s matches golden\n", *edition)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(target, generated, 0o644); err != nil {
		return err
	}
	fmt.Printf("gen-openapi: wrote %s\n", target)
	return nil
}

// Ensure the JSON helpers stay referenced if future subcommands need them.
var _ = json.Marshal
var _ = sort.Strings
