package pluginpkg

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// noiseDirs are directory names that never belong in a plugin package or a
// staging export: VCS metadata, dependency trees, build outputs and tool
// caches.
var noiseDirs = map[string]bool{
	".git":          true,
	"node_modules":  true,
	"dist":          true,
	".turbo":        true,
	".cache":        true,
	".next":         true,
	".workbuddy":    true,
	".workbuddy-ai": true,
	".screenshots":  true,
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

func copyDir(src, dst string) error {
	return copyDirWithOptions(src, dst, false)
}

// copyDirWithOptions copies src into dst, skipping VCS/dependency/build noise.
// Go test files are kept only when includeTests is true (test assembly for CI);
// production assembly and packaging drop them.
func copyDirWithOptions(src, dst string, includeTests bool) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dst, 0o755)
		}
		if d.IsDir() && noiseDirs[d.Name()] {
			return filepath.SkipDir
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		// Skip build/test noise that should never ship in a delivery zip.
		name := d.Name()
		if strings.HasSuffix(name, ".zip") {
			return nil
		}
		if strings.HasSuffix(name, "_test.go") && !includeTests {
			return nil
		}
		return copyFile(path, target)
	})
}

// resolvePageSource locates a plugin page under pagesRoot for a component's
// pageRel. A page is either a directory (pages/<rel>/index.tsx, the default
// layout) or a flat module file (pages/<rel>.tsx). It returns the source path
// and whether the source is a flat module file.
func resolvePageSource(pagesRoot, pageRel string) (string, bool, error) {
	dir := filepath.Join(pagesRoot, filepath.FromSlash(pageRel))
	if info, err := os.Stat(dir); err == nil {
		if info.IsDir() {
			return dir, false, nil
		}
	} else if !os.IsNotExist(err) {
		return "", false, err
	}
	file := dir + ".tsx"
	if info, err := os.Stat(file); err == nil && !info.IsDir() {
		return file, true, nil
	} else if err != nil && !os.IsNotExist(err) {
		return "", false, err
	}
	return "", false, fmt.Errorf("no page directory or .tsx module at %s", filepath.ToSlash(pageRel))
}

// copyFlatPage copies a flat page module (pages/<rel>.tsx) and its sibling
// test file (pages/<rel>.test.tsx) when present.
func copyFlatPage(srcPagesRoot, dstPagesRoot, pageRel string) error {
	rel := filepath.FromSlash(pageRel)
	if err := copyFile(filepath.Join(srcPagesRoot, rel+".tsx"), filepath.Join(dstPagesRoot, rel+".tsx")); err != nil {
		return err
	}
	testSrc := filepath.Join(srcPagesRoot, rel+".test.tsx")
	if info, err := os.Stat(testSrc); err == nil && !info.IsDir() {
		if err := copyFile(testSrc, filepath.Join(dstPagesRoot, rel+".test.tsx")); err != nil {
			return err
		}
	}
	return nil
}
