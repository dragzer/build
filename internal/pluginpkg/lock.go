package pluginpkg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// EditionRef is a repo + human-readable ref declared in an edition manifest.
type EditionRef struct {
	Repo   string `yaml:"repo"`
	Ref    string `yaml:"ref"`
	Subdir string `yaml:"subdir,omitempty"`
}

// EditionPlugin is one plugin declared in an edition.
type EditionPlugin struct {
	ID     string `yaml:"id"`
	Repo   string `yaml:"repo"`
	Ref    string `yaml:"ref"`
	Subdir string `yaml:"subdir,omitempty"`
}

// Edition is the human-readable plugin set declaration (an entry in an edition manifest).
type Edition struct {
	Edition string          `yaml:"edition"`
	System  EditionRef      `yaml:"system"`
	Plugins []EditionPlugin `yaml:"plugins"`
}

// LockFile is release.lock.json: the immutable build input produced by
// `dzb lock` and verified (never rewritten) by builds and releases.
type LockFile struct {
	LockVersion int            `json:"lockVersion"`
	Edition     string         `json:"edition"`
	System      LockedRepo     `json:"system"`
	Plugins     []LockedPlugin `json:"plugins"`
	Deps        LockedDeps     `json:"deps"`
	Build       LockedBuild    `json:"build"`
	GeneratedAt string         `json:"generatedAt,omitempty"`
}

// LockedRepo pins one repository to a commit SHA.
type LockedRepo struct {
	Repo           string `json:"repo"`
	Ref            string `json:"ref"`
	Subdir         string `json:"subdir,omitempty"`
	Version        string `json:"version,omitempty"`
	ManifestSHA256 string `json:"manifestSha256,omitempty"`
}

// LockedPlugin pins a plugin repository and its manifest.
type LockedPlugin struct {
	ID             string   `json:"id"`
	Repo           string   `json:"repo"`
	Ref            string   `json:"ref"`
	Subdir         string   `json:"subdir,omitempty"`
	Version        string   `json:"version"`
	ManifestSHA256 string   `json:"manifestSha256"`
	DependsOn      []string `json:"dependsOn,omitempty"`
}

// LockedDeps records the hashes of the merged dependency lockfiles.
type LockedDeps struct {
	GoModSHA256    string `json:"goModSha256"`
	GoSumSHA256    string `json:"goSumSha256"`
	PnpmLockSHA256 string `json:"pnpmLockSha256"`
}

// LockedBuild records the build repository/CLI revision.
type LockedBuild struct {
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
}

var commitSHAPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// IsCommitSHA reports whether ref is a full 40-character commit SHA.
func IsCommitSHA(ref string) bool {
	return commitSHAPattern.MatchString(strings.ToLower(strings.TrimSpace(ref)))
}

// DefaultEditionFile is empty: edition manifests are supplied explicitly with
// -edition-file (or -edition <path>) since the build repo no longer ships one.
const DefaultEditionFile = ""

// EditionSet is an explicit single-file edition manifest.
type EditionSet struct {
	Editions map[string]Edition `yaml:"editions"`
}

// LoadEdition parses a standalone edition YAML file (legacy path form).
func LoadEdition(path string) (Edition, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Edition{}, err
	}
	var e Edition
	if err := yaml.Unmarshal(data, &e); err != nil {
		return Edition{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if strings.TrimSpace(e.Edition) == "" {
		e.Edition = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	if err := validateEdition(&e, path); err != nil {
		return Edition{}, err
	}
	return e, nil
}

// LoadEditionSet parses the single-file edition manifest and fills each
// edition name from its map key.
func LoadEditionSet(path string) (map[string]Edition, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var set EditionSet
	if err := yaml.Unmarshal(data, &set); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	for name, e := range set.Editions {
		if strings.TrimSpace(e.Edition) == "" {
			e.Edition = name
		}
		if e.Edition != name {
			return nil, fmt.Errorf("%s: edition key %q does not match edition %q", path, name, e.Edition)
		}
		if err := validateEdition(&e, path); err != nil {
			return nil, err
		}
		set.Editions[name] = e
	}
	return set.Editions, nil
}

// LoadEditionSelector loads an edition by name from the single-file manifest,
// or from a standalone YAML file path for backward compatibility.
func LoadEditionSelector(setPath, selector string) (Edition, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return Edition{}, errors.New("edition name is required")
	}
	if strings.HasSuffix(selector, ".yaml") || strings.HasSuffix(selector, ".yml") || strings.ContainsAny(selector, `/\`) {
		return LoadEdition(selector)
	}
	set, err := LoadEditionSet(setPath)
	if err != nil {
		return Edition{}, err
	}
	e, ok := set[selector]
	if !ok {
		names := make([]string, 0, len(set))
		for name := range set {
			names = append(names, name)
		}
		sort.Strings(names)
		return Edition{}, fmt.Errorf("edition %q not found in %s (available: %s)", selector, setPath, strings.Join(names, ", "))
	}
	return e, nil
}

func resolveEdition(editionPath, selector, editionFile string) (Edition, bool, error) {
	if strings.TrimSpace(selector) != "" {
		editionFile = strings.TrimSpace(editionFile)
		if editionFile == "" {
			return Edition{}, true, errors.New("edition file is required (-edition-file or -edition <path>)")
		}
		e, err := LoadEditionSelector(editionFile, selector)
		return e, true, err
	}
	if strings.TrimSpace(editionPath) != "" {
		e, err := LoadEdition(editionPath)
		return e, true, err
	}
	return Edition{}, false, nil
}

func validateEdition(e *Edition, source string) error {
	if strings.TrimSpace(e.System.Repo) == "" {
		return fmt.Errorf("%s: system.repo is required", source)
	}
	seen := map[string]bool{}
	for i := range e.Plugins {
		p := &e.Plugins[i]
		if !ValidID(p.ID) {
			return fmt.Errorf("%s: invalid plugin id %q", source, p.ID)
		}
		if seen[p.ID] {
			return fmt.Errorf("%s: plugin %q listed twice", source, p.ID)
		}
		seen[p.ID] = true
		if strings.TrimSpace(p.Repo) == "" {
			return fmt.Errorf("%s: plugin %q missing repo", source, p.ID)
		}
	}
	return nil
}

// LoadLock reads and validates a release.lock.json.
func LoadLock(path string) (LockFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return LockFile{}, err
	}
	var lock LockFile
	if err := json.Unmarshal(data, &lock); err != nil {
		return LockFile{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if lock.LockVersion == 0 {
		lock.LockVersion = 1
	}
	return lock, nil
}

// WriteLock writes release.lock.json deterministically.
func WriteLock(path string, lock LockFile) error {
	if lock.LockVersion == 0 {
		lock.LockVersion = 1
	}
	sort.Slice(lock.Plugins, func(i, j int) bool { return lock.Plugins[i].ID < lock.Plugins[j].ID })
	data, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// ValidateLockRefs rejects branch/tag names in a lock file: every ref must be
// a full commit SHA.
func ValidateLockRefs(lock LockFile) error {
	var bad []string
	if !IsCommitSHA(lock.System.Ref) {
		bad = append(bad, fmt.Sprintf("system %s@%s", lock.System.Repo, lock.System.Ref))
	}
	for _, p := range lock.Plugins {
		if !IsCommitSHA(p.Ref) {
			bad = append(bad, fmt.Sprintf("plugin %s %s@%s", p.ID, p.Repo, p.Ref))
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("lock: refs must be full commit SHAs: %s", strings.Join(bad, ", "))
	}
	return nil
}

// VerifyLockMatchesEdition checks that a lock pins exactly the edition's
// plugin set and edition name.
func VerifyLockMatchesEdition(lock LockFile, edition Edition) error {
	if lock.Edition != edition.Edition {
		return fmt.Errorf("lock: edition %q does not match %q", lock.Edition, edition.Edition)
	}
	want := make([]string, 0, len(edition.Plugins))
	for _, p := range edition.Plugins {
		want = append(want, p.ID)
	}
	have := make([]string, 0, len(lock.Plugins))
	for _, p := range lock.Plugins {
		have = append(have, p.ID)
	}
	sort.Strings(want)
	sort.Strings(have)
	if strings.Join(want, ",") != strings.Join(have, ",") {
		return fmt.Errorf("lock: plugins %v do not match edition plugins %v", have, want)
	}
	return nil
}

// resolveRefFunc is injectable so tests avoid network access.
var resolveRefFunc = gitLsRemote

// ResolveRef resolves a branch/tag/HEAD to a commit SHA. A full commit SHA is
// returned as-is.
func ResolveRef(repo, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if IsCommitSHA(ref) {
		return strings.ToLower(ref), nil
	}
	return resolveRefFunc(repo, ref)
}

func gitLsRemote(repo, ref string) (string, error) {
	url := NormalizeCloneURL(repo)
	pattern := ref
	if pattern == "" {
		pattern = "HEAD"
	}
	cmd := exec.Command("git", "ls-remote", url, pattern)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("resolve %s@%s: %w: %s", repo, ref, err, strings.TrimSpace(string(out)))
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var fallback string
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sha, name := fields[0], fields[1]
		if strings.HasSuffix(name, "^{}") {
			return sha, nil
		}
		if fallback == "" && (name == pattern || name == "refs/heads/"+pattern || name == "refs/tags/"+pattern || name == "HEAD") {
			fallback = sha
		}
	}
	if fallback != "" {
		return fallback, nil
	}
	return "", fmt.Errorf("resolve %s@%s: ref not found", repo, ref)
}

// FileSHA256 returns the hex sha256 of a file, or "" when it does not exist.
func FileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// ManifestDigest returns the canonical sha256 of manifest bytes.
func ManifestDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// BuildLockOptions controls BuildLock.
type BuildLockOptions struct {
	EditionPath     string
	EditionSelector string
	EditionFile     string
	Edition         Edition // optional inline declaration (e.g. inherited from an existing lock)
	SystemDir       string
	SystemRepo      string
	SystemRef       string            // explicit commit SHA; empty resolves HEAD of SystemDir
	PluginDirs      map[string]string // optional local plugin directories (id → dir)
	PluginRefs      map[string]string // explicit commit SHAs for local plugin dirs
	BuildDir        string
	BuildCommit     string
	Token           string
	WorkDir         string // optional parent dir for the staging tree
}

// BuildLock performs the independent pre-resolution step: resolve every
// repo/ref to a commit SHA, assemble into a fresh staging tree, merge
// Go/npm dependencies, and record the resulting lockfile hashes.
func BuildLock(ctx context.Context, opts BuildLockOptions) (LockFile, error) {
	edition := opts.Edition
	if opts.EditionPath != "" || opts.EditionSelector != "" || opts.EditionFile != "" {
		loaded, _, err := resolveEdition(opts.EditionPath, opts.EditionSelector, opts.EditionFile)
		if err != nil {
			return LockFile{}, err
		}
		edition = loaded
	}
	if strings.TrimSpace(edition.Edition) == "" {
		return LockFile{}, errors.New("edition declaration is required (-edition-file or -edition <path>, or an existing lock to inherit from)")
	}
	lock := LockFile{LockVersion: 1, Edition: edition.Edition}
	lock.System.Repo = edition.System.Repo
	lock.System.Subdir = edition.System.Subdir
	sysRef := strings.TrimSpace(opts.SystemRef)
	if sysRef == "" {
		sysRef = edition.System.Ref
	}
	sysSHA, err := resolveLocalOrRemote(opts.SystemDir, edition.System.Repo, sysRef)
	if err != nil {
		return LockFile{}, fmt.Errorf("resolve system: %w", err)
	}
	lock.System.Ref = sysSHA

	// Resolve every plugin ref first so all pulls are pinned.
	type resolved struct {
		ep  EditionPlugin
		dir string
		sha string
	}
	var plugins []resolved
	lockedRefs := map[string]string{}
	for _, ep := range edition.Plugins {
		var dir string
		if d := strings.TrimSpace(opts.PluginDirs[ep.ID]); d != "" {
			dir = d
		}
		ref := strings.TrimSpace(opts.PluginRefs[ep.ID])
		if ref == "" {
			ref = ep.Ref
		}
		var sha string
		if dir != "" {
			sha, err = resolveLocalOrRemote(dir, ep.Repo, ref)
		} else {
			sha, err = ResolveRef(ep.Repo, ref)
		}
		if err != nil {
			return LockFile{}, fmt.Errorf("resolve plugin %s: %w", ep.ID, err)
		}
		lockedRefs[ep.ID] = sha
		plugins = append(plugins, resolved{ep: ep, dir: dir, sha: sha})
	}

	parent := opts.WorkDir
	if parent == "" {
		parent, err = os.MkdirTemp("", "dragz-lock-*")
		if err != nil {
			return LockFile{}, err
		}
		defer os.RemoveAll(parent)
	} else if err := os.MkdirAll(parent, 0o755); err != nil {
		return LockFile{}, err
	}
	staging := filepath.Join(parent, "staging")
	stagingOpts := StagingOptions{SystemDir: opts.SystemDir, Dest: staging, Force: true}
	if isGitRepo(opts.SystemDir) {
		stagingOpts.Ref = sysSHA
	}
	if err := CreateStaging(stagingOpts); err != nil {
		return LockFile{}, err
	}
	host, err := ResolveHostPaths(staging)
	if err != nil {
		return LockFile{}, err
	}
	pluginDigests := map[string]struct {
		version string
		sha     string
		deps    []string
	}{}
	for _, p := range plugins {
		assembleOpts := AssembleOptions{
			Host:          host,
			Repo:          p.ep.Repo,
			Ref:           p.sha,
			Dir:           p.dir,
			Subdir:        p.ep.Subdir,
			Token:         opts.Token,
			Force:         true,
			SyncDeps:      true,
			PnpmLockOnly:  true,
			WithDeps:      true,
			LockedRefs:    lockedRefs,
			RequirePinned: true,
		}
		if p.dir != "" {
			assembleOpts.Repo = ""
			assembleOpts.Ref = ""
		}
		res, err := Assemble(assembleOpts)
		if err != nil {
			return LockFile{}, fmt.Errorf("assemble %s: %w", p.ep.ID, err)
		}
		manifestPath := filepath.Join(p.dir, p.ep.Subdir, ManifestFileName)
		var manifestData []byte
		if p.dir != "" {
			manifestData, err = os.ReadFile(manifestPath)
		} else {
			// Remote manifest was validated during assembly; hash the
			// normalized copy written into the staging tree.
			manifestData, err = os.ReadFile(filepath.Join(res.PluginDir, ManifestFileName))
		}
		if err != nil {
			return LockFile{}, fmt.Errorf("read manifest for %s: %w", p.ep.ID, err)
		}
		pluginDigests[p.ep.ID] = struct {
			version string
			sha     string
			deps    []string
		}{version: res.Manifest.Version, sha: ManifestDigest(manifestData), deps: res.Manifest.DependsOn}
		lock.Plugins = append(lock.Plugins, LockedPlugin{
			ID:             res.Manifest.ID,
			Repo:           p.ep.Repo,
			Ref:            p.sha,
			Subdir:         p.ep.Subdir,
			Version:        res.Manifest.Version,
			ManifestSHA256: ManifestDigest(manifestData),
			DependsOn:      res.Manifest.DependsOn,
		})
	}
	sort.Slice(lock.Plugins, func(i, j int) bool { return lock.Plugins[i].ID < lock.Plugins[j].ID })

	// Settle Go and pnpm lockfiles in the staging tree. Release builds run
	// the same step through `dzb settle` before verifying the hashes.
	if err := SettleDeps(ctx, staging); err != nil {
		return LockFile{}, err
	}
	if lock.Deps.GoModSHA256, err = FileSHA256(filepath.Join(staging, "server", "go.mod")); err != nil {
		return LockFile{}, err
	}
	if lock.Deps.GoSumSHA256, err = FileSHA256(filepath.Join(staging, "server", "go.sum")); err != nil {
		return LockFile{}, err
	}
	if lock.Deps.PnpmLockSHA256, err = FileSHA256(filepath.Join(staging, "admin", "pnpm-lock.yaml")); err != nil {
		return LockFile{}, err
	}
	lock.Build.Commit = opts.BuildCommit
	lock.Build.Version = EngineVersion
	return lock, nil
}

// SettleDeps merges and normalises the dependency lockfiles of an assembled
// staging tree: `go mod tidy` in server/ and `pnpm install --lockfile-only`
// in admin/. `dzb lock` uses it before recording the
// dependency hashes, and release builds run it again before doctor verifies
// those hashes, so lock generation and release verification share one path.
func SettleDeps(ctx context.Context, workspace string) error {
	backend := filepath.Join(workspace, "server")
	if _, err := os.Stat(filepath.Join(backend, "go.mod")); err != nil {
		return fmt.Errorf("settle: %s is not an assembled workspace: %w", workspace, err)
	}
	if out, err := depRunner(ctx, backend, "go", "mod", "tidy"); err != nil {
		return fmt.Errorf("go mod tidy: %w%s", err, formatCommandOutput(out))
	}
	admin := filepath.Join(workspace, "admin")
	if _, err := os.Stat(filepath.Join(admin, "package.json")); err == nil {
		if out, err := depRunner(ctx, admin, "pnpm", "install", "--lockfile-only"); err != nil {
			return fmt.Errorf("pnpm install --lockfile-only: %w%s", err, formatCommandOutput(out))
		}
	}
	return nil
}

func resolveLocalOrRemote(dir, repo, ref string) (string, error) {
	if IsCommitSHA(ref) {
		return strings.ToLower(ref), nil
	}
	if strings.TrimSpace(dir) != "" {
		if out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output(); err == nil {
			sha := strings.TrimSpace(string(out))
			if IsCommitSHA(sha) {
				return sha, nil
			}
		}
	}
	return ResolveRef(repo, ref)
}

// VerifyWorkspaceDeps compares the actual dependency lockfile hashes in a
// staging tree against release.lock.json. Builds never rewrite the lock.
func VerifyWorkspaceDeps(workspace string, lock LockFile) error {
	checks := []struct {
		name string
		path string
		want string
	}{
		{"go.mod", filepath.Join(workspace, "server", "go.mod"), lock.Deps.GoModSHA256},
		{"go.sum", filepath.Join(workspace, "server", "go.sum"), lock.Deps.GoSumSHA256},
		{"pnpm-lock.yaml", filepath.Join(workspace, "admin", "pnpm-lock.yaml"), lock.Deps.PnpmLockSHA256},
	}
	var drift []string
	for _, c := range checks {
		if c.want == "" {
			continue
		}
		got, err := FileSHA256(c.path)
		if err != nil {
			return err
		}
		if got != c.want {
			drift = append(drift, fmt.Sprintf("%s: lock=%s actual=%s", c.name, c.want, got))
		}
	}
	if len(drift) > 0 {
		return fmt.Errorf("dependency lock drift (run dzb lock and commit release.lock.json):\n  - %s", strings.Join(drift, "\n  - "))
	}
	return nil
}

// isGitRepo reports whether dir is inside a git working tree.
func isGitRepo(dir string) bool {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--git-dir")
	return cmd.Run() == nil
}
