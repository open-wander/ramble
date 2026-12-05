package update

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-wander/updates/productfile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/rambleupdate"
)

const (
	notesURL = "https://github.com/open-wander/ramble/releases/tag/v0.6.1"
	advURL   = "https://github.com/open-wander/ramble/security/advisories/GHSA-aaaa-bbbb-cccc"
	advID    = "GHSA-2222-3333-4444"
	advID2   = "GHSA-5555-6666-7777"
	testHint = "  brew upgrade ramble\n"
)

func advJSON(id, fixed string, comps ...string) string {
	m := map[string]any{"id": id, "introduced": "0.0.0", "severity": "high", "url": advURL}
	if fixed != "" {
		m["fixed"] = fixed
	}
	if comps != nil {
		m["components"] = comps
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func fileJSON(latest string, advs ...string) string {
	return `{"product":"ramble","latest":"` + latest + `","release_notes_url":"` + notesURL +
		`","advisories":[` + strings.Join(advs, ",") + `]}`
}

type fakeService struct {
	srv    *httptest.Server
	reqs   atomic.Int32
	method string
	path   string
	ctype  string
	ua     string
	body   []byte
}

// newService serves reply with status for every request.
func newService(t *testing.T, status int, reply string) *fakeService {
	t.Helper()
	f := &fakeService{}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.reqs.Add(1)
		f.method, f.path = r.Method, r.URL.Path
		f.ctype, f.ua = r.Header.Get("Content-Type"), r.Header.Get("User-Agent")
		f.body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type harness struct {
	c       *checker
	svc     *fakeService
	idCalls atomic.Int32
}

var fixedNow = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func newHarness(t *testing.T, version string, svc *fakeService, id string) *harness {
	t.Helper()
	t.Setenv(EnvNoUpdateCheck, "")
	t.Setenv("CI", "")
	h := &harness{svc: svc}
	client := rambleupdate.NewClient(version)
	client.BaseURL = svc.srv.URL
	client.HTTPClient = svc.srv.Client()
	h.c = &checker{
		client:     client,
		cachePath:  filepath.Join(t.TempDir(), "cache", "update-check.json"),
		now:        func() time.Time { return fixedNow },
		instanceID: func() string { h.idCalls.Add(1); return id },
		goos:       "darwin",
		exePath:    func() string { return "/opt/homebrew/Caskroom/ramble/0.6.0/ramble" },
	}
	return h
}

func (h *harness) writeCache(t *testing.T, date, file string) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"checked": date, "file": json.RawMessage(file)})
	require.NoError(t, err)
	h.writeRaw(t, string(b))
}

func (h *harness) writeRaw(t *testing.T, data string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(h.c.cachePath), 0o750))
	require.NoError(t, os.WriteFile(h.c.cachePath, []byte(data), 0o600))
}

func (h *harness) readCache(t *testing.T) cacheFile {
	t.Helper()
	data, err := os.ReadFile(h.c.cachePath)
	require.NoError(t, err)
	var cf cacheFile
	require.NoError(t, json.Unmarshal(data, &cf))
	return cf
}

// wait blocks for the background request, which the CLI never does.
func (p *Pending) wait() *Report {
	if p.ch != nil {
		if r := <-p.ch; r.ok {
			return r.report
		}
	}
	return p.cached
}

// run does a full check and waits for the background request.
func (h *harness) run(t *testing.T, version string) string {
	t.Helper()
	p := h.c.start(version)
	if p == nil {
		return ""
	}
	return p.wait().Format()
}

func TestRequestShape(t *testing.T) {
	for _, tt := range []struct {
		name, id string
	}{
		{"with id", "0123456789abcdef0123456789abcdef"},
		{"without id", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := newService(t, 200, fileJSON("0.6.0"))
			h := newHarness(t, "v0.6.0", svc, tt.id)
			h.run(t, "v0.6.0")

			assert.Equal(t, int32(1), svc.reqs.Load())
			assert.Equal(t, "POST", svc.method)
			assert.Equal(t, "/v1/ramble/check", svc.path)
			assert.Equal(t, "application/json", svc.ctype)
			assert.Equal(t, "Ramble/0.6.0", svc.ua)
			var body map[string]any
			require.NoError(t, json.Unmarshal(svc.body, &body))
			assert.Equal(t, "cli", body["role"])
			assert.Equal(t, "0.6.0", body["version"])
			if tt.id == "" {
				assert.NotContains(t, body, "instance_id")
			} else {
				assert.Equal(t, tt.id, body["instance_id"])
			}
		})
	}
}

func TestNoCacheRequestsAndSaves(t *testing.T) {
	svc := newService(t, 200, fileJSON("0.6.0", advJSON(advID, "")))
	h := newHarness(t, "v0.6.0", svc, "")
	h.run(t, "v0.6.0")

	assert.Equal(t, int32(1), svc.reqs.Load())
	info, err := os.Stat(h.c.cachePath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	cf := h.readCache(t)
	assert.Equal(t, "2026-12-04", cf.Checked)
	f, err := productfile.ParseLenient("ramble", cf.File)
	require.NoError(t, err)
	require.Len(t, f.Advisories, 1)
	assert.Equal(t, advID, f.Advisories[0].ID)
	assert.Nil(t, f.Advisories[0].Fixed)
	assert.Nil(t, f.Advisories[0].Components)
	assert.Nil(t, f.MinSupported)
	entries, err := os.ReadDir(filepath.Dir(h.c.cachePath))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temporary file left behind")
}

func TestSaveCacheNilAdvisoriesRoundTrips(t *testing.T) {
	h := newHarness(t, "v0.6.0", newService(t, 200, ""), "")
	h.c.saveCache(&productfile.File{Product: "ramble", Latest: "0.6.0", ReleaseNotesURL: notesURL})
	_, err := productfile.ParseLenient("ramble", h.readCache(t).File)
	assert.NoError(t, err)
}

func TestUTCDateGoverns(t *testing.T) {
	// 19:30 in New York on the 4th is 00:30 UTC on the 5th.
	ny := time.FixedZone("EST", -5*3600)
	now := time.Date(2026, 12, 4, 19, 30, 0, 0, ny)
	for _, tt := range []struct {
		name, cached string
		wantReqs     int32
	}{
		{"same UTC date", "2026-12-05", 0},
		{"local date is not used", "2026-12-04", 1},
		{"later date", "2026-12-03", 1},
		{"future date refetches", "2026-12-06", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := newService(t, 200, fileJSON("0.6.0"))
			h := newHarness(t, "v0.6.0", svc, "")
			h.c.now = func() time.Time { return now }
			h.writeCache(t, tt.cached, fileJSON("0.6.0"))
			h.run(t, "v0.6.0")
			assert.Equal(t, tt.wantReqs, svc.reqs.Load())
			if tt.wantReqs == 1 {
				assert.Equal(t, "2026-12-05", h.readCache(t).Checked)
			}
		})
	}
}

func TestSameDayNoRequestNoID(t *testing.T) {
	svc := newService(t, 200, fileJSON("0.6.0"))
	h := newHarness(t, "v0.6.0", svc, "")
	h.writeCache(t, "2026-12-04", fileJSON("0.6.0"))
	h.run(t, "v0.6.0")
	assert.Zero(t, svc.reqs.Load())
	assert.Zero(t, h.idCalls.Load(), "the ID file is only touched when a request is made")
}

func TestUnusableCacheRefetches(t *testing.T) {
	old := `{"last_check":"2026-12-04T10:00:00Z","latest_version":"v9.9.9","release_url":"https://example.com"}`
	good := fileJSON("0.6.0")
	for _, tt := range []struct{ name, data string }{
		{"old format", old},
		{"garbage", "not json at all"},
		{"empty", ""},
		{"missing file", `{"checked":"2026-12-04"}`},
		{"missing date", `{"file":` + good + `}`},
		{"bad date", `{"checked":"yesterday","file":` + good + `}`},
		{"timestamp date", `{"checked":"2026-12-04T10:00:00Z","file":` + good + `}`},
		{"null file", `{"checked":"2026-12-04","file":null}`},
		{"wrong product", `{"checked":"2026-12-04","file":` + strings.Replace(good, `"ramble"`, `"nectvia"`, 1) + `}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := newService(t, 200, good)
			h := newHarness(t, "v0.6.0", svc, "")
			h.writeRaw(t, tt.data)
			h.run(t, "v0.6.0")
			assert.Equal(t, int32(1), svc.reqs.Load())
			assert.Equal(t, "2026-12-04", h.readCache(t).Checked)
		})
	}
}

func TestOldCacheNeverReported(t *testing.T) {
	svc := newService(t, 500, "")
	h := newHarness(t, "v0.6.0", svc, "")
	h.writeRaw(t, `{"last_check":"2026-12-04T10:00:00Z","latest_version":"v9.9.9","release_url":"https://example.com"}`)
	assert.Equal(t, "", h.run(t, "v0.6.0"))
}

func TestFailedRequestKeepsCache(t *testing.T) {
	cached := fileJSON("0.6.0", advJSON(advID, "0.6.1"))
	for _, tt := range []struct {
		name   string
		status int
		reply  string
	}{
		{"server error", 500, "boom"},
		{"not json", 200, "<html>nope</html>"},
		{"wrong product", 200, strings.Replace(fileJSON("0.6.1"), `"ramble"`, `"nectvia"`, 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := newService(t, tt.status, tt.reply)
			h := newHarness(t, "v0.6.0", svc, "")
			h.writeCache(t, "2026-12-03", cached)
			before, err := os.ReadFile(h.c.cachePath)
			require.NoError(t, err)

			out := h.run(t, "v0.6.0")
			assert.Contains(t, out, "Security advisory "+advID, "old cached advisory still reported")
			after, err := os.ReadFile(h.c.cachePath)
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after))

			h.run(t, "v0.6.0")
			assert.Equal(t, int32(2), svc.reqs.Load(), "a failed request is retried next run")
		})
	}
}

func TestDisabledMakesNoRequestAndTouchesNothing(t *testing.T) {
	for _, tt := range []struct{ name, version, env, val string }{
		{"opt-out variable", "v0.6.0", EnvNoUpdateCheck, "1"},
		{"CI", "v0.6.0", "CI", "true"},
		{"dev build", "dev", "", ""},
		{"empty version", "", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := newService(t, 200, fileJSON("9.9.9"))
			h := newHarness(t, "v0.6.0", svc, "")
			if tt.env != "" {
				t.Setenv(tt.env, tt.val)
			}
			assert.Nil(t, h.c.start(tt.version))
			assert.Zero(t, svc.reqs.Load())
			assert.Zero(t, h.idCalls.Load())
			assert.NoDirExists(t, filepath.Dir(h.c.cachePath))
		})
	}
}

func TestDisabledIgnoresFreshCache(t *testing.T) {
	svc := newService(t, 200, "")
	h := newHarness(t, "v0.6.0", svc, "")
	h.writeCache(t, "2026-12-04", fileJSON("99.0.0"))
	t.Setenv(EnvNoUpdateCheck, "1")
	assert.Nil(t, h.c.start("v0.6.0"))
}

func TestStartDisabled(t *testing.T) {
	t.Setenv(EnvNoUpdateCheck, "1")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	assert.Nil(t, Start("v0.6.0"))
	assert.Nil(t, Start("dev"))
	assert.Nil(t, (*Pending)(nil).Result())
	assert.Equal(t, "", (*Report)(nil).Format())
}

func TestFormat(t *testing.T) {
	const (
		update = "\nA new version is available: 0.6.1 (current: 0.6.0)\nRelease notes: " + notesURL + "\n"
		block  = "\nSecurity advisory " + advID + " (high) affects ramble 0.6.0\nFixed in: 0.6.1\n" + advURL + "\n"
		block2 = "\nSecurity advisory " + advID2 + " (high) affects ramble 0.6.0\nNo fixed release yet\n" + advURL + "\n"
		hint   = "\nTo update:\n" + testHint
	)
	for _, tt := range []struct {
		name, version, file, want string
	}{
		{"newer release", "v0.6.0", fileJSON("0.6.1"), update + hint},
		{"up to date", "v0.6.1", fileJSON("0.6.1"), ""},
		{"ahead of latest", "v0.7.0", fileJSON("0.6.1"), ""},
		{"advisory", "v0.6.0", fileJSON("0.6.0", advJSON(advID, "0.6.1")), block + hint},
		{"advisory and update", "v0.6.0", fileJSON("0.6.1", advJSON(advID, "0.6.1")), update + block + hint},
		{"server only", "v0.6.0", fileJSON("0.6.0", advJSON(advID, "0.6.1", "server")), ""},
		{"cli only", "v0.6.0", fileJSON("0.6.0", advJSON(advID, "0.6.1", "cli")), block + hint},
		{"cli and server", "v0.6.0", fileJSON("0.6.0", advJSON(advID, "0.6.1", "cli", "server")), block + hint},
		{"no fixed release", "v0.6.0", fileJSON("0.6.0", advJSON(advID2, "")), block2 + hint},
		{"fixed version", "v0.6.1", fileJSON("0.6.1", advJSON(advID, "0.6.1")), ""},
		{"two advisories", "v0.6.0", fileJSON("0.6.0", advJSON(advID, "0.6.1"), advJSON(advID2, "")), block + block2 + hint},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := newService(t, 200, tt.file)
			h := newHarness(t, tt.version, svc, "")
			got := h.run(t, tt.version)
			assert.Equal(t, tt.want, got)
			assert.LessOrEqual(t, strings.Count(got, "To update:"), 1)
		})
	}
}

func TestSecurityWarningOnEveryRun(t *testing.T) {
	svc := newService(t, 200, fileJSON("0.6.0"))
	h := newHarness(t, "v0.6.0", svc, "")
	h.writeCache(t, "2026-12-04", fileJSON("0.6.0", advJSON(advID, "0.6.1")))

	for range 3 {
		p := h.c.start("v0.6.0")
		require.NotNil(t, p)
		// Result is the PersistentPostRun path: no waiting, no request.
		assert.Contains(t, p.Result().Format(), "Security advisory "+advID)
	}
	assert.Zero(t, svc.reqs.Load())
}

// A refresh that finds nothing replaces the cached report: an advisory that
// was withdrawn is not printed once more from the old cache.
func TestCleanRefreshDropsCachedAdvisory(t *testing.T) {
	svc := newService(t, 200, fileJSON("0.6.0"))
	h := newHarness(t, "v0.6.0", svc, "")
	h.writeCache(t, "2026-12-03", fileJSON("0.6.0", advJSON(advID, "0.6.1")))

	p := h.c.start("v0.6.0")
	require.NotNil(t, p)
	assert.Contains(t, p.cached.Format(), "Security advisory "+advID)
	require.Eventually(t, func() bool { return len(p.ch) == 1 }, 5*time.Second, 10*time.Millisecond)
	assert.Empty(t, p.Result().Format())
	assert.EqualValues(t, 1, svc.reqs.Load())
}

func TestResultDoesNotBlockOnSlowRequest(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release)
	h := newHarness(t, "v0.6.0", &fakeService{srv: srv}, "")
	h.writeCache(t, "2026-12-03", fileJSON("0.6.0", advJSON(advID, "0.6.1")))

	p := h.c.start("v0.6.0")
	done := make(chan string, 1)
	go func() { done <- p.Result().Format() }()
	select {
	case out := <-done:
		assert.Contains(t, out, "Security advisory "+advID)
	case <-time.After(3 * time.Second):
		t.Fatal("Result blocked on the network request")
	}
}

func TestNewCheckerWithoutCacheDirIsSkipped(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	assert.Nil(t, newChecker("v0.6.0"))
}

func TestNewCheckerCachePath(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir, err := os.UserCacheDir()
	require.NoError(t, err)
	c := newChecker("v0.6.0")
	require.NotNil(t, c)
	assert.Equal(t, filepath.Join(dir, "ramble", "update-check.json"), c.cachePath)
}

func TestGetDownloadURL(t *testing.T) {
	url := getDownloadURL("v1.0.0")
	assert.Contains(t, url, "github.com/open-wander/ramble/releases")
	assert.Contains(t, url, "ramble_")
}

func TestGetDownloadURL_Darwin(t *testing.T) {
	url := getDownloadURL("v1.2.3")
	assert.Contains(t, url, "github.com/open-wander/ramble/releases")
	assert.Contains(t, url, "latest/download")
}

func TestGetDownloadURL_VersionFormat(t *testing.T) {
	url := getDownloadURL("v2.0.0")
	assert.Contains(t, url, "ramble_")
}

func TestUpgradeHint(t *testing.T) {
	const dl = "https://example.com/ramble.tar.gz"
	tests := []struct {
		name    string
		exe     string
		goos    string
		want    string
		notWant string
	}{
		{"homebrew cask", "/opt/homebrew/Caskroom/ramble/0.6.2/ramble", "darwin", "brew upgrade ramble", "curl"},
		{"homebrew formula", "/home/linuxbrew/.linuxbrew/Cellar/ramble/0.6.2/bin/ramble", "linux", "brew upgrade ramble", "curl"},
		{"manual darwin", "/usr/local/bin/ramble", "darwin", "curl -L " + dl, "brew"},
		{"manual linux", "/usr/local/bin/ramble", "linux", "curl -L " + dl, "brew"},
		{"windows", `C:\tools\ramble.exe`, "windows", "Download: " + dl, "brew"},
		{"unknown path", "", "linux", "curl -L " + dl, "brew"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := upgradeHint(tt.exe, tt.goos, dl)
			assert.Contains(t, got, tt.want)
			assert.NotContains(t, got, tt.notWant)
		})
	}
}
