package cmd

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEdit(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantBody map[string]any
		wantOut  []string
	}{
		{
			"tags are trimmed, lowercased and replace all",
			[]string{"--tags", " Database, sql,,"},
			map[string]any{"tags": []any{"database", "sql"}},
			[]string{"Updated pack alice/mysql", "Tags:        database, sql", "ID:          7"},
		},
		{
			"empty tags clears them",
			[]string{"--tags", ""},
			map[string]any{"tags": []any{}},
			[]string{"Tags:        -"},
		},
		{
			"description and licence only",
			[]string{"--description", "MySQL 8", "--license", "MPL-2.0"},
			map[string]any{"description": "MySQL 8", "license": "MPL-2.0"},
			[]string{"Description: MySQL 8", "License:     MPL-2.0"},
		},
		{
			"empty description is sent to clear it",
			[]string{"--description", ""},
			map[string]any{"description": ""},
			nil,
		},
		{
			"repo and path",
			[]string{"--repo", "https://github.com/alice/new", "--path", "./packs/mysql/"},
			map[string]any{"repository_url": "https://github.com/alice/new", "file_path": "packs/mysql"},
			nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeRegistry(t)
			f.existing = existingRes("pack")
			setupAuth(t, f.URL)

			out, errOut, err := runCLI(t, "", append([]string{"pack", "edit", "alice/mysql"}, tt.args...)...)
			require.NoError(t, err, errOut)
			var body map[string]any
			require.NoError(t, json.Unmarshal([]byte(f.bodies["PATCH /v1/resources/7"]), &body))
			assert.Equal(t, tt.wantBody, body, "only the flags given are sent")
			for _, w := range tt.wantOut {
				assert.Contains(t, out, w)
			}
			noLeak(t, out, errOut, err)
		})
	}
}

func TestEditErrors(t *testing.T) {
	tests := []struct {
		name    string
		kind    string
		args    []string
		setup   func(*fakeRegistry)
		wantErr string
		patched bool
	}{
		{"no flags", "pack", nil, nil, "nothing to change", false},
		{"bad ref", "pack", []string{"--tags", "a"}, nil, "expected NAMESPACE/NAME", false},
		{"empty repo", "pack", []string{"--repo", " "}, nil, "--repo must not be empty", false},
		{"path escapes repo", "pack", []string{"--path", "../x"}, nil, "must stay inside the repository", false},
		{"not found", "pack", []string{"--tags", "ab"}, func(f *fakeRegistry) { f.existing = nil }, "pack alice/mysql not found", false},
		{"wrong kind", "job", []string{"--tags", "ab"}, nil, `use "ramble pack edit"`, false},
		{"server rejects tags", "pack", []string{"--tags", "ab"}, func(f *fakeRegistry) { f.patchErr = 422 }, "must be lowercase", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeRegistry(t)
			f.existing = existingRes("pack")
			if tt.setup != nil {
				tt.setup(f)
			}
			setupAuth(t, f.URL)
			ref := "alice/mysql"
			if tt.name == "bad ref" {
				ref = "mysql"
			}
			out, errOut, err := runCLI(t, "", append([]string{tt.kind, "edit", ref}, tt.args...)...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.Equal(t, tt.patched, f.called("PATCH /v1/resources/7"))
			noLeak(t, out, errOut, err)
		})
	}
}
