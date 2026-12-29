package pluginpkg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

var (
	goModulePathPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~/-]*$`)
	npmPackagePattern   = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)
	pluginIDPattern     = regexp.MustCompile(`^[a-z][a-z0-9]{2,15}$`)
	adminComponentRe    = regexp.MustCompile(`^/[A-Za-z0-9_./-]*$`)
	targetComponentRe   = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
)

// ValidID reports whether id matches the plugin id contract
// (^[a-z][a-z0-9]{2,15}$).
func ValidID(id string) bool {
	return pluginIDPattern.MatchString(id)
}

// Manifest is the on-disk contract for an independently delivered plugin
// package (manifest.json at the plugin repository root).
type Manifest struct {
	ManifestSchemaVersion int    `json:"manifestSchemaVersion,omitempty"`
	ID                    string `json:"id"`
	Name                  string `json:"name"`
	// NameEN is the English display name. The plugin center localizes its
	// metadata through the host locale keys plugin.<id>.name / plugin.<id>.desc,
	// which dzb assemble writes from Name/NameEN and Description/DescriptionEN.
	NameEN      string `json:"nameEn"`
	Version     string `json:"version"`
	Description string `json:"description"`
	// DescriptionEN is the English description.
	DescriptionEN string   `json:"descriptionEn"`
	DependsOn     []string `json:"dependsOn,omitempty"`
	// DependsOnRepos maps a plugin id from DependsOn to the Git repository
	// that delivers it (any host/organisation), optionally with "#subdir" for
	// monorepos, e.g. "https://gitlab.com/acme/dragz-plugin-notice#plugins/notice".
	DependsOnRepos map[string]string `json:"dependsOnRepos,omitempty"`
	// GoRequires lists third-party Go modules as "module@version"; assemble
	// checks them against the host server/go.mod.
	GoRequires []string `json:"goRequires,omitempty"`
	// NpmDependencies lists extra admin npm packages as name → version range;
	// assemble checks them against admin/package.json.
	NpmDependencies map[string]string `json:"npmDependencies,omitempty"`
	// EngineRange is a space-separated list of constraints against
	// engineVersion, e.g. ">=1.0.0 <2.0.0". Empty means the contract's
	// defaultEngineRange.
	EngineRange string `json:"engineRange"`
	// Components is the legacy alias for frontends.admin.components.
	Components []string `json:"components,omitempty"`
	// Frontends declares per-target components (admin, app, wxapp, aliapp).
	Frontends *Frontends `json:"frontends,omitempty"`
	Builtin   bool       `json:"builtin,omitempty"`
}

// TargetComponents lists the components a plugin contributes to one frontend
// target.
type TargetComponents struct {
	Components []string `json:"components"`
}

// Frontends groups the per-target component lists.
type Frontends struct {
	Admin  *TargetComponents `json:"admin,omitempty"`
	App    *TargetComponents `json:"app,omitempty"`
	Wxapp  *TargetComponents `json:"wxapp,omitempty"`
	Aliapp *TargetComponents `json:"aliapp,omitempty"`
}

// AdminComponents returns the normalized admin page components, accepting
// either the legacy top-level components list or frontends.admin.components.
func (m Manifest) AdminComponents() []string {
	if len(m.Components) > 0 {
		return m.Components
	}
	if m.Frontends != nil && m.Frontends.Admin != nil {
		return m.Frontends.Admin.Components
	}
	return nil
}

// LoadManifest reads and strictly validates a manifest.json file.
func LoadManifest(path string) (Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("parse manifest: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Manifest{}, fmt.Errorf("parse manifest: trailing content")
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// LoadManifestWithEngine reads a manifest and validates it against the target
// host's engine contract instead of the CLI's built-in defaults.
func LoadManifestWithEngine(path string, engine EngineContract) (Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("parse manifest: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Manifest{}, fmt.Errorf("parse manifest: trailing content")
	}
	if err := m.ValidateAgainst(engine); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// WriteManifest writes m as indented JSON.
func WriteManifest(path string, m Manifest) error {
	if err := m.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

// Validate checks the manifest against the CLI's built-in contract. Callers
// validating against a concrete host checkout should use ValidateAgainst.
func (m Manifest) Validate() error {
	return m.ValidateAgainst(EngineContract{
		EngineVersion:         EngineVersion,
		DefaultEngineRange:    DefaultEngineRange,
		ManifestSchemaVersion: ManifestSchemaVersion,
		AllowedImportPrefixes: AllowedImportPrefixes,
	})
}

// ValidateAgainst checks id/version/components and that the target host's
// engineVersion satisfies EngineRange.
func (m Manifest) ValidateAgainst(engine EngineContract) error {
	if m.ManifestSchemaVersion < 0 || m.ManifestSchemaVersion > engine.ManifestSchemaVersion {
		return fmt.Errorf("manifest: manifestSchemaVersion %d is newer than supported %d (upgrade dzb)", m.ManifestSchemaVersion, engine.ManifestSchemaVersion)
	}
	if !ValidID(m.ID) {
		return fmt.Errorf("manifest: invalid id %q (want ^[a-z][a-z0-9]{2,15}$)", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("manifest: name is required")
	}
	if strings.TrimSpace(m.NameEN) == "" {
		return fmt.Errorf("manifest: nameEn is required")
	}
	if strings.TrimSpace(m.Description) == "" {
		return fmt.Errorf("manifest: description is required")
	}
	if strings.TrimSpace(m.DescriptionEN) == "" {
		return fmt.Errorf("manifest: descriptionEn is required")
	}
	if err := validateSemver(m.Version); err != nil {
		return fmt.Errorf("manifest: version: %w", err)
	}
	rangeExpr := strings.TrimSpace(m.EngineRange)
	if rangeExpr == "" {
		rangeExpr = engine.DefaultEngineRange
	}
	ok, err := SatisfiesEngineRange(engine.EngineVersion, rangeExpr)
	if err != nil {
		return fmt.Errorf("manifest: engineRange: %w", err)
	}
	if !ok {
		return fmt.Errorf("manifest: host engine %s does not satisfy engineRange %q", engine.EngineVersion, rangeExpr)
	}

	admin := m.AdminComponents()
	if m.Frontends != nil && m.Frontends.Admin != nil && len(m.Components) > 0 &&
		!sameStringSet(m.Components, m.Frontends.Admin.Components) {
		return fmt.Errorf("manifest: components and frontends.admin.components disagree")
	}
	if len(admin) == 0 && m.Frontends == nil {
		return fmt.Errorf("manifest: components must list at least one admin page path")
	}
	for _, c := range admin {
		if !adminComponentRe.MatchString(c) || strings.Contains(c, "..") {
			return fmt.Errorf("manifest: invalid component %q (want absolute path like /demo/index)", c)
		}
	}
	for _, target := range []struct {
		name string
		tc   *TargetComponents
	}{
		{"app", frontendTarget(m.Frontends, "app")},
		{"wxapp", frontendTarget(m.Frontends, "wxapp")},
		{"aliapp", frontendTarget(m.Frontends, "aliapp")},
	} {
		if target.tc == nil {
			continue
		}
		for _, c := range target.tc.Components {
			if !targetComponentRe.MatchString(c) || strings.Contains(c, "..") || strings.Contains(c, "\\") || strings.Contains(c, ":") || strings.HasPrefix(c, "/") {
				return fmt.Errorf("manifest: invalid %s component %q", target.name, c)
			}
		}
	}

	for _, dep := range m.DependsOn {
		if !ValidID(dep) {
			return fmt.Errorf("manifest: invalid dependsOn id %q", dep)
		}
	}
	depSet := make(map[string]bool, len(m.DependsOn))
	for _, dep := range m.DependsOn {
		if depSet[dep] {
			return fmt.Errorf("manifest: dependsOn lists %q more than once", dep)
		}
		depSet[dep] = true
	}
	for depID, spec := range m.DependsOnRepos {
		if !ValidID(depID) {
			return fmt.Errorf("manifest: invalid dependsOnRepos id %q", depID)
		}
		if !depSet[depID] {
			return fmt.Errorf("manifest: dependsOnRepos[%q] must also be listed in dependsOn", depID)
		}
		spec = strings.TrimSpace(spec)
		if spec == "" {
			return fmt.Errorf("manifest: dependsOnRepos[%q] is empty", depID)
		}
		repoPart, sub, _ := strings.Cut(spec, "#")
		if _, err := ParseRepoRef(repoPart, ""); err != nil {
			return fmt.Errorf("manifest: dependsOnRepos[%q]: %w", depID, err)
		}
		if _, err := cleanSubdir(sub); err != nil {
			return fmt.Errorf("manifest: dependsOnRepos[%q]: %w", depID, err)
		}
	}
	seenGo := make(map[string]bool, len(m.GoRequires))
	for _, entry := range m.GoRequires {
		e := strings.TrimSpace(entry)
		at := strings.LastIndex(e, "@")
		if at <= 0 || at == len(e)-1 {
			return fmt.Errorf("manifest: invalid goRequires entry %q (want module@version)", entry)
		}
		mod, ver := e[:at], e[at+1:]
		if !goModulePathPattern.MatchString(mod) {
			return fmt.Errorf("manifest: invalid goRequires module %q", mod)
		}
		if err := validateSemver(ver); err != nil {
			return fmt.Errorf("manifest: goRequires %q: %w", entry, err)
		}
		if seenGo[mod] {
			return fmt.Errorf("manifest: goRequires lists %q more than once", mod)
		}
		seenGo[mod] = true
	}
	for name, ver := range m.NpmDependencies {
		if !npmPackagePattern.MatchString(name) {
			return fmt.Errorf("manifest: invalid npmDependencies package %q", name)
		}
		v := strings.TrimSpace(ver)
		if v == "" || strings.HasPrefix(v, "-") || strings.ContainsAny(v, "\r\n\t") {
			return fmt.Errorf("manifest: invalid npmDependencies version for %q: %q", name, ver)
		}
	}
	if m.Builtin {
		return fmt.Errorf("manifest: builtin plugins are not delivered as packages")
	}
	return nil
}

func frontendTarget(f *Frontends, target string) *TargetComponents {
	if f == nil {
		return nil
	}
	switch target {
	case "admin":
		return f.Admin
	case "app":
		return f.App
	case "wxapp":
		return f.Wxapp
	case "aliapp":
		return f.Aliapp
	}
	return nil
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]int, len(a))
	for _, s := range a {
		seen[s]++
	}
	for _, s := range b {
		seen[s]--
		if seen[s] < 0 {
			return false
		}
	}
	return true
}

// PackageDirName returns the conventional top-level folder name inside a zip.
func (m Manifest) PackageDirName() string {
	return fmt.Sprintf("plugin-%s-v%s", m.ID, m.Version)
}
