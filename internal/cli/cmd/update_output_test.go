package cmd

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/cli/update"
)

// With the check disabled there is nothing to report, so PersistentPostRun
// writes nothing to stderr, and the version command never writes update text
// to stdout.
func TestUpdateNoticeNeverOnStdout(t *testing.T) {
	t.Setenv("RAMBLE_NO_UPDATE_CHECK", "1")
	oldPending := pendingUpdate
	pendingUpdate = update.Start("v0.0.1")
	t.Cleanup(func() { pendingUpdate = oldPending })

	stdoutR, stdoutW, err := os.Pipe()
	require.NoError(t, err)
	stderrR, stderrW, err := os.Pipe()
	require.NoError(t, err)
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdoutW, stderrW

	rootCmd.PersistentPostRun(rootCmd, nil)
	versionCmd.Run(versionCmd, nil)

	os.Stdout, os.Stderr = oldOut, oldErr
	require.NoError(t, stdoutW.Close())
	require.NoError(t, stderrW.Close())
	out, _ := io.ReadAll(stdoutR)
	errOut, _ := io.ReadAll(stderrR)

	assert.Empty(t, errOut)
	assert.Contains(t, string(out), "ramble ")
	assert.NotContains(t, string(out), "new version")
	assert.NotContains(t, string(out), "To update")
}

// A report from the cache goes to stderr, never to stdout.
func TestUpdateNoticeGoesToStderr(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("RAMBLE_NO_UPDATE_CHECK", "")
	t.Setenv("CI", "")
	cacheDir, err := os.UserCacheDir()
	require.NoError(t, err)
	path := filepath.Join(cacheDir, "ramble", "update-check.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	today := time.Now().UTC().Format("2006-01-02")
	cache := `{"checked":"` + today + `","file":{"product":"ramble","latest":"0.7.0",` +
		`"release_notes_url":"https://github.com/open-wander/ramble/releases/tag/v0.7.0",` +
		`"advisories":[{"id":"GHSA-2222-3333-4444","introduced":"0.0.0","fixed":"0.6.1",` +
		`"severity":"high","url":"https://github.com/open-wander/ramble/security/advisories/GHSA-2222-3333-4444"}]}}`
	require.NoError(t, os.WriteFile(path, []byte(cache), 0o600))

	oldPending := pendingUpdate
	pendingUpdate = update.Start("v0.6.0")
	t.Cleanup(func() { pendingUpdate = oldPending })
	require.NotNil(t, pendingUpdate)

	stdoutR, stdoutW, err := os.Pipe()
	require.NoError(t, err)
	stderrR, stderrW, err := os.Pipe()
	require.NoError(t, err)
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdoutW, stderrW
	rootCmd.PersistentPostRun(rootCmd, nil)
	os.Stdout, os.Stderr = oldOut, oldErr
	require.NoError(t, stdoutW.Close())
	require.NoError(t, stderrW.Close())
	out, _ := io.ReadAll(stdoutR)
	errOut, _ := io.ReadAll(stderrR)

	assert.Empty(t, out)
	assert.Contains(t, string(errOut), "A new version is available: 0.7.0")
	assert.Contains(t, string(errOut), "Security advisory GHSA-2222-3333-4444 (high) affects ramble 0.6.0")
}
