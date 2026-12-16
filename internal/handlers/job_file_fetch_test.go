package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCandidateRefs(t *testing.T) {
	tests := []struct {
		ref  string
		want []string
	}{
		{"v0.1.0", []string{"v0.1.0", "main", "master"}},
		{"release/1.2", []string{"release/1.2", "main", "master"}},
		{"", []string{"main", "master"}},
		{"main", []string{"main", "master"}},
		{"master", []string{"main", "master"}},
		{"../../other/repo/main", []string{"main", "master"}},
		{"v1?x=1", []string{"main", "master"}},
		{"v1#frag", []string{"main", "master"}},
		{"/v1", []string{"main", "master"}},
		{"-v1", []string{"main", "master"}},
		{"v1/", []string{"main", "master"}},
		{"v 1", []string{"main", "master"}},
		{strings.Repeat("a", 256), []string{"main", "master"}},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			assert.Equal(t, tt.want, candidateRefs(tt.ref))
		})
	}
}

func TestRawFileURLs(t *testing.T) {
	refs := []string{"v1.0.0", "main"}

	t.Run("github", func(t *testing.T) {
		got, err := rawFileURLs("https://github.com/o/r", "jobs/a.nomad.hcl", refs)
		require.NoError(t, err)
		assert.Equal(t, []string{
			"https://raw.githubusercontent.com/o/r/v1.0.0/jobs/a.nomad.hcl",
			"https://raw.githubusercontent.com/o/r/main/jobs/a.nomad.hcl",
		}, got)
	})

	t.Run("gitlab", func(t *testing.T) {
		got, err := rawFileURLs("https://gitlab.com/g/sub/r", "jobs/a.nomad.hcl", []string{"v1+build"})
		require.NoError(t, err)
		assert.Equal(t, []string{
			"https://gitlab.com/api/v4/projects/g%2Fsub%2Fr/repository/files/jobs%2Fa.nomad.hcl/raw?ref=v1%2Bbuild",
		}, got)
	})

	t.Run("unsupported host", func(t *testing.T) {
		_, err := rawFileURLs("https://example.com/o/r", "a.nomad.hcl", refs)
		assert.ErrorIs(t, err, errUnsupportedHost)
	})
}

func TestFetchFirst(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte("content"))
		case "/down":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := srv.Client()

	t.Run("first 200 wins after a 404", func(t *testing.T) {
		got, found, err := fetchFirst(c, []string{srv.URL + "/missing", srv.URL + "/ok"})
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "content", got)
	})

	t.Run("all 404 is not found", func(t *testing.T) {
		_, found, err := fetchFirst(c, []string{srv.URL + "/a", srv.URL + "/b"})
		require.NoError(t, err)
		assert.False(t, found)
	})

	t.Run("a 503 makes the failure transient", func(t *testing.T) {
		_, found, err := fetchFirst(c, []string{srv.URL + "/a", srv.URL + "/down"})
		require.Error(t, err)
		assert.False(t, found)
		assert.False(t, isPermanentError(err), "a 503 must be retried: %v", err)
		assert.NotContains(t, err.Error(), srv.URL, "errors must not carry the URL")
	})

	t.Run("a request error makes the failure transient", func(t *testing.T) {
		_, _, err := fetchFirst(c, []string{"http://127.0.0.1:1/x"})
		require.Error(t, err)
		assert.False(t, isPermanentError(err))
	})
}

func TestFileNotFoundErrorMessage(t *testing.T) {
	err := &fileNotFoundError{file: "nomad-n8n.nomad.hcl", refs: []string{"v0.1.0", "main", "master"}}
	assert.Equal(t, "nomad-n8n.nomad.hcl not found in the repository (tried v0.1.0, main, master)", err.Error())
}

func TestFailureLevel(t *testing.T) {
	assert.Equal(t, slog.LevelWarn, failureLevel(&fileNotFoundError{file: "a", refs: []string{"main"}}))
	assert.Equal(t, slog.LevelWarn, failureLevel(errUnsupportedHost))
	assert.Equal(t, slog.LevelError, failureLevel(errors.New("unexpected response status 503")))
}

// A repository problem is logged at WARN, not ERROR: it is the resource's
// configuration, not a fault in Ramble.
func TestDownloadFailureLoggedAtWarn(t *testing.T) {
	buf, _ := captureAllLogs(t)
	_, err := downloadFileWithRetry(context.Background(), failFastRepoURL, "a.nomad.hcl", "v1")
	require.ErrorIs(t, err, errUnsupportedHost)

	line := requireMsg(t, buf, "download.failed")
	assert.Equal(t, "WARN", line["level"])
	assert.NotContains(t, buf.String(), `"level":"ERROR"`)
}

func TestJobFilePath(t *testing.T) {
	tests := []struct{ name, filePath, want string }{
		{"nomad-n8n", "", "nomad-n8n.nomad.hcl"},
		{"app.nomad.hcl", "", "app.nomad.hcl"},
		{"nomad-n8n", "n8n.nomad.hcl", "n8n.nomad.hcl"},
		{"nomad-n8n", "jobs/n8n.nomad.hcl", "jobs/n8n.nomad.hcl"},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, jobFilePath(tt.name, tt.filePath), "%s %q", tt.name, tt.filePath)
	}
}
