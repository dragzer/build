package pluginpkg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// engineContract mirrors backend/schemas/engine.json. The JSON file is the
// source of truth shared with the standalone dragzer-build CLI; the constants
// in version.go are a transitional convenience kept in sync by this test.
type engineContract struct {
	EngineVersion         string   `json:"engineVersion"`
	DefaultEngineRange    string   `json:"defaultEngineRange"`
	ManifestSchemaVersion int      `json:"manifestSchemaVersion"`
	AllowedImportPrefixes []string `json:"allowedImportPrefixes"`
}

func loadEngineContract(t *testing.T) engineContract {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "schemas", "engine.json"))
	if err != nil {
		t.Fatalf("read schemas/engine.json: %v", err)
	}
	var c engineContract
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatalf("parse schemas/engine.json: %v", err)
	}
	return c
}

func TestEngineContractMatchesHostConstants(t *testing.T) {
	c := loadEngineContract(t)
	if c.EngineVersion != EngineVersion {
		t.Fatalf("schemas/engine.json engineVersion=%q, pluginpkg.EngineVersion=%q; update both together", c.EngineVersion, EngineVersion)
	}
	if c.DefaultEngineRange != DefaultEngineRange {
		t.Fatalf("schemas/engine.json defaultEngineRange=%q, pluginpkg.DefaultEngineRange=%q; update both together", c.DefaultEngineRange, DefaultEngineRange)
	}
	if c.ManifestSchemaVersion != ManifestSchemaVersion {
		t.Fatalf("schemas/engine.json manifestSchemaVersion=%d, pluginpkg.ManifestSchemaVersion=%d; update both together", c.ManifestSchemaVersion, ManifestSchemaVersion)
	}
	if !reflect.DeepEqual(c.AllowedImportPrefixes, AllowedImportPrefixes) {
		t.Fatalf("schemas/engine.json allowedImportPrefixes=%v, pluginpkg.AllowedImportPrefixes=%v; update both together", c.AllowedImportPrefixes, AllowedImportPrefixes)
	}
}

func TestManifestSchemaCoversStructFields(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "schemas", "plugin-manifest.schema.json"))
	if err != nil {
		t.Fatalf("read plugin-manifest.schema.json: %v", err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse plugin-manifest.schema.json: %v", err)
	}
	// Every JSON field accepted by Manifest must be documented in the schema;
	// a new field without a schema entry would silently diverge from the
	// standalone build CLI's validator.
	typ := reflect.TypeOf(Manifest{})
	for i := 0; i < typ.NumField(); i++ {
		tag := typ.Field(i).Tag.Get("json")
		name, _, _ := cutJSONTag(tag)
		if name == "" || name == "-" {
			continue
		}
		if _, ok := schema.Properties[name]; !ok {
			t.Errorf("Manifest field %q is missing from plugin-manifest.schema.json properties", name)
		}
	}
}

func cutJSONTag(tag string) (string, string, bool) {
	for i := 0; i < len(tag); i++ {
		if tag[i] == ',' {
			return tag[:i], tag[i+1:], true
		}
	}
	return tag, "", false
}
