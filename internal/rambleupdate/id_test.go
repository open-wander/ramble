package rambleupdate

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

func noEnv(string) (string, bool) { return "", false }

func optOut(k string) (string, bool) {
	if k == EnvNoUsageID {
		return "1", true
	}
	return "", false
}

func TestNewInstanceID(t *testing.T) {
	a, err := NewInstanceID()
	require.NoError(t, err)
	b, err := NewInstanceID()
	require.NoError(t, err)
	assert.Regexp(t, hex32, a)
	assert.NotEqual(t, a, b)
	assert.True(t, ValidInstanceID(a))
}

func TestValidInstanceID(t *testing.T) {
	assert.True(t, ValidInstanceID(goodID))
	for _, s := range []string{"", "xyz", "ABCDEF0123456789ABCDEF0123456789", goodID + "0", goodID[:31], goodID + "\n"} {
		assert.False(t, ValidInstanceID(s), s)
	}
}

func TestUsageIDDisabled(t *testing.T) {
	t.Setenv(EnvNoUsageID, "")
	assert.False(t, UsageIDDisabled())
	t.Setenv(EnvNoUsageID, "1")
	assert.True(t, UsageIDDisabled())
}

func TestInstanceIDCreateAndReuse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ramble")
	id := instanceIDAt(dir, noEnv)
	require.Regexp(t, hex32, id)

	path := filepath.Join(dir, "instance-id")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, id+"\n", string(data))
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	}

	assert.Equal(t, id, instanceIDAt(dir, noEnv))
	again, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, data, again)
}

func TestInstanceIDReplacesInvalid(t *testing.T) {
	for _, content := range []string{"", "xyz", "ABCDEF0123456789ABCDEF0123456789\n", goodID + "0\n"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "instance-id")
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		id := instanceIDAt(dir, noEnv)
		require.Regexp(t, hex32, id, content)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, id+"\n", string(data))
	}
}

func TestInstanceIDOptOutCreatesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ramble")
	assert.Empty(t, instanceIDAt(dir, optOut))
	_, err := os.Stat(dir)
	assert.True(t, os.IsNotExist(err), "directory must not be created")
}

func TestInstanceIDOptOutLeavesExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "instance-id")
	require.NoError(t, os.WriteFile(path, []byte(goodID+"\n"), 0o600))
	before, err := os.Stat(path)
	require.NoError(t, err)

	assert.Empty(t, instanceIDAt(dir, optOut))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, goodID+"\n", string(data))
	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, before.ModTime(), after.ModTime())
}

func TestInstanceIDLeavesConfigAlone(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	require.NoError(t, os.WriteFile(cfg, []byte(`{"token":"x"}`), 0o600))
	require.Regexp(t, hex32, instanceIDAt(dir, noEnv))
	data, err := os.ReadFile(cfg)
	require.NoError(t, err)
	assert.Equal(t, `{"token":"x"}`, string(data))
}

func TestInstanceIDRelativeDirRefused(t *testing.T) {
	t.Chdir(t.TempDir())
	assert.Empty(t, instanceIDAt(filepath.Join(".config", "ramble"), noEnv))
	_, err := os.Stat(".config")
	assert.True(t, os.IsNotExist(err))
}

func TestInstanceIDWriteFailureReturnsEmpty(t *testing.T) {
	base := t.TempDir()
	blocker := filepath.Join(base, "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	assert.Empty(t, instanceIDAt(filepath.Join(blocker, "ramble"), noEnv))
}

func TestCLIInstanceIDSurvivesCacheRemoval(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(home, "xdg")
	cache := filepath.Join(home, "cache")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv(EnvNoUsageID, "")

	id := CLIInstanceID()
	require.Regexp(t, hex32, id)
	_, err := os.Stat(filepath.Join(xdg, "ramble", "instance-id"))
	require.NoError(t, err)

	require.NoError(t, os.MkdirAll(filepath.Join(cache, "ramble"), 0o750))
	require.NoError(t, os.RemoveAll(filepath.Join(cache, "ramble")))
	assert.Equal(t, id, CLIInstanceID())
}

func TestCLIInstanceIDOptOut(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	t.Setenv(EnvNoUsageID, "1")
	assert.Empty(t, CLIInstanceID())
	_, err := os.Stat(filepath.Join(home, "xdg"))
	assert.True(t, os.IsNotExist(err))
}
