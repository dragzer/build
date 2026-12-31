package pluginpkg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// extractPageLocale returns a minimal JSON object containing the pages keys
// owned by a plugin from a full admin locale file: pages.<id> plus any
// prefixed page groups such as pages.<id>_list. Missing keys yield an empty
// pages object.
func extractPageLocale(localePath, pluginID string) ([]byte, error) {
	raw, err := os.ReadFile(localePath)
	if err != nil {
		return nil, err
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("parse %s: %w", localePath, err)
	}
	pagesRaw, ok := root["pages"]
	if !ok {
		return []byte("{\n  \"pages\": {}\n}\n"), nil
	}
	var pages map[string]json.RawMessage
	if err := json.Unmarshal(pagesRaw, &pages); err != nil {
		return nil, fmt.Errorf("parse pages in %s: %w", localePath, err)
	}
	outPages := map[string]json.RawMessage{}
	prefix := pluginID + "_"
	for key, entry := range pages {
		if key == pluginID || strings.HasPrefix(key, prefix) {
			outPages[key] = entry
		}
	}
	out := map[string]any{"pages": outPages}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// mergePageLocale merges the plugin-owned pages keys from fragment into the
// host locale file without rewriting the whole JSON tree (preserves sibling
// key order).
func mergePageLocale(hostLocalePath string, fragment []byte, pluginID string) error {
	var frag struct {
		Pages map[string]json.RawMessage `json:"pages"`
	}
	if err := json.Unmarshal(fragment, &frag); err != nil {
		return fmt.Errorf("parse locale fragment: %w", err)
	}
	if len(frag.Pages) == 0 {
		return nil
	}

	raw, err := os.ReadFile(hostLocalePath)
	if err != nil {
		return err
	}
	s := strings.ReplaceAll(string(raw), "\r\n", "\n")

	keys := make([]string, 0, len(frag.Pages))
	for key := range frag.Pages {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		block, err := formatLocalePageBlock(key, frag.Pages[key])
		if err != nil {
			return err
		}
		merged, err := upsertLocalePageBlock(s, key, block)
		if err != nil {
			return fmt.Errorf("%s: %w", hostLocalePath, err)
		}
		s = merged
	}
	return os.WriteFile(hostLocalePath, []byte(s), 0o644)
}

// upsertLocalePageBlock replaces an existing pages.<key> object in s, or
// inserts the block right after the opening of the pages object.
func upsertLocalePageBlock(s, key, block string) (string, error) {
	const pagesOpen = `"pages": {`
	i := strings.Index(s, pagesOpen)
	if i < 0 {
		return "", fmt.Errorf("cannot find pages object")
	}
	pagesStart := i + len(pagesOpen)
	pagesEnd, err := findMatchingBrace(s, pagesStart-1)
	if err != nil {
		return "", err
	}
	keyMarker := fmt.Sprintf(`"%s": {`, key)
	if idx := strings.Index(s[pagesStart:pagesEnd], keyMarker); idx >= 0 {
		abs := pagesStart + idx
		end, err := findMatchingBrace(s, abs+len(keyMarker)-1)
		if err != nil {
			return "", err
		}
		// Include trailing comma if present.
		replaceEnd := end + 1
		if replaceEnd < len(s) && s[replaceEnd] == ',' {
			replaceEnd++
		}
		for replaceEnd < len(s) && (s[replaceEnd] == '\n' || s[replaceEnd] == '\r') {
			replaceEnd++
		}
		return s[:abs] + block + ",\n" + s[replaceEnd:], nil
	}
	// Insert after "pages": {
	return s[:pagesStart] + "\n    " + block + "," + s[pagesStart:], nil
}

func formatLocalePageBlock(pluginID string, entry json.RawMessage) (string, error) {
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, entry, "    ", "  "); err != nil {
		return "", err
	}
	body := pretty.String()
	// json.Indent on an object keeps the leading '{'; strip indent on first line.
	return fmt.Sprintf(`"%s": %s`, pluginID, body), nil
}

func findMatchingBrace(s string, openIdx int) (int, error) {
	if openIdx < 0 || openIdx >= len(s) || s[openIdx] != '{' {
		return -1, fmt.Errorf("expected '{' at %d", openIdx)
	}
	depth := 0
	inString := false
	escape := false
	for i := openIdx; i < len(s); i++ {
		c := s[i]
		if inString {
			if escape {
				escape = false
				continue
			}
			if c == '\\' {
				escape = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, nil
			}
		}
	}
	return -1, fmt.Errorf("unbalanced braces")
}

// componentToPageDir maps a Menu Component such as "/system/user/index" → "system/user".
func componentToPageDir(component string) (string, error) {
	c := strings.Trim(component, "/")
	if c == "" || strings.Contains(c, "..") {
		return "", fmt.Errorf("invalid component %q", component)
	}
	parts := strings.Split(c, "/")
	if len(parts) == 0 {
		return "", fmt.Errorf("invalid component %q", component)
	}
	if parts[len(parts)-1] == "index" && len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	return strings.Join(parts, "/"), nil
}

// mergePluginMetaLocale writes the plugin's display name and description into
// the host backend locale packs as plugin.<id>.name / plugin.<id>.desc. The
// plugin center reads those keys through the request-language translator, so
// manifest name/nameEn and description/descriptionEn drive both languages.
// Missing locale files are skipped (minimal test hosts); existing keys are
// replaced in place to preserve the host file's key order and formatting.
func mergePluginMetaLocale(hostBackendRoot string, manifest Manifest) error {
	if strings.TrimSpace(hostBackendRoot) == "" {
		return nil
	}
	return mergePluginMetaLocaleInto(filepath.Join(hostBackendRoot, "internal", "pkg", "i18n", "locale"), manifest)
}

// mergePluginMetaLocaleInto is mergePluginMetaLocale against an explicit
// locale directory, so zero-copy dev generation can merge into its own copy of
// the host locale packs without touching the source checkout.
func mergePluginMetaLocaleInto(localeDir string, manifest Manifest) error {
	prefix := "plugin." + manifest.ID + "."
	for _, entry := range []struct {
		file       string
		name, desc string
	}{
		{"zh.json", manifest.Name, manifest.Description},
		{"en.json", manifest.NameEN, manifest.DescriptionEN},
	} {
		path := filepath.Join(localeDir, entry.file)
		raw, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		var flat map[string]string
		if err := json.Unmarshal(raw, &flat); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		s := strings.ReplaceAll(string(raw), "\r\n", "\n")
		if s, err = upsertFlatLocaleString(s, prefix+"name", entry.name); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if s, err = upsertFlatLocaleString(s, prefix+"desc", entry.desc); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// upsertFlatLocaleString replaces one flat locale key in s, or appends it
// before the closing brace of the root object. It keeps the surrounding lines
// untouched so assembled hosts do not get a whole-file JSON reformat.
func upsertFlatLocaleString(s, key, value string) (string, error) {
	encodedKey, err := json.Marshal(key)
	if err != nil {
		return "", err
	}
	encodedVal, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	needle := string(encodedKey) + ":"
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, needle) {
			continue
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		comma := ""
		if strings.HasSuffix(trimmed, ",") {
			comma = ","
		}
		lines[i] = indent + needle + " " + string(encodedVal) + comma
		return strings.Join(lines, "\n"), nil
	}
	end := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == "}" {
			end = i
			break
		}
	}
	if end < 0 {
		return "", fmt.Errorf("cannot find closing brace")
	}
	for i := end - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			continue
		}
		if !strings.HasSuffix(trimmed, ",") {
			lines[i] += ","
		}
		break
	}
	newLine := "  " + needle + " " + string(encodedVal)
	lines = append(lines[:end], append([]string{newLine}, lines[end:]...)...)
	return strings.Join(lines, "\n"), nil
}
