package pluginpkg

import (
	"path/filepath"
)

// Conventional paths inside a delivered plugin package (relative to the
// package root plugin-<id>-v<ver>/ or to an independent plugin repository).
const (
	ManifestFileName = "manifest.json"
	ServerDirName    = "server"
	AdminDirName     = "admin"
	AdminPagesDir    = "admin/pages"
	AdminLocalesDir  = "admin/locales"
	// AdminPageMapFile records every page-map entry the plugin owns
	// (component → module/export), including fixed routes that are not menu
	// pages. Optional: packages without it fall back to manifest components.
	AdminPageMapFile = "admin/page-map.json"
	// StagingManifestFile records what assemble wrote into a staging tree.
	StagingManifestFile = ".dragz-assemble-manifest.json"
)

// AdminLayout locates the admin frontend assets inside a plugin package:
//
//	admin/{pages,shared,locales,page-map.json}
type AdminLayout struct {
	PagesDir    string
	SharedDir   string
	LocalesDir  string
	PageMapFile string
}

// ResolveAdminLayout returns the admin frontend layout of pkgRoot.
func ResolveAdminLayout(pkgRoot string) AdminLayout {
	base := filepath.Join(pkgRoot, AdminDirName)
	return AdminLayout{
		PagesDir:    filepath.Join(base, "pages"),
		SharedDir:   filepath.Join(base, "shared"),
		LocalesDir:  filepath.Join(base, "locales"),
		PageMapFile: filepath.Join(base, "page-map.json"),
	}
}
