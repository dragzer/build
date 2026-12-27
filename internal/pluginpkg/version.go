// Package pluginpkg contains the pure file-operation implementation shared by
// the dragzer-build CLI: manifest validation, archive/local source loading,
// staging assembly, frontend patching, locale merging, dependency checks and
// plugin packaging.
//
// It intentionally imports no host module: the build repository is an
// independent Go module and talks to a system checkout only through files
// (backend/contracts/*.json, backend/plugins/all/all.go, page-map.tsx, ...).
package pluginpkg

// EngineVersion is the contract version this CLI was built against. It is a
// fallback for standalone commands (for example new-plugin, which scaffolds a
// manifest without a system checkout); validation against an existing host
// always reads <system>/backend/contracts/engine.json instead.
const EngineVersion = "1.0.0"

// DefaultEngineRange is written into new manifests when the author does not
// pin a narrower range. It accepts any 1.x host.
const DefaultEngineRange = ">=1.0.0 <2.0.0"

// ManifestSchemaVersion is the highest manifest format version this CLI
// understands. It corresponds to schemas/plugin-manifest.schema.json.
const ManifestSchemaVersion = 1

// AllowedImportPrefixes lists the host import paths plugins may use after
// assembly. The list is enforced by validate and check-imports.sh; the
// authoritative value is read from the target system's engine.json.
var AllowedImportPrefixes = []string{
	"dragz-admin/backend/internal/plugin",
	"dragz-admin/backend/internal/app",
	"dragz-admin/backend/internal/jobs",
	"dragz-admin/backend/internal/store",
	"dragz-admin/backend/internal/pluginstate",
	"dragz-admin/backend/internal/auditlog",
	"dragz-admin/backend/internal/pkg/ctxkey",
	"dragz-admin/backend/internal/pkg/errors",
	"dragz-admin/backend/migrations",
	"dragz-admin/backend/platform/eventbus",
	"dragz-admin/backend/platform/httpx",
}
