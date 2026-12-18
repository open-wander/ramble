package pack

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeVarFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestParseVarFile(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		content  string
		expected map[string]any
	}{
		{
			name: "hcl scalars",
			file: "vars.hcl",
			content: `// comment on the first line
count       = 3
tls_disable = true
image       = "openbao/openbao:2.4.1"
`,
			expected: map[string]any{"count": float64(3), "tls_disable": true, "image": "openbao/openbao:2.4.1"},
		},
		{
			name:     "hcl first line is an assignment",
			file:     "vars.hcl",
			content:  "count = 1\n",
			expected: map[string]any{"count": float64(1)},
		},
		{
			name: "hcl list and object",
			file: "vars.hcl",
			content: `hosts = ["a.example.org", "b.example.org"]
resources = {
  cpu    = 500
  memory = 256
}
`,
			expected: map[string]any{
				"hosts":     []any{"a.example.org", "b.example.org"},
				"resources": map[string]any{"cpu": float64(500), "memory": float64(256)},
			},
		},
		{
			name:     "hcl null",
			file:     "vars.hcl",
			content:  "token = null\n",
			expected: map[string]any{"token": nil},
		},
		{
			name:     "hcl pack-qualified keys",
			file:     "vars.hcl",
			content:  "openbao.count = 5\nopenbao.hosts = [\"a\"]\n",
			expected: map[string]any{"count": float64(5), "hosts": []any{"a"}},
		},
		{
			name:     "hcl mixed qualified and plain keys",
			file:     "vars.hcl",
			content:  "openbao.count = 5\nimage = \"x\"\n",
			expected: map[string]any{"count": float64(5), "image": "x"},
		},
		{
			name:     "json",
			file:     "vars.json",
			content:  `{"count": 3, "hosts": ["a"], "tls_disable": false}`,
			expected: map[string]any{"count": float64(3), "hosts": []any{"a"}, "tls_disable": false},
		},
		{
			name:     "json pack-qualified key",
			file:     "vars.json",
			content:  `{"openbao.count": 3}`,
			expected: map[string]any{"count": float64(3)},
		},
		{
			name:     "other extension holding json",
			file:     "vars.txt",
			content:  `{"count": 3}`,
			expected: map[string]any{"count": float64(3)},
		},
		{
			name:     "other extension holding hcl",
			file:     "vars",
			content:  "count = 3\n",
			expected: map[string]any{"count": float64(3)},
		},
		{
			name:     "empty hcl file",
			file:     "vars.hcl",
			content:  "",
			expected: map[string]any{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseVarFile(writeVarFile(t, tt.file, tt.content), "openbao")
			require.NoError(t, err)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestParseVarFileErrors(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		content  string
		packName string
		contains []string
	}{
		{
			name:     "hcl syntax error reports file, line and column",
			file:     "bad.hcl",
			content:  "count = 3\nimage = \n",
			packName: "openbao",
			contains: []string{"bad.hcl:2,"},
		},
		{
			name:     "hcl syntax error on the first line reports its own column",
			file:     "bad.hcl",
			content:  "count = = 3\n",
			packName: "openbao",
			contains: []string{"bad.hcl:1,9"},
		},
		{
			name:     "variable reference",
			file:     "vars.hcl",
			content:  "count = var.other\n",
			packName: "openbao",
			contains: []string{"vars.hcl:1,", "Variables not allowed"},
		},
		{
			name:     "function call",
			file:     "vars.hcl",
			content:  "image = upper(\"x\")\n",
			packName: "openbao",
			contains: []string{"vars.hcl:1,", "Function calls not allowed"},
		},
		{
			name:     "prefix of another pack",
			file:     "vars.hcl",
			content:  "postgres.count = 3\n",
			packName: "openbao",
			contains: []string{`"postgres.count"`, `"openbao"`},
		},
		{
			name:     "dependency path",
			file:     "vars.hcl",
			content:  "openbao.db.count = 3\n",
			packName: "openbao",
			contains: []string{`"openbao.db.count"`},
		},
		{
			name:     "qualified key without pack metadata",
			file:     "vars.hcl",
			content:  "openbao.count = 3\n",
			packName: "",
			contains: []string{`"openbao.count"`},
		},
		{
			name:     "json prefix of another pack",
			file:     "vars.json",
			content:  `{"postgres.count": 3}`,
			packName: "openbao",
			contains: []string{`"postgres.count"`},
		},
		{
			name:     "same variable with and without prefix",
			file:     "vars.hcl",
			content:  "count = 1\nopenbao.count = 3\n",
			packName: "openbao",
			contains: []string{`"count"`, "more than once"},
		},
		{
			name:     "indexed key",
			file:     "vars.hcl",
			content:  "hosts[0] = \"a\"\n",
			packName: "openbao",
			contains: []string{"vars.hcl:1,1", "Invalid variable name"},
		},
		{
			name:     "numeric key",
			file:     "vars.hcl",
			content:  "count = 1\n2 = 3\n",
			packName: "openbao",
			contains: []string{"vars.hcl:2,1", "Invalid variable name"},
		},
		{
			name:     "same key twice",
			file:     "vars.hcl",
			content:  "count = 1\ncount = 3\n",
			packName: "openbao",
			contains: []string{"vars.hcl", `"count"`, "more than once"},
		},
		{
			name:     "invalid json in a json file",
			file:     "vars.json",
			content:  `{"count": }`,
			packName: "openbao",
			contains: []string{"vars.json"},
		},
		{
			name:     "neither json nor hcl",
			file:     "vars.txt",
			content:  "count 3\n",
			packName: "openbao",
			contains: []string{"vars.txt"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseVarFile(writeVarFile(t, tt.file, tt.content), tt.packName)
			require.Error(t, err)
			for _, s := range tt.contains {
				assert.Contains(t, err.Error(), s)
			}
		})
	}
}

func TestParseVarFileMissing(t *testing.T) {
	_, err := ParseVarFile(filepath.Join(t.TempDir(), "absent.hcl"), "openbao")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read var file")
}
