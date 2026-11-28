//go:build security

package server

import (
	"fmt"
	"io"
	"maps"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/template/html/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/database"
	"rmbl/internal/handlers"
	"rmbl/internal/models"
	"rmbl/internal/services/apitoken"
	"rmbl/internal/services/logger"
	"rmbl/internal/services/resource"
)

// sessionApp builds the real stack plus a test login route that signs in as
// the given user (or issues an expired session when expired is true) and the
// production route table.
func sessionApp(t *testing.T, userID uint, expired bool) *fiber.App {
	t.Helper()
	engine := html.New("../../views", ".html")
	engine.AddFunc("dict", func(values ...any) (map[string]any, error) {
		m := make(map[string]any, len(values)/2)
		for i := 0; i+1 < len(values); i += 2 {
			m[values[i].(string)] = values[i+1]
		}
		return m, nil
	})
	engine.AddFunc("add", func(a, b int) int { return a + b })
	engine.AddFunc("upper", strings.ToUpper)
	engine.AddFunc("capitalize", func(s string) string { return strings.ToUpper(s[:1]) + s[1:] })

	app := fiber.New(fiberConfig(engine))
	useRequestLogging(app, logger.Log)
	useSecurityMiddleware(app, false)
	useSessionMiddleware(app, "test")
	app.Get("/_test/login", func(c *fiber.Ctx) error {
		sess, err := handlers.Store.Get(c)
		if err != nil {
			return err
		}
		if userID != 0 {
			sess.Set("user_id", userID)
		}
		if expired {
			sess.Set("session_created_at", time.Now().Add(-8*24*time.Hour).Unix())
		}
		if err := sess.Save(); err != nil {
			return err
		}
		return c.SendString(fmt.Sprint(c.Locals("csrf")))
	})
	registerRoutes(app)
	return app
}

// login returns the cookie header and CSRF token of a fresh session.
func login(t *testing.T, app *fiber.App) (cookie, csrf string) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", "/_test/login", nil), -1)
	require.NoError(t, err)
	require.Equal(t, 200, resp.StatusCode)
	b, _ := io.ReadAll(resp.Body)
	var cookies []string
	for _, ck := range resp.Cookies() {
		cookies = append(cookies, ck.Name+"="+ck.Value)
	}
	return strings.Join(cookies, "; "), string(b)
}

func revokedAt(t *testing.T, id uint) *time.Time {
	t.Helper()
	var tok models.APIToken
	require.NoError(t, database.DB.First(&tok, id).Error)
	return tok.RevokedAt
}

// Revoking needs a login but not a verified email, so a user whose
// verification was cleared can still kill a live token. Creating stays gated.
func TestTokenRevoke_NoVerifiedEmailNeeded(t *testing.T) {
	owner, _, tok := mkUserTok(t, "unverified", models.ScopeRead, false)
	require.NoError(t, database.DB.Model(&owner).Update("email_verified", false).Error)
	_, _, otherTok := mkUserTok(t, "bystander", models.ScopeRead, false)

	app := sessionApp(t, owner.ID, false)
	cookie, csrf := login(t, app)
	hdr := map[string]string{"Cookie": cookie, "X-CSRF-Token": csrf}

	status, _ := send(t, app, "DELETE", "/settings/tokens/"+strconv.Itoa(int(otherTok.ID)), hdr)
	assert.Equal(t, 404, status, "another user's token")
	assert.Nil(t, revokedAt(t, otherTok.ID), "another user's token stays active")

	status, body := send(t, app, "DELETE", "/settings/tokens/"+strconv.Itoa(int(tok.ID)), hdr)
	assert.Equal(t, 200, status, body)
	assert.NotNil(t, revokedAt(t, tok.ID), "own token is revoked")

	// Creating a token still needs a verified email.
	req := httptest.NewRequest("POST", "/settings/tokens", strings.NewReader("name=x&scope=read"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := app.Test(req, -1)
	require.NoError(t, err)
	assert.Equal(t, 302, resp.StatusCode)
	assert.Equal(t, "/", resp.Header.Get("Location"))
	var n int64
	database.DB.Model(&models.APIToken{}).Where("user_id = ? AND name = ?", owner.ID, "x").Count(&n)
	assert.Zero(t, n, "no token is created for an unverified user")
}

// Tokens of one user share a single write budget, so issuing more tokens does
// not multiply the limit.
func TestAPIWriteLimiter_SharedAcrossUsersTokens(t *testing.T) {
	u, plainA, _ := mkUserTok(t, "multitok", models.ScopeWrite, false)
	plainB, _, err := apitokenCreate(u.ID)
	require.NoError(t, err)

	app := stackApp(t, false)
	lim := handlers.NewAPIWriteLimiter()
	app.Post("/v1/_x", handlers.RequireAPIToken(models.ScopeWrite), lim, func(c *fiber.Ctx) error { return c.SendString("ok") })
	a := map[string]string{"Authorization": "Bearer " + plainA}
	b := map[string]string{"Authorization": "Bearer " + plainB}

	for i := range 120 {
		h := a
		if i%2 == 1 {
			h = b
		}
		status, _ := send(t, app, "POST", "/v1/_x", h)
		require.Equal(t, 200, status, "request %d", i)
	}
	for _, h := range []map[string]string{a, b} {
		status, body := send(t, app, "POST", "/v1/_x", h)
		assert.Equal(t, 429, status)
		assert.Contains(t, body, `"code":"rate_limited"`)
	}
}

// Repeated failed token authentication from one IP is limited, with the /v1
// error shape. Valid requests that merely answer 404 never count, and the
// lockout leaves requests without a token alone.
func TestAPIAuthFailLimiter(t *testing.T) {
	resource.Init(database.DB)
	_, plain, _ := mkUserTok(t, "failer", models.ScopeRead, false)
	app := stackApp(t, true)
	good := map[string]string{"Authorization": "Bearer " + plain}
	bad := map[string]string{"Authorization": "Bearer rmbl_notarealtoken"}

	for i := range 60 {
		status, _ := send(t, app, "GET", "/v1/resources/999999999", good)
		require.Equal(t, 404, status)
		require.NotEqual(t, 429, status, "valid token with 404 answers must not be limited (request %d)", i)
	}
	status, _ := send(t, app, "GET", "/v1/user", good)
	require.Equal(t, 200, status)

	for i := range 20 {
		status, body := send(t, app, "GET", "/v1/user", bad)
		require.Equal(t, 401, status, "failure %d: %s", i, body)
	}
	status, body := send(t, app, "GET", "/v1/user", bad)
	assert.Equal(t, 429, status)
	assert.Contains(t, body, `"code":"rate_limited"`)

	// The lockout is per IP: a valid token from the same IP is also refused,
	// but a request without an Authorization header still reaches its handler.
	status, _ = send(t, app, "GET", "/v1/user", good)
	assert.Equal(t, 429, status)
	status, _ = send(t, app, "GET", "/v1/resources/999999999", nil)
	assert.NotEqual(t, 429, status)
}

// A /v1 GET flood from one IP is limited.
func TestAPIReadLimiter(t *testing.T) {
	app := stackApp(t, true)
	for i := range 600 {
		status, _ := send(t, app, "GET", "/v1/_nothing", nil)
		require.Equal(t, 404, status, "request %d", i)
	}
	status, body := send(t, app, "GET", "/v1/_nothing", nil)
	assert.Equal(t, 429, status)
	assert.Contains(t, body, `"code":"rate_limited"`)

	// Non-API paths are not touched by the API limiters.
	status, _ = send(t, app, "GET", "/robots.txt", nil)
	assert.NotEqual(t, 429, status)
}

// A stale session cookie on a /v1 request must not short-circuit the request:
// the token (or the public handler) decides, with the standard error shape.
func TestSessionExpiry_APIPaths(t *testing.T) {
	_, plain, _ := mkUserTok(t, "expiry", models.ScopeRead, false)
	app := stackApp(t, false)
	app.Get("/v1/_tok", handlers.RequireAPIToken(models.ScopeRead), func(c *fiber.Ctx) error { return c.SendString("ok") })
	app.Get("/v1/_pub", func(c *fiber.Ctx) error { return c.SendString("public") })
	app.Get("/web/_x", func(c *fiber.Ctx) error { return c.SendString("web") })
	app.Get("/_test/login", func(c *fiber.Ctx) error {
		sess, err := handlers.Store.Get(c)
		if err != nil {
			return err
		}
		sess.Set("session_created_at", time.Now().Add(-8*24*time.Hour).Unix())
		return sess.Save()
	})
	// The expiry branch destroys the session, so each request needs its own
	// stale cookie.
	stale := func(extra map[string]string) map[string]string {
		resp, err := app.Test(httptest.NewRequest("GET", "/_test/login", nil), -1)
		require.NoError(t, err)
		var cookie string
		for _, ck := range resp.Cookies() {
			if ck.Name == handlers.SessionCookieName {
				cookie = ck.Name + "=" + ck.Value
			}
		}
		require.NotEmpty(t, cookie)
		h := map[string]string{"Cookie": cookie, "Accept": "application/json"}
		maps.Copy(h, extra)
		return h
	}

	status, body := send(t, app, "GET", "/v1/_tok", stale(map[string]string{"Authorization": "Bearer " + plain}))
	assert.Equal(t, 200, status, body)

	status, body = send(t, app, "GET", "/v1/_tok", stale(nil))
	assert.Equal(t, 401, status)
	assert.Contains(t, body, `"error":{"code":"unauthorized"`)

	status, body = send(t, app, "GET", "/v1/_pub", stale(nil))
	assert.Equal(t, 200, status, body)

	// Non-API JSON requests keep the session-expired answer.
	status, body = send(t, app, "GET", "/web/_x", stale(nil))
	assert.Equal(t, 401, status)
	assert.Contains(t, body, "Session expired")

	// A cookieless request gets a fresh session without a creation time, so it
	// never reaches the expiry branch.
	status, body = send(t, app, "GET", "/v1/_tok", map[string]string{"Accept": "application/json"})
	assert.Equal(t, 401, status)
	assert.Contains(t, body, `"error":{"code":"unauthorized"`)
	status, _ = send(t, app, "GET", "/v1/_pub", map[string]string{"Accept": "application/json"})
	assert.Equal(t, 200, status)
}

// apitokenCreate issues a second write token for a user.
func apitokenCreate(userID uint) (string, *models.APIToken, error) {
	return apitoken.Svc.Create(userID, "second", models.ScopeWrite, nil, 30)
}
