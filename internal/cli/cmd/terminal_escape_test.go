package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const escDesc = "evil\x1b]52;c;ZXZpbA==\x07 \u009b31m end"

// escServer answers every registry call with data carrying terminal escapes.
func escServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body any
		switch r.URL.Path {
		case "/v1/packs", "/v1/packs/search":
			body = map[string]any{"packs": []map[string]string{{"name": "n\x1b[2J", "namespace": "ns\a", "description": escDesc}}}
		case "/v1/jobs", "/v1/jobs/search":
			body = map[string]any{"jobs": []map[string]string{{"name": "n\x1b[2J", "namespace": "ns\a", "description": escDesc}}}
		case "/v1/registries":
			body = map[string]any{"registries": []string{"ns\x1b[2J"}}
		default:
			body = map[string]any{
				"id": 19, "name": "n\x1b[2J", "namespace": "ns\a", "description": escDesc,
				"license": "MPL\x1b[2J", "repository_url": "https://x\a", "file_path": "a\x1b]0;b\x07",
				"tags":     []string{"t\x1b[1m", "ok"},
				"versions": []map[string]string{{"version": "1.0\x1b]0;pwn\x07"}},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// captureStdout runs fn and returns what it wrote to os.Stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		var sb strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			sb.Write(buf[:n])
			if err != nil {
				break
			}
		}
		done <- sb.String()
	}()
	func() {
		defer func() { os.Stdout = old }()
		fn()
	}()
	_ = w.Close()
	return <-done
}

func assertNoEscapes(t *testing.T, out string) {
	t.Helper()
	assert.NotEmpty(t, out)
	for _, bad := range []string{"\x1b", "\a", "\u009b"} {
		assert.NotContains(t, out, bad)
	}
}

func TestInfoAndListSanitiseServerText(t *testing.T) {
	srv := escServer(t)
	setupRegistry(t, srv.URL)
	tests := []struct {
		name string
		args []string
	}{
		{"pack info", []string{"pack", "info", "ns/p"}},
		{"job info", []string{"job", "info", "ns/p"}},
		{"pack list", []string{"pack", "list"}},
		{"job list", []string{"job", "list"}},
		{"pack search", []string{"pack", "list", "--search", "x"}},
		{"job search", []string{"job", "list", "--search", "x"}},
		{"registry browse", []string{"registry", "browse"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut string
			var err error
			stdout := captureStdout(t, func() {
				var o string
				o, errOut, err = runCLI(t, "", tt.args...)
				out = o
			})
			require.NoError(t, err)
			assertNoEscapes(t, stdout+out+errOut)
		})
	}
}

func TestInfoJSONKeepsExactString(t *testing.T) {
	srv := escServer(t)
	setupRegistry(t, srv.URL)
	stdout := captureStdout(t, func() {
		_, _, err := runCLI(t, "", "pack", "info", "ns/p", "--json")
		require.NoError(t, err)
	})
	var got struct{ Description string }
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	assert.Equal(t, escDesc, got.Description)
	assert.NotContains(t, stdout, "\x1b")
}

func TestInfoShowsResourceFields(t *testing.T) {
	srv := escServer(t)
	setupRegistry(t, srv.URL)
	for _, kind := range []string{"pack", "job"} {
		t.Run(kind, func(t *testing.T) {
			stdout := captureStdout(t, func() {
				_, _, err := runCLI(t, "", kind, "info", "ns/p")
				require.NoError(t, err)
			})
			for _, want := range []string{"ID:          19", "License:     MPL", "Repository:  https://x", "File path:   a", "Tags:        t", ", ok", "Versions:    1"} {
				assert.Contains(t, stdout, want)
			}
		})
	}

	stdout := captureStdout(t, func() {
		_, _, err := runCLI(t, "", "job", "info", "ns/p", "--json")
		require.NoError(t, err)
	})
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	for _, k := range []string{"id", "namespace", "license", "repository_url", "file_path", "tags"} {
		assert.Contains(t, got, k)
	}
}

func TestTruncateRunes(t *testing.T) {
	long := strings.Repeat("日", 51)
	tests := []struct {
		name, in, want string
	}{
		{"short", "abc", "abc"},
		{"exactly 50", strings.Repeat("a", 50), strings.Repeat("a", 50)},
		{"multi-byte over 50", long, strings.Repeat("日", 47) + "..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, truncateRunes(tt.in, 50))
		})
	}
}
