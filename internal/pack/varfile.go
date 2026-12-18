package pack

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// ParseVarFile reads a --var-file. A .hcl file is HCL, a .json file is JSON,
// and any other file is tried as JSON, then HCL. Values come back as the
// types encoding/json produces, so a variable renders the same from either
// format. A key may carry the pack's own name as a prefix ("openbao.count"),
// as nomad-pack's original var-file format did; the prefix is removed.
// Note: Path is explicitly provided by CLI user via --var-file flag
func ParseVarFile(path, packName string) (map[string]any, error) {
	cleanPath := filepath.Clean(path)

	// G304: Path is explicitly provided by user via CLI --var-file flag.
	content, err := os.ReadFile(cleanPath) //#nosec G304 -- user-provided CLI path via --var-file flag
	if err != nil {
		return nil, fmt.Errorf("failed to read var file: %w", err)
	}

	var raw map[string]any
	switch strings.ToLower(filepath.Ext(cleanPath)) {
	case ".hcl":
		raw, err = parseHCLVarFile(cleanPath, content)
	case ".json":
		raw, err = parseJSONVarFile(cleanPath, content)
	default:
		if raw, err = parseJSONVarFile(cleanPath, content); err != nil {
			raw, err = parseHCLVarFile(cleanPath, content)
		}
	}
	if err != nil {
		return nil, err
	}
	return unqualifyVarKeys(raw, packName)
}

func parseJSONVarFile(path string, content []byte) (map[string]any, error) {
	var vars map[string]any
	if err := json.Unmarshal(content, &vars); err != nil {
		return nil, fmt.Errorf("%s: invalid JSON: %w", path, err)
	}
	return vars, nil
}

// hclVarFilePrefix wraps the file in an object constructor, as nomad-pack
// does, so that dotted keys such as openbao.count parse. It shares the first
// line with the file, so only first-line columns need adjusting in errors.
const hclVarFilePrefix = "v = {"

func parseHCLVarFile(path string, content []byte) (map[string]any, error) {
	src := append([]byte(hclVarFilePrefix), content...)
	src = append(src, "\n}\n"...)

	file, diags := hclsyntax.ParseConfig(src, path, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, hclVarFileError(diags)
	}
	attrs, diags := file.Body.JustAttributes()
	if diags.HasErrors() {
		return nil, hclVarFileError(diags)
	}
	items, diags := hcl.ExprMap(attrs["v"].Expr)
	if diags.HasErrors() {
		return nil, hclVarFileError(diags)
	}

	vars := make(map[string]any, len(items))
	for _, item := range items {
		key, diags := hclVarFileKey(item.Key)
		if diags.HasErrors() {
			return nil, hclVarFileError(diags)
		}
		val, diags := item.Value.Value(nil)
		if diags.HasErrors() {
			return nil, hclVarFileError(diags)
		}
		if _, dup := vars[key]; dup {
			return nil, fmt.Errorf("%s: variable %q is set more than once", path, key)
		}
		// Through JSON, so values have the same Go types as a JSON var file.
		b, err := ctyjson.Marshal(val, val.Type())
		if err != nil {
			return nil, fmt.Errorf("%s: variable %q: %w", path, key, err)
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, fmt.Errorf("%s: variable %q: %w", path, key, err)
		}
		vars[key] = v
	}
	return vars, nil
}

// hclVarFileKey returns a key as written: a bare or dotted name, or a
// quoted string.
func hclVarFileKey(expr hcl.Expression) (string, hcl.Diagnostics) {
	if trav, diags := hcl.AbsTraversalForExpr(expr); !diags.HasErrors() {
		parts := []string{trav.RootName()}
		for _, step := range trav[1:] {
			attr, ok := step.(hcl.TraverseAttr)
			if !ok {
				return "", invalidVarName(expr)
			}
			parts = append(parts, attr.Name)
		}
		return strings.Join(parts, "."), nil
	}
	val, diags := expr.Value(nil)
	if diags.HasErrors() {
		return "", diags
	}
	if val.IsNull() || !val.IsKnown() || val.Type() != cty.String {
		return "", invalidVarName(expr)
	}
	return val.AsString(), nil
}

func invalidVarName(expr hcl.Expression) hcl.Diagnostics {
	return hcl.Diagnostics{{
		Severity: hcl.DiagError,
		Summary:  "Invalid variable name",
		Detail:   "A variable name is NAME or PACK.NAME.",
		Subject:  expr.Range().Ptr(),
	}}
}

// hclVarFileError reports diagnostics against the file as the user wrote it.
func hclVarFileError(diags hcl.Diagnostics) error {
	for _, d := range diags {
		unwrapRange(d.Subject)
		unwrapRange(d.Context)
	}
	return diags
}

func unwrapRange(r *hcl.Range) {
	if r == nil {
		return
	}
	for _, p := range []*hcl.Pos{&r.Start, &r.End} {
		if p.Line == 1 {
			p.Column = max(1, p.Column-len(hclVarFilePrefix))
			p.Byte = max(0, p.Byte-len(hclVarFilePrefix))
		} else {
			p.Byte -= len(hclVarFilePrefix)
		}
	}
}

// unqualifyVarKeys removes the pack's own name from PACK.NAME keys. Any other
// dotted key is an error: ramble has no dependency packs, and an ignored
// override would render the pack with a value the user did not ask for.
func unqualifyVarKeys(raw map[string]any, packName string) (map[string]any, error) {
	vars := make(map[string]any, len(raw))
	for key, val := range raw {
		name := key
		if before, after, found := strings.Cut(key, "."); found {
			if packName == "" {
				return nil, fmt.Errorf("var file key %q: the pack has no name in metadata.hcl, so keys must be NAME", key)
			}
			if before != packName || strings.Contains(after, ".") {
				return nil, fmt.Errorf("var file key %q: use NAME or %s.NAME for pack %q", key, packName, packName)
			}
			name = after
		}
		if _, dup := vars[name]; dup {
			return nil, fmt.Errorf("var file sets variable %q more than once", name)
		}
		vars[name] = val
	}
	return vars, nil
}
