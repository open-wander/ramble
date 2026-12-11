package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// assetPackages maps each vendored file's name prefix to the npm package it
// comes from. A new file in public/assets needs an entry here and in
// package.json.
var assetPackages = map[string]string{
	"dompurify":        "dompurify",
	"marked":           "marked",
	"htmx":             "htmx.org",
	"hyperscript":      "hyperscript.org",
	"hljs":             "highlight.js",
	"hljs-bash":        "highlight.js",
	"hljs-json":        "highlight.js",
	"hljs-yaml":        "highlight.js",
	"hljs-github-dark": "highlight.js",
}

var assetNameRE = regexp.MustCompile(`^([a-z-]+)@([0-9][0-9A-Za-z.+-]*)\.min\.(js|css)$`)

// TestVendoredAssetsMatchPackageJSON keeps package.json, which exists only so
// dependency scanners and Dependabot see the browser libraries, in step with
// the files actually served. A Dependabot bump of package.json fails here
// until the file in public/assets is replaced.
func TestVendoredAssetsMatchPackageJSON(t *testing.T) {
	root := filepath.Join("..", "..")
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		t.Fatal(err)
	}
	var lock struct {
		Packages map[string]struct {
			Version string `json:"version"`
		} `json:"packages"`
	}
	data, err = os.ReadFile(filepath.Join(root, "package-lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		t.Fatal(err)
	}
	for name, version := range pkg.Dependencies {
		if got := lock.Packages["node_modules/"+name].Version; got != version {
			t.Errorf("package-lock.json has %s %q, package.json %q: run npm install --package-lock-only --ignore-scripts", name, got, version)
		}
	}

	entries, err := os.ReadDir(filepath.Join(root, "public", "assets"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		m := assetNameRE.FindStringSubmatch(e.Name())
		if m == nil {
			t.Errorf("public/assets/%s is not named <name>@<version>.min.js or .css", e.Name())
			continue
		}
		npm, ok := assetPackages[m[1]]
		if !ok {
			t.Errorf("public/assets/%s has no npm package in assetPackages", e.Name())
			continue
		}
		want, ok := pkg.Dependencies[npm]
		if !ok {
			t.Errorf("public/assets/%s: %s is missing from package.json", e.Name(), npm)
			continue
		}
		if m[2] != want {
			t.Errorf("public/assets/%s is version %s, package.json lists %s %s", e.Name(), m[2], npm, want)
		}
		seen[npm] = true
	}
	for name := range pkg.Dependencies {
		if !seen[name] {
			t.Errorf("package.json lists %s, but no file in public/assets comes from it", name)
		}
	}
}

// TestTemplatesReferenceExistingAssets catches a template left pointing at a
// file that was replaced by a newer version.
func TestTemplatesReferenceExistingAssets(t *testing.T) {
	root := filepath.Join("..", "..")
	ref := regexp.MustCompile(`/public/assets/([^"'\s]+)`)
	err := filepath.WalkDir(filepath.Join(root, "views"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path) // #nosec G304 -- walking the repository's own views directory
		if err != nil {
			return err
		}
		for _, m := range ref.FindAllStringSubmatch(string(data), -1) {
			if _, err := os.Stat(filepath.Join(root, "public", "assets", m[1])); err != nil {
				t.Errorf("%s references /public/assets/%s, which does not exist", path, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
