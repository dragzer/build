package pluginpkg

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// EngineContract is the machine-readable host contract stored in
// <system>/backend/contracts/engine.json. The build CLI always validates a
// plugin against the contract of the target system checkout, never against
// whatever version the CLI itself was compiled with.
type EngineContract struct {
	EngineVersion         string   `json:"engineVersion"`
	DefaultEngineRange    string   `json:"defaultEngineRange"`
	ManifestSchemaVersion int      `json:"manifestSchemaVersion"`
	AllowedImportPrefixes []string `json:"allowedImportPrefixes"`
}

// EngineContractPath returns the canonical location of engine.json inside a
// system checkout.
func EngineContractPath(systemRoot string) string {
	return filepath.Join(systemRoot, "backend", "contracts", "engine.json")
}

// LoadEngineContract reads and validates engine.json from a system checkout.
func LoadEngineContract(systemRoot string) (EngineContract, error) {
	path := EngineContractPath(systemRoot)
	data, err := os.ReadFile(path)
	if err != nil {
		return EngineContract{}, fmt.Errorf("read engine contract: %w", err)
	}
	var c EngineContract
	if err := json.Unmarshal(data, &c); err != nil {
		return EngineContract{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return EngineContract{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Validate checks that the contract carries all required fields.
func (c EngineContract) Validate() error {
	if err := validateSemver(c.EngineVersion); err != nil {
		return fmt.Errorf("engineVersion: %w", err)
	}
	if c.DefaultEngineRange == "" {
		return fmt.Errorf("defaultEngineRange is required")
	}
	if c.ManifestSchemaVersion < 1 {
		return fmt.Errorf("manifestSchemaVersion must be >= 1")
	}
	for _, p := range c.AllowedImportPrefixes {
		if p == "" {
			return fmt.Errorf("allowedImportPrefixes contains an empty entry")
		}
	}
	return nil
}

// ManifestSchemaPath returns the canonical location of the manifest schema
// inside a system checkout.
func ManifestSchemaPath(systemRoot string) string {
	return filepath.Join(systemRoot, "backend", "contracts", "plugin-manifest.schema.json")
}

// LoadSchemaVersion reads manifestSchemaVersion from a plugin manifest schema
// file, verifying that the schema is readable JSON.
func LoadSchemaVersion(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	var doc struct {
		Properties map[string]struct {
			Maximum *int `json:"maximum"`
			Default *int `json:"default"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return 0, fmt.Errorf("parse %s: %w", path, err)
	}
	prop, ok := doc.Properties["manifestSchemaVersion"]
	if !ok {
		return 0, fmt.Errorf("%s: missing manifestSchemaVersion property", path)
	}
	if prop.Maximum != nil {
		return *prop.Maximum, nil
	}
	if prop.Default != nil {
		return *prop.Default, nil
	}
	return 0, fmt.Errorf("%s: manifestSchemaVersion has no maximum/default", path)
}
