package pluginpkg

import (
	"os"
	"path/filepath"
)

// Conventional paths inside a delivered plugin package (relative to the
// package root plugin-<id>-v<ver>/ or to an independent plugin repository).
const (
	ManifestFileName   = "manifest.json"
	BackendDirName     = "backend"
	FrontendDirName    = "frontend"
	FrontendPagesDir   = "frontend/pages"
	FrontendLocalesDir = "frontend/locales"
	// FrontendPageMapFile records every page-map entry the plugin owns
	// (component → module/export), including fixed routes that are not menu
	// pages. Optional: packages without it fall back to manifest components.
	FrontendPageMapFile = "frontend/page-map.json"
	// StagingManifestFile records what assemble wrote into a staging tree.
	StagingManifestFile = ".dragz-assemble-manifest.json"
)

// AdminFrontendLayout locates the admin frontend assets inside a plugin
// package. Two layouts are accepted:
//
//	legacy single-target: frontend/{pages,shared,locales,page-map.json}
//	multi-target:         frontend/admin/{pages,shared,locales,page-map.json}
//
// The namespaced layout wins when frontend/admin exists.
type AdminFrontendLayout struct {
	PagesDir    string
	SharedDir   string
	LocalesDir  string
	PageMapFile string
}

// ResolveAdminFrontendLayout returns the admin frontend layout of pkgRoot.
func ResolveAdminFrontendLayout(pkgRoot string) AdminFrontendLayout {
	base := filepath.Join(pkgRoot, FrontendDirName)
	if info, err := os.Stat(filepath.Join(base, "admin")); err == nil && info.IsDir() {
		base = filepath.Join(base, "admin")
	}
	return AdminFrontendLayout{
		PagesDir:    filepath.Join(base, "pages"),
		SharedDir:   filepath.Join(base, "shared"),
		LocalesDir:  filepath.Join(base, "locales"),
		PageMapFile: filepath.Join(base, "page-map.json"),
	}
}
