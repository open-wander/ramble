package rambleupdate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const goodID = "0123456789abcdef0123456789abcdef"

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	return m
}

func TestBuildCheckBodyKeys(t *testing.T) {
	b, err := BuildCheckBody("v0.6.2", "linux", "amd64", RoleServer, goodID)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"version": "0.6.2", "os": "linux", "arch": "amd64",
		"role": "server", "instance_id": goodID,
	}, decode(t, b))
}

func TestBuildCheckBodyEmptyIDOmitted(t *testing.T) {
	b, err := BuildCheckBody("v0.6.2", "linux", "amd64", RoleCLI, "")
	require.NoError(t, err)
	m := decode(t, b)
	_, ok := m["instance_id"]
	assert.False(t, ok)
	assert.Len(t, m, 4)
}

func TestBuildCheckBodyOSArch(t *testing.T) {
	for goos, want := range map[string]string{
		"linux": "linux", "darwin": "darwin", "windows": "windows", "freebsd": "freebsd",
		"plan9": "other", "js": "other", "android": "other", "": "other",
	} {
		b, err := BuildCheckBody("1.0.0", goos, "amd64", RoleCLI, "")
		require.NoError(t, err)
		assert.Equal(t, want, decode(t, b)["os"], goos)
	}
	for goarch, want := range map[string]string{
		"amd64": "amd64", "arm64": "arm64", "arm": "arm",
		"386": "other", "riscv64": "other", "wasm": "other",
	} {
		b, err := BuildCheckBody("1.0.0", "linux", goarch, RoleCLI, "")
		require.NoError(t, err)
		assert.Equal(t, want, decode(t, b)["arch"], goarch)
	}
}

func TestBuildCheckBodyRole(t *testing.T) {
	for _, role := range []string{"", "CLI", "client", "Server"} {
		_, err := BuildCheckBody("1.0.0", "linux", "amd64", role, "")
		assert.Error(t, err, role)
	}
}

func TestBuildCheckBodyVersion(t *testing.T) {
	ok := map[string]string{
		"v0.6.2-3-gabc1234": "0.6.2-3-gabc1234",
		"v1.2.3+meta":       "1.2.3",
		"1.2.3":             "1.2.3",
	}
	for in, want := range ok {
		b, err := BuildCheckBody(in, "linux", "amd64", RoleCLI, "")
		require.NoError(t, err, in)
		assert.Equal(t, want, decode(t, b)["version"], in)
	}
	for _, in := range []string{"dev", "", "1.2", "01.2.3", "1.2.3-01", "vv1.2.3"} {
		_, err := BuildCheckBody(in, "linux", "amd64", RoleCLI, "")
		assert.Error(t, err, in)
	}
}

func TestBuildCheckBodyBadID(t *testing.T) {
	for _, id := range []string{strings.ToUpper(goodID), goodID[:31], goodID + "0", strings.Repeat("g", 32)} {
		_, err := BuildCheckBody("1.0.0", "linux", "amd64", RoleCLI, id)
		assert.Error(t, err, id)
	}
}

func TestBuildCheckBodyWorstCaseSize(t *testing.T) {
	v := "1.2.3-" + strings.Repeat("a", 255)
	b, err := BuildCheckBody(v, "linux", "amd64", RoleServer, goodID)
	require.NoError(t, err)
	assert.Less(t, len(b), 1024)
}

func TestValidVersion(t *testing.T) {
	for _, s := range []string{"0.0.0", "1.2.3", "10.20.30", "1.0.0-alpha.1", "1.0.0-0.3.7", "1.0.0-x-y-z.--", "1.0.0-a0.0", "v1.2.3", "1.2.3+build"} {
		assert.True(t, ValidVersion(s), s)
	}
	for _, s := range []string{
		"", "dev", "1.2", "1.2.3.4", "01.2.3", "1.02.3", "1.2.03", "1.2.3-", "1.2.3-a..b",
		"1.2.3-01", "1.2.3-a_b", " 1.2.3", "1.2.3\n", "-1.2.3", "1.2.3-a.", "1.2.3-.a", "vv1.2.3",
	} {
		assert.False(t, ValidVersion(s), s)
	}
}
