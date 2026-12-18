package render

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Packs written for nomad-pack use sprig functions; these must render the same way.
func TestRenderTemplateSprigFuncs(t *testing.T) {
	tests := []struct {
		name      string
		template  string
		variables map[string]any
		expected  string
	}{
		{"has", `[[ if has "raft" (var "seals" .) ]]yes[[ end ]]`, map[string]any{"seals": []any{"raft", "awskms"}}, "yes"},
		{"int", `[[ add (int (var "count" .)) 1 ]]`, map[string]any{"count": "2"}, "3"},
		{"list", `[[ list "a" "b" | toStringList ]]`, nil, `["a", "b"]`},
		{"dict", `[[ $d := dict "k" "v" ]][[ $d.k ]]`, nil, "v"},
		{"regexMatch", `[[ regexMatch "^v[0-9]+$" (var "tag" .) ]]`, map[string]any{"tag": "v12"}, "true"},
		{"hasPrefix", `[[ hasPrefix "nomad/" (var "path" .) ]]`, map[string]any{"path": "nomad/jobs"}, "true"},
		{"trimSuffix", `[[ trimSuffix "." (var "host" .) ]]`, map[string]any{"host": "example.org."}, "example.org"},
		{"nomad runtime template untouched", `{{ env "NOMAD_ALLOC_ID" }}`, nil, `{{ env "NOMAD_ALLOC_ID" }}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := engineWith(tt.variables)
			got, err := e.RenderTemplate(tt.template)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestRenderTemplateFailStopsRender(t *testing.T) {
	e := engineWith(map[string]any{"count": 2})
	_, err := e.RenderTemplate(`[[ if lt (var "count" .) 3 ]][[ fail "count must be at least 3" ]][[ end ]]`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "count must be at least 3")
}

// Ramble's own functions keep their behaviour where sprig has a function of the same name.
func TestRenderTemplateRambleFuncsOverrideSprig(t *testing.T) {
	e := engineWith(map[string]any{"text": "a\n\nb"})
	tests := []struct{ template, expected string }{
		// sprig's quote drops nil arguments and renders nothing.
		{`[[ var "missing" . | quote ]]`, `""`},
		// sprig's indent also pads blank lines.
		{`[[ var "text" . | indent 2 ]]`, "  a\n\n  b"},
		{`[[ var "text" . | nindent 2 ]]`, "\n  a\n\n  b"},
	}
	for _, tt := range tests {
		got, err := e.RenderTemplate(tt.template)
		require.NoError(t, err)
		assert.Equal(t, tt.expected, got, tt.template)
	}
}

func engineWith(vars map[string]any) *Engine {
	e := NewEngine()
	e.SetVariables(vars)
	return e
}
