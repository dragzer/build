package pluginpkg

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// DoctorOptions controls Doctor.
type DoctorOptions struct {
	SystemDir       string
	EditionPath     string
	EditionSelector string
	EditionFile     string
	LockPath        string
	PluginDirs      map[string]string
	Workspace       string
}

// DoctorReport collects problems found by Doctor.
type DoctorReport struct {
	Errors   []string
	Warnings []string
}

// OK reports whether no errors were found.
func (r DoctorReport) OK() bool { return len(r.Errors) == 0 }

// Doctor checks contracts, the edition/lock pair, plugin dependencies,
// manifests and (when provided) workspace dependency hashes.
func Doctor(opts DoctorOptions) DoctorReport {
	var rep DoctorReport
	addErr := func(format string, args ...any) {
		rep.Errors = append(rep.Errors, fmt.Sprintf(format, args...))
	}
	addWarn := func(format string, args ...any) {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf(format, args...))
	}
	if strings.TrimSpace(opts.SystemDir) == "" {
		addErr("system dir is required (-system)")
		return rep
	}
	engine, err := LoadEngineContract(opts.SystemDir)
	if err != nil {
		addErr("%v", err)
		return rep
	}
	if engine.ManifestSchemaVersion != ManifestSchemaVersion {
		addErr("target system manifestSchemaVersion=%d, CLI supports %d", engine.ManifestSchemaVersion, ManifestSchemaVersion)
	}
	schemaPath := ManifestSchemaPath(opts.SystemDir)
	if v, err := LoadSchemaVersion(schemaPath); err != nil {
		addErr("%v", err)
	} else if v != engine.ManifestSchemaVersion {
		addErr("%s manifestSchemaVersion=%d does not match engine.json (%d)", schemaPath, v, engine.ManifestSchemaVersion)
	}

	var edition *Edition
	if e, loaded, err := resolveEdition(opts.EditionPath, opts.EditionSelector, opts.EditionFile); loaded {
		if err != nil {
			addErr("%v", err)
		} else {
			edition = &e
		}
	}

	var lock *LockFile
	if strings.TrimSpace(opts.LockPath) != "" {
		l, err := LoadLock(opts.LockPath)
		if err != nil {
			addErr("%v", err)
		} else {
			lock = &l
			if err := ValidateLockRefs(l); err != nil {
				addErr("%v", err)
			}
			if edition != nil {
				if err := VerifyLockMatchesEdition(l, *edition); err != nil {
					addErr("%v", err)
				}
			}
			verifySystemCheckout(&rep, opts.SystemDir, l.System.Ref)
			if opts.Workspace != "" {
				if err := VerifyWorkspaceDeps(opts.Workspace, l); err != nil {
					addErr("%v", err)
				}
			}
		}
	} else {
		addWarn("no lock file given (-lock); release builds require release.lock.json")
	}

	// Plugin manifests: validate each known local dir, build dep graph.
	manifests := map[string]Manifest{}
	for id, dir := range opts.PluginDirs {
		m, err := validatePluginDirWithEngine(dir, engine, opts.SystemDir)
		if err != nil {
			addErr("plugin %s: %v", id, err)
		}
		if m.ID != "" && m.ID != id {
			addErr("plugin dir %q declares id %q", id, m.ID)
		}
		manifests[id] = m
		if lock != nil {
			verifyLockEntryForDir(&rep, *lock, id, dir, m)
		}
	}
	if lock != nil && edition != nil {
		known := map[string]bool{}
		for _, ep := range edition.Plugins {
			known[ep.ID] = true
		}
		for _, lp := range lock.Plugins {
			if !known[lp.ID] {
				addErr("lock pins plugin %q which is not in edition %q", lp.ID, edition.Edition)
			}
			if lp.Version == "" || lp.ManifestSHA256 == "" {
				addErr("lock plugin %q is missing version or manifestSha256", lp.ID)
			}
		}
		// Dependency references must exist in the edition or be "system".
		for id, m := range manifests {
			for _, dep := range m.DependsOn {
				if dep == "system" || dep == id {
					continue
				}
				if !known[dep] {
					addErr("plugin %s depends on %q which is not part of edition %q", id, dep, edition.Edition)
				}
			}
		}
		// Cycle detection over the declared dependency graph.
		visiting := map[string]bool{}
		visited := map[string]bool{}
		var visit func(id string, path []string) bool
		visit = func(id string, path []string) bool {
			if visiting[id] {
				addErr("dependency cycle: %s", strings.Join(append(path, id), " -> "))
				return true
			}
			if visited[id] {
				return false
			}
			visiting[id] = true
			m, ok := manifests[id]
			if ok {
				for _, dep := range m.DependsOn {
					if dep == "system" || dep == id {
						continue
					}
					if visit(dep, append(path, id)) {
						return true
					}
				}
			}
			visiting[id] = false
			visited[id] = true
			return false
		}
		ids := make([]string, 0, len(manifests))
		for id := range manifests {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			visit(id, nil)
		}
	}
	return rep
}

func verifyLockEntryForDir(rep *DoctorReport, lock LockFile, id, dir string, m Manifest) {
	var entry *LockedPlugin
	for i := range lock.Plugins {
		if lock.Plugins[i].ID == id {
			entry = &lock.Plugins[i]
			break
		}
	}
	if entry == nil {
		rep.Errors = append(rep.Errors, fmt.Sprintf("plugin %s is not pinned in the lock file", id))
		return
	}
	data, err := os.ReadFile(filepath.Join(dir, ManifestFileName))
	if err != nil {
		rep.Errors = append(rep.Errors, fmt.Sprintf("plugin %s: %v", id, err))
		return
	}
	if digest := ManifestDigest(data); digest != entry.ManifestSHA256 {
		rep.Errors = append(rep.Errors, fmt.Sprintf("plugin %s manifest sha256 drift: lock=%s actual=%s", id, entry.ManifestSHA256, digest))
	}
	if m.Version != "" && entry.Version != "" && m.Version != entry.Version {
		rep.Errors = append(rep.Errors, fmt.Sprintf("plugin %s version drift: lock=%s manifest=%s", id, entry.Version, m.Version))
	}
}

// verifySystemCheckout compares the checked-out system working tree against
// the system ref pinned in release.lock.json, so silent local forks of the
// framework are surfaced before release builds consume them.
func verifySystemCheckout(rep *DoctorReport, systemDir, lockRef string) {
	lockRef = strings.ToLower(strings.TrimSpace(lockRef))
	if lockRef == "" || !IsCommitSHA(lockRef) {
		return
	}
	head, err := gitHead(systemDir)
	if err != nil {
		rep.Warnings = append(rep.Warnings,
			fmt.Sprintf("system checkout %s is not a git working tree; cannot verify HEAD against lock ref %s", systemDir, shortSHA(lockRef)))
		return
	}
	if strings.EqualFold(head, lockRef) {
		return
	}
	if gitIsAncestor(systemDir, lockRef) {
		rep.Warnings = append(rep.Warnings,
			fmt.Sprintf("system checkout HEAD %s is ahead of lock ref %s (local commits not yet locked; run dzb lock before release)", shortSHA(head), shortSHA(lockRef)))
		return
	}
	rep.Errors = append(rep.Errors,
		fmt.Sprintf("system checkout drift: HEAD %s diverged from lock ref %s (run dzb lock -update, or reset the system checkout)", shortSHA(head), shortSHA(lockRef)))
}

func gitHead(dir string) (string, error) {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(out))
	if !IsCommitSHA(sha) {
		return "", fmt.Errorf("unexpected HEAD output %q", sha)
	}
	return sha, nil
}

// gitIsAncestor reports whether ref is an ancestor of dir's HEAD.
func gitIsAncestor(dir, ref string) bool {
	return exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", ref, "HEAD").Run() == nil
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
