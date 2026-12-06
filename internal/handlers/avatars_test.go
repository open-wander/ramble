package handlers

import (
	"bytes"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/database"
	"rmbl/internal/models"
)

var pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00")

type avatarUpstream struct {
	srv   *httptest.Server
	hits  atomic.Int32
	body  []byte
	ctype string
	code  int
}

// newAvatarUpstream starts a TLS upstream and points the handler at it.
func newAvatarUpstream(t *testing.T, body []byte) *avatarUpstream {
	t.Helper()
	u := &avatarUpstream{body: body, ctype: "image/png", code: 200}
	u.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.hits.Add(1)
		w.Header().Set("Content-Type", u.ctype)
		w.WriteHeader(u.code)
		_, _ = w.Write(u.body)
	}))
	t.Cleanup(u.srv.Close)

	origClient, origAllowed := avatarHTTPClient, avatarHostAllowed
	avatarHTTPClient = func() (*http.Client, error) {
		return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}, nil // #nosec G402 -- test server
	}
	avatarHostAllowed = func(string) bool { return true }
	t.Cleanup(func() { avatarHTTPClient, avatarHostAllowed = origClient, origAllowed })
	return u
}

func avatarUser(t *testing.T, name, avatarURL string) models.User {
	t.Helper()
	u := models.User{Username: name, Email: name + "@example.com", AvatarURL: avatarURL}
	require.NoError(t, database.DB.Create(&u).Error)
	return u
}

func avatarApp() *fiber.App {
	app := fiber.New()
	app.Get("/avatars/:id<int>", GetAvatar)
	return app
}

func getAvatar(t *testing.T, id uint) *http.Response {
	t.Helper()
	req := httptest.NewRequest("GET", "/avatars/"+strconv.FormatUint(uint64(id), 10), nil)
	resp, err := avatarApp().Test(req, -1)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func storedAvatar(t *testing.T, id uint) (models.Avatar, bool) {
	t.Helper()
	var a models.Avatar
	err := database.DB.Where("user_id = ?", id).First(&a).Error
	return a, err == nil
}

func TestGetAvatar_MissFetchesStoresAndServes(t *testing.T) {
	up := newAvatarUpstream(t, pngBytes)
	u := avatarUser(t, "av_miss", up.srv.URL+"/a.png")

	resp := getAvatar(t, u.ID)
	assert.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, "image/png", resp.Header.Get("Content-Type"))
	assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
	assert.Equal(t, "public, max-age=86400", resp.Header.Get("Cache-Control"))
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	assert.Equal(t, pngBytes, buf.Bytes())
	assert.EqualValues(t, 1, up.hits.Load())

	a, ok := storedAvatar(t, u.ID)
	require.True(t, ok)
	assert.Equal(t, "image/png", a.ContentType)
	assert.Equal(t, pngBytes, a.Data)
}

func TestGetAvatar_FreshCopyNotRefetched(t *testing.T) {
	up := newAvatarUpstream(t, pngBytes)
	u := avatarUser(t, "av_fresh", up.srv.URL+"/a.png")
	require.NoError(t, database.DB.Create(&models.Avatar{
		UserID: u.ID, ContentType: "image/png", Data: []byte("cached"), FetchedAt: time.Now().Add(-6 * 24 * time.Hour),
	}).Error)

	resp := getAvatar(t, u.ID)
	assert.Equal(t, 200, resp.StatusCode)
	assert.EqualValues(t, 0, up.hits.Load())
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	assert.Equal(t, "cached", buf.String())
}

func TestGetAvatar_StaleCopyRefetched(t *testing.T) {
	up := newAvatarUpstream(t, pngBytes)
	u := avatarUser(t, "av_stale", up.srv.URL+"/a.png")
	old := time.Now().Add(-8 * 24 * time.Hour)
	require.NoError(t, database.DB.Create(&models.Avatar{
		UserID: u.ID, ContentType: "image/png", Data: []byte("old"), FetchedAt: old,
	}).Error)

	resp := getAvatar(t, u.ID)
	assert.Equal(t, 200, resp.StatusCode)
	assert.EqualValues(t, 1, up.hits.Load())
	a, ok := storedAvatar(t, u.ID)
	require.True(t, ok)
	assert.Equal(t, pngBytes, a.Data)
	assert.True(t, a.FetchedAt.After(old.Add(time.Hour)))
}

func TestGetAvatar_FetchFailureServesStaleCopy(t *testing.T) {
	up := newAvatarUpstream(t, []byte("boom"))
	up.code = 500
	u := avatarUser(t, "av_failstale", up.srv.URL+"/a.png")
	require.NoError(t, database.DB.Create(&models.Avatar{
		UserID: u.ID, ContentType: "image/png", Data: pngBytes, FetchedAt: time.Now().Add(-10 * 24 * time.Hour),
	}).Error)

	resp := getAvatar(t, u.ID)
	assert.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, "image/png", resp.Header.Get("Content-Type"))
	assert.EqualValues(t, 1, up.hits.Load())
}

func TestGetAvatar_FetchFailureWithoutCopyIs404(t *testing.T) {
	up := newAvatarUpstream(t, []byte("boom"))
	up.code = 500
	u := avatarUser(t, "av_failnone", up.srv.URL+"/a.png")

	assert.Equal(t, 404, getAvatar(t, u.ID).StatusCode)
	_, ok := storedAvatar(t, u.ID)
	assert.False(t, ok)
}

func TestGetAvatar_RejectsNonImages(t *testing.T) {
	cases := map[string][]byte{
		"html": []byte("<!DOCTYPE html><html><script>alert(1)</script></html>"),
		"svg":  []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"text": []byte("hello"),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			up := newAvatarUpstream(t, body)
			up.ctype = "image/png" // a lying header must not matter
			u := avatarUser(t, "av_bad_"+name, up.srv.URL+"/a.png")

			assert.Equal(t, 404, getAvatar(t, u.ID).StatusCode)
			_, ok := storedAvatar(t, u.ID)
			assert.False(t, ok)
		})
	}
}

func TestGetAvatar_AcceptsAllowedFormats(t *testing.T) {
	cases := map[string][]byte{
		"image/jpeg": {0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00},
		"image/gif":  []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"),
		"image/webp": []byte("RIFF\x24\x00\x00\x00WEBPVP8 "),
	}
	for ctype, body := range cases {
		t.Run(ctype, func(t *testing.T) {
			up := newAvatarUpstream(t, body)
			up.ctype = "application/octet-stream"
			u := avatarUser(t, "av_ok_"+strings.ReplaceAll(ctype, "/", "_"), up.srv.URL+"/a")

			resp := getAvatar(t, u.ID)
			assert.Equal(t, 200, resp.StatusCode)
			assert.Equal(t, ctype, resp.Header.Get("Content-Type"))
		})
	}
}

func TestGetAvatar_RejectsOversize(t *testing.T) {
	big := append(append([]byte{}, pngBytes...), make([]byte, avatarMaxBytes)...)
	up := newAvatarUpstream(t, big)
	u := avatarUser(t, "av_big", up.srv.URL+"/a.png")

	assert.Equal(t, 404, getAvatar(t, u.ID).StatusCode)
	_, ok := storedAvatar(t, u.ID)
	assert.False(t, ok)

	// Exactly the limit is accepted.
	exact := append(append([]byte{}, pngBytes...), make([]byte, avatarMaxBytes-len(pngBytes))...)
	up.body = exact
	avatarFailures.Delete(u.ID)
	assert.Equal(t, 200, getAvatar(t, u.ID).StatusCode)
}

func TestGetAvatar_NotFoundCases(t *testing.T) {
	up := newAvatarUpstream(t, pngBytes)
	noAvatar := avatarUser(t, "av_none", "")
	deleted := avatarUser(t, "av_deleted", up.srv.URL+"/a.png")
	require.NoError(t, database.DB.Delete(&deleted).Error)
	require.NoError(t, database.DB.Create(&models.Avatar{
		UserID: deleted.ID, ContentType: "image/png", Data: pngBytes, FetchedAt: time.Now(),
	}).Error)

	assert.Equal(t, 404, getAvatar(t, noAvatar.ID).StatusCode)
	assert.Equal(t, 404, getAvatar(t, deleted.ID).StatusCode)
	assert.Equal(t, 404, getAvatar(t, 999999).StatusCode)
	assert.EqualValues(t, 0, up.hits.Load())
}

func TestGetAvatar_DisallowedHostNotFetched(t *testing.T) {
	up := newAvatarUpstream(t, pngBytes)
	avatarHostAllowed = func(string) bool { return false }
	u := avatarUser(t, "av_host", up.srv.URL+"/a.png")

	assert.Equal(t, 404, getAvatar(t, u.ID).StatusCode)
	assert.EqualValues(t, 0, up.hits.Load())
}

func TestAvatarHostAllowedDefault(t *testing.T) {
	for host, want := range map[string]bool{
		"avatars.githubusercontent.com": true,
		"gitlab.com":                    true,
		"secure.gravatar.com":           true,
		"evil.example.com":              false,
		"127.0.0.1":                     false,
		"githubusercontent.com":         false,
	} {
		assert.Equal(t, want, defaultAvatarHostAllowed(host), host)
	}
}

func TestViewsDoNotRenderProviderAvatarURL(t *testing.T) {
	var found int
	err := filepath.WalkDir("../../views", func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".html") {
			return err
		}
		b, err := os.ReadFile(path) // #nosec G304 G122 -- repo views
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, "src=") && strings.Contains(line, "AvatarURL") {
				t.Errorf("%s:%d renders AvatarURL in src", path, i+1)
			}
			if strings.Contains(line, "/avatars/") {
				found++
			}
		}
		return nil
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, found, 7)
}

func TestGetAvatar_FailureNotRetriedWithinWindow(t *testing.T) {
	up := newAvatarUpstream(t, []byte("boom"))
	up.code = 500
	u := avatarUser(t, "av_retry", up.srv.URL+"/a.png")

	assert.Equal(t, 404, getAvatar(t, u.ID).StatusCode)
	assert.Equal(t, 404, getAvatar(t, u.ID).StatusCode)
	assert.EqualValues(t, 1, up.hits.Load(), "a failed fetch must not be retried within the window")

	avatarFailures.Store(u.ID, time.Now().Add(-avatarRetryAfter-time.Minute))
	up.code, up.body = 200, pngBytes
	assert.Equal(t, 200, getAvatar(t, u.ID).StatusCode)
	assert.EqualValues(t, 2, up.hits.Load())
	assert.False(t, avatarRecentlyFailed(u.ID), "success clears the failure")
}

func TestGetAvatar_StaleCopyServedWithinFailureWindow(t *testing.T) {
	up := newAvatarUpstream(t, []byte("boom"))
	up.code = 500
	u := avatarUser(t, "av_retrystale", up.srv.URL+"/a.png")
	require.NoError(t, database.DB.Create(&models.Avatar{
		UserID: u.ID, ContentType: "image/png", Data: pngBytes, FetchedAt: time.Now().Add(-10 * 24 * time.Hour),
	}).Error)

	assert.Equal(t, 200, getAvatar(t, u.ID).StatusCode)
	assert.Equal(t, 200, getAvatar(t, u.ID).StatusCode)
	assert.EqualValues(t, 1, up.hits.Load())
}

func TestGetAvatar_NotStoredWhenUserErasedDuringFetch(t *testing.T) {
	up := newAvatarUpstream(t, pngBytes)
	u := avatarUser(t, "av_erased_midfetch", "")
	avatarURL := up.srv.URL + "/a.png"
	require.NoError(t, database.DB.Model(&u).Update("avatar_url", avatarURL).Error)
	up.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.hits.Add(1)
		// The account is erased while the fetch is in flight.
		_ = database.DB.Model(&models.User{}).Where("id = ?", u.ID).Update("avatar_url", "").Error
		_ = database.DB.Delete(&models.User{}, u.ID).Error
		_, _ = w.Write(pngBytes)
	})

	_ = getAvatar(t, u.ID)
	assert.EqualValues(t, 1, up.hits.Load())
	_, ok := storedAvatar(t, u.ID)
	assert.False(t, ok, "an avatar fetched for an erased user must not be stored")
}

func TestGetAvatar_NotStoredWhenUserDeletedDuringFetch(t *testing.T) {
	up := newAvatarUpstream(t, pngBytes)
	u := avatarUser(t, "av_deleted_midfetch", "")
	avatarURL := up.srv.URL + "/a.png"
	require.NoError(t, database.DB.Model(&u).Update("avatar_url", avatarURL).Error)
	up.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.hits.Add(1)
		// Soft-deleted while the fetch is in flight, avatar URL unchanged:
		// only the live-user condition can refuse the write.
		_ = database.DB.Delete(&models.User{}, u.ID).Error
		_, _ = w.Write(pngBytes)
	})

	_ = getAvatar(t, u.ID)
	assert.EqualValues(t, 1, up.hits.Load())
	_, ok := storedAvatar(t, u.ID)
	assert.False(t, ok, "an avatar fetched for a deleted user must not be stored")
}

func TestAvatarHTTPClientRedirectPolicy(t *testing.T) {
	client, err := avatarHTTPClient()
	require.NoError(t, err)
	require.NotNil(t, client.CheckRedirect)
	for target, ok := range map[string]bool{
		"https://avatars.githubusercontent.com/u/1": true,
		"https://secure.gravatar.com/avatar/x":      true,
		"http://avatars.githubusercontent.com/u/1":  false,
		"https://evil.example.com/a.png":            false,
		"https://127.0.0.1/a.png":                   false,
	} {
		req := httptest.NewRequest("GET", target, nil)
		err := client.CheckRedirect(req, []*http.Request{req})
		assert.Equal(t, ok, err == nil, target)
	}
}

func TestGetAvatar_PlainHTTPURLNotFetched(t *testing.T) {
	up := newAvatarUpstream(t, pngBytes)
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.hits.Add(1)
		_, _ = w.Write(pngBytes)
	}))
	t.Cleanup(plain.Close)
	u := avatarUser(t, "av_plainhttp", plain.URL+"/a.png")

	assert.Equal(t, 404, getAvatar(t, u.ID).StatusCode)
	assert.EqualValues(t, 0, up.hits.Load())
}
