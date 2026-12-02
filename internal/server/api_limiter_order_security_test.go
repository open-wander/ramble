//go:build security

package server

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/handlers"
	"rmbl/internal/services/logger"
)

// The per-IP /v1 limiters run before the session is loaded: a request that
// is rate limited must not pay for a session lookup. The outermost recorder
// reads the "LatestVersion" local the session middleware sets.
func TestAPILimiters_RunBeforeSession(t *testing.T) {
	handlers.InitSession()
	app := fiber.New(fiberConfig(nil))
	useRequestLogging(app, logger.Log)
	var sessionRan bool
	app.Use(func(c *fiber.Ctx) error {
		err := c.Next()
		sessionRan = c.Locals("LatestVersion") != nil
		return err
	})
	useRequestMiddleware(app, false, "test")
	registerRoutes(app)

	get := func(path string) int {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer rmbl_not-a-token")
		resp, err := app.Test(req, -1)
		require.NoError(t, err)
		return resp.StatusCode
	}

	require.Equal(t, 401, get("/v1/orgs/x"))
	assert.True(t, sessionRan, "an ordinary /v1 request loads the session")

	for range 19 {
		require.Equal(t, 401, get("/v1/orgs/x"))
	}
	assert.Equal(t, 429, get("/v1/orgs/x"))
	assert.False(t, sessionRan, "a rate limited /v1 request skips the session")

	// Other paths are not limited and still load the session.
	req := httptest.NewRequest("GET", "/definitely-not-a-route", nil)
	_, err := app.Test(req, -1)
	require.NoError(t, err)
	assert.True(t, sessionRan)
}
