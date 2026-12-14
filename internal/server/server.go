package server

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"regexp"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	sentry "github.com/getsentry/sentry-go"
	sentryfiber "github.com/getsentry/sentry-go/fiber"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/csrf"
	"github.com/gofiber/fiber/v2/middleware/helmet"
	"github.com/gofiber/fiber/v2/middleware/limiter"
	"github.com/gofiber/fiber/v2/middleware/requestid"
	"github.com/gofiber/swagger"
	"github.com/gofiber/template/html/v2"
	"github.com/open-wander/updates/updatecheck"
	_ "rmbl/api-docs"
	"rmbl/internal/database"
	"rmbl/internal/handlers"
	"rmbl/internal/models"
	"rmbl/internal/services/apitoken"
	"rmbl/internal/services/logger"
	resourcesvc "rmbl/internal/services/resource"
)

// Config holds server configuration options
type Config struct {
	Port    string
	Seed    bool
	Version string
}

// Run starts the Ramble web server
func Run(cfg Config) error {
	// Initialize structured logger
	logger.Init()

	// Crash reporting to GlitchTip (Sentry protocol) when SENTRY_DSN is set.
	// The DSN is injected from the deployment secret, never committed here.
	if dsn := strings.TrimSpace(os.Getenv("SENTRY_DSN")); dsn != "" {
		env := os.Getenv("SENTRY_ENVIRONMENT")
		if env == "" {
			env = "production"
		}
		if err := sentry.Init(sentryOptions(dsn, env, cfg.Version)); err != nil {
			logger.Log.Error("sentry.init_failed", logger.Err(err))
		} else {
			logger.EnableSentry(sentry.CurrentHub(), time.Minute)
			logger.Log.Info("sentry.enabled", slog.String("environment", env), slog.String("release", cfg.Version))
			defer sentry.Flush(2 * time.Second)
		}
	}

	// 1. Connect to Database
	database.Connect()
	handlers.InitSession()

	// Initialize resource service
	resourcesvc.Init(database.DB)
	apitoken.Init(database.DB)

	if cfg.Seed || os.Getenv("AUTO_SEED") == "true" {
		database.SeedInitialUser(database.DB)
	}

	// 2. Setup Template Engine
	engine := html.New("./views", ".html")
	if os.Getenv("ENV") != "production" {
		engine.Reload(true)
	}
	engine.AddFunc("dict", func(values ...any) (map[string]any, error) {
		if len(values)%2 != 0 {
			return nil, fmt.Errorf("invalid dict call")
		}
		dict := make(map[string]any, len(values)/2)
		for i := 0; i < len(values); i += 2 {
			key, ok := values[i].(string)
			if !ok {
				return nil, fmt.Errorf("dict keys must be strings")
			}
			dict[key] = values[i+1]
		}
		return dict, nil
	})
	engine.AddFunc("add", func(a, b int) int {
		return a + b
	})
	engine.AddFunc("upper", func(s string) string {
		return strings.ToUpper(s)
	})
	engine.AddFunc("capitalize", func(s string) string {
		if len(s) == 0 {
			return ""
		}
		return strings.ToUpper(s[:1]) + s[1:]
	})

	// 3. Setup Fiber
	app := fiber.New(fiberConfig(engine))

	// 4. Middleware
	// Outermost: a backstop for panics in the requestid and RequestLogger
	// middleware (recoverPanics sits inside them), then Sentry when a DSN is set.
	useOuterMiddleware(app, logger.Log, os.Getenv("SENTRY_DSN") != "")

	// Request ID tracing + structured access log
	useRequestLogging(app, logger.Log)

	useRequestMiddleware(app, os.Getenv("ENV") == "production", cfg.Version)

	// 5. Routes (registerRoutes)
	registerRoutes(app)

	// 6. Start Server
	port := cfg.Port
	if port == "" {
		port = "3000"
	}
	addr := ":" + port
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startBackgroundJobs(ctx, newUpdateChecker(database.DB, cfg.Version, logger.Log), newMaintenance(database.DB, logger.Log), updatecheck.Options{})
	logStarted(logger.Log, addr, cfg.Version)
	return serve(ctx, app, addr, logger.Log)
}

// shutdownTimeout is how long in-flight requests get after SIGTERM. The Nomad
// job's kill_timeout (15s) must cover it plus the Sentry flush (2s).
const shutdownTimeout = 10 * time.Second

// serve runs app until it fails or ctx is cancelled, then shuts it down
// gracefully so Run's deferred work (the Sentry flush) runs before exit.
func serve(ctx context.Context, app *fiber.App, addr string, l *slog.Logger) error {
	errc := make(chan error, 1)
	go func() { errc <- app.Listen(addr) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	l.Info("server.shutting_down")
	if err := app.ShutdownWithTimeout(shutdownTimeout); err != nil {
		l.Error("server.shutdown_failed", logger.Err(err))
	}
	return <-errc
}

// useRequestMiddleware registers the security, /v1 limiter and session
// middleware in the order they must run. The per-IP /v1 limiters sit before
// the session so a request they refuse never loads one, and after the security
// middleware so a 429 still carries its headers.
func useRequestMiddleware(app *fiber.App, isProduction bool, version string) {
	useSecurityMiddleware(app, isProduction)
	useAPILimiters(app)
	useSessionMiddleware(app, version)
}

// useAPILimiters registers the per-IP /v1 limiters: one caps failed token
// authentication, one caps GET volume. They need neither a session nor a
// token, so they run before both. Gated by IsAPIPath, not
// app.Use("/v1", ...), which would also match /v1xyz. The write limiter is not
// here: it keys by the authenticated user, so it stays per route after
// RequireAPIToken.
func useAPILimiters(app *fiber.App) {
	app.Use(handlers.NewAPIAuthFailLimiter())
	app.Use(handlers.NewAPIReadLimiter())
}

// useSecurityMiddleware registers HTTPS redirect, helmet, Permissions-Policy
// and CSRF, in that order.
func useSecurityMiddleware(app *fiber.App, isProduction bool) {
	// HTTPS enforcement middleware (only in production)
	app.Use(func(c *fiber.Ctx) error {
		if os.Getenv("ENV") == "production" {
			proto := c.Get("X-Forwarded-Proto")
			if proto == "" {
				proto = c.Protocol()
			}
			if proto != "https" {
				return c.Redirect("https://"+c.Hostname()+c.OriginalURL(), fiber.StatusMovedPermanently)
			}
		}
		return c.Next()
	})

	app.Use(helmet.New(helmet.Config{
		ContentSecurityPolicy:     "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'; upgrade-insecure-requests;",
		CrossOriginEmbedderPolicy: "unsafe-none",
		CrossOriginResourcePolicy: "cross-origin",
		XFrameOptions:             "DENY",
		ContentTypeNosniff:        "nosniff",
		XSSProtection:             "1; mode=block",
		ReferrerPolicy:            "same-origin",
	}))

	// Add Permissions-Policy header
	app.Use(func(c *fiber.Ctx) error {
		c.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		return c.Next()
	})

	// CSRF Middleware
	app.Use(csrf.New(csrf.Config{
		KeyLookup:      "header:X-CSRF-Token",
		ContextKey:     "csrf",
		CookieName:     "csrf_token",
		CookieSameSite: "Lax",
		CookieSecure:   isProduction,
		CookieHTTPOnly: true,
		Expiration:     1 * time.Hour,
		SingleUseToken: false,
		// Webhooks and cookie-less Bearer-token /v1 requests skip CSRF.
		Next: isCSRFExempt,
		Extractor: func(c *fiber.Ctx) (string, error) {
			// Check header first (for HTMX requests)
			if token := c.Get("X-CSRF-Token"); token != "" {
				return token, nil
			}
			// Check form field (for regular form submissions)
			if token := c.FormValue("_csrf"); token != "" {
				return token, nil
			}
			return "", csrf.ErrTokenNotFound
		},
	}))
}

// useSessionMiddleware registers the session and flash middleware. It must
// run after CSRF, which provides the "csrf" local it republishes.
func useSessionMiddleware(app *fiber.App, version string) {
	// Maximum absolute session lifetime (7 days)
	const maxSessionLifetime = 7 * 24 * time.Hour

	// Session and Flash middleware
	app.Use(func(c *fiber.Ctx) error {
		sess, err := handlers.Store.Get(c)
		if err == nil {
			// Check absolute session timeout
			if createdAt := sess.Get("session_created_at"); createdAt != nil {
				if created, ok := createdAt.(int64); ok {
					if time.Since(time.Unix(created, 0)) > maxSessionLifetime {
						// Session expired - destroy and redirect to login
						if err := sess.Destroy(); err != nil {
							logger.FromContext(c.UserContext()).Error("session.destroy_expired_failed", logger.Err(err))
						}
						if handlers.IsAPIPath(c.Path()) {
							// A stale cookie must not turn a /v1 call into a
							// session error: RequireAPIToken, or a public
							// handler, decides with the standard /v1 shape.
							return c.Next()
						}
						if c.Get("Accept") == "application/json" {
							return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Session expired"})
						}
						return c.Next() // Continue without user context
					}
				}
			}

			if userID := sess.Get("user_id"); userID != nil {
				var user models.User
				if err := database.DB.WithContext(c.UserContext()).Preload("Memberships.Organization").First(&user, userID).Error; err == nil {
					// Check if password was changed after session was created
					// If so, invalidate this session (force logout on password reset)
					if createdAt := sess.Get("session_created_at"); createdAt != nil {
						if created, ok := createdAt.(int64); ok {
							sessionTime := time.Unix(created, 0)
							// PasswordChangedAt is zero value for users who never changed password
							if !user.PasswordChangedAt.IsZero() && user.PasswordChangedAt.After(sessionTime) {
								// Session is stale - password was changed after this session was created
								if err := sess.Destroy(); err != nil {
									logger.FromContext(c.UserContext()).Error("session.destroy_stale_failed", logger.Err(err))
								}
								// Continue request without user context (will redirect to login on protected routes)
								return c.Next()
							}
						}
					}
					c.Locals("UserID", userID)
					c.Locals("User", user)
				}
			}

			flashType := sess.Get("flash_type")
			flashMessage := sess.Get("flash_message")
			if flashType != nil && flashMessage != nil {
				c.Locals("Flash", handlers.Flash{
					Type:    flashType.(string),
					Message: flashMessage.(string),
				})
				sess.Delete("flash_type")
				sess.Delete("flash_message")
				if err := sess.Save(); err != nil {
					logger.FromContext(c.UserContext()).Error("session.save_failed", logger.Err(err))
				}
			}
		}

		c.Locals("CSRFToken", c.Locals("csrf"))
		c.Locals("LatestVersion", version)
		return c.Next()
	})
}

// registerRoutes registers every route. It touches no DB, session or template
// state, so a test can call it on a bare app and inspect the route table.
func registerRoutes(app *fiber.App) {
	// /v1 API. Per route, never app.Use or a group that
	// includes /admin:
	//   apiWriteLimiter := handlers.NewAPIWriteLimiter() // ONE per registerRoutes
	//   app.Post("/v1/...", handlers.RequireAPIToken("write"), apiWriteLimiter, h)
	// The limiter must come AFTER RequireAPIToken (it keys by the token's user,
	// which only exists once the token is authenticated), so a group-level
	// limiter would run too early. Share the one instance so the 120/min budget
	// spans endpoints and all of a user's tokens.

	// The per-IP /v1 limiters are registered by useAPILimiters, before the
	// session middleware.

	apiWriteLimiter := handlers.NewAPIWriteLimiter()

	// Static files
	app.Static("/public", "./public")
	app.Static("/favicon.ico", "./public/favicon.ico")
	app.Static("/robots.txt", "./public/robots.txt")
	app.Static("/.well-known/security.txt", "./public/.well-known/security.txt")

	// SEO Routes
	app.Get("/sitemap.xml", handlers.GenerateSitemap)

	// Cached profile pictures; public because profiles are public.
	app.Get("/avatars/:id<int>", handlers.GetAvatar)

	// Swagger UI / API Docs
	app.Get("/swagger/*", swagger.HandlerDefault)
	app.Get("/api-docs", func(c *fiber.Ctx) error {
		return c.Redirect("/swagger/index.html", fiber.StatusMovedPermanently)
	})

	searchLimiter := newSearchLimiter()

	// Routes
	app.Get("/", handlers.Home)
	app.Get("/search", searchLimiter, handlers.Search)
	app.Get("/packs", handlers.GetPacks)
	app.Get("/jobs", handlers.GetJobs)
	app.Get("/registries", handlers.GetRegistries)
	app.Get("/docs", handlers.GetDocs)
	app.Get("/docs/:page", handlers.GetDocsPage)
	app.Get("/docs/:page/:subpage", handlers.GetDocsPage)
	app.Get("/about", handlers.GetAbout)

	// Request Routes (community pack/job requests)
	voteLimiter := limiter.New(limiter.Config{
		Max:        30,
		Expiration: 1 * time.Minute,
		KeyGenerator: func(c *fiber.Ctx) string {
			return c.IP()
		},
		LimitReached: func(c *fiber.Ctx) error {
			return c.Status(fiber.StatusTooManyRequests).SendString("Too many vote requests. Please try again later.")
		},
	})

	app.Get("/requests", handlers.GetRequests)
	app.Get("/requests/new", handlers.RequireAuth, handlers.GetNewRequest)
	app.Post("/requests/new", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.PostNewRequest)
	app.Get("/requests/:id<int>", handlers.GetRequest)
	app.Get("/requests/:id<int>/edit", handlers.RequireAuth, handlers.GetEditRequest)
	app.Post("/requests/:id<int>/edit", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.PostEditRequest)
	app.Delete("/requests/:id<int>", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.DeleteUserRequest)
	app.Post("/requests/:id<int>/vote", handlers.RequireAuth, voteLimiter, handlers.ToggleRequestVote)
	app.Post("/requests/:id<int>/github-issue", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.RetryGitHubIssue)

	// Auth Routes with rate limiter
	authLimiter := limiter.New(limiter.Config{
		Max:        5,
		Expiration: 15 * time.Minute,
		KeyGenerator: func(c *fiber.Ctx) string {
			return c.IP()
		},
		LimitReached: func(c *fiber.Ctx) error {
			return c.Status(fiber.StatusTooManyRequests).SendString("Too many requests. Please try again later.")
		},
	})

	app.Get("/login", handlers.GetLogin)
	app.Post("/login", authLimiter, handlers.PostLogin)
	app.Get("/signup", handlers.GetSignup)
	app.Post("/signup", authLimiter, handlers.PostSignup)
	app.Post("/logout", handlers.Logout)
	app.Get("/forgot-password", handlers.GetForgotPassword)
	app.Post("/forgot-password", authLimiter, handlers.PostForgotPassword)
	app.Get("/reset-password", handlers.GetResetPassword)
	app.Post("/reset-password", authLimiter, handlers.PostResetPassword)
	app.Get("/verify-email", handlers.GetVerifyEmail)
	app.Post("/resend-verification", authLimiter, handlers.PostResendVerification)

	// Org Routes
	app.Get("/orgs/new", handlers.RequireAuth, handlers.GetCreateOrg)
	app.Post("/orgs/new", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.PostCreateOrg)
	app.Get("/settings/tokens", handlers.RequireAuth, handlers.GetTokenSettings)
	app.Post("/settings/tokens", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.PostCreateToken)
	// Revoking needs a login but not a verified email: a user whose verification
	// was cleared must still be able to kill a live token.
	app.Delete("/settings/tokens/:id<int>", handlers.RequireAuth, handlers.DeleteToken)
	app.Get("/orgs/:orgname/settings", handlers.RequireAuth, handlers.RequireOrgOwner, handlers.GetOrgSettings)
	app.Post("/orgs/:orgname/update", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.RequireOrgOwner, handlers.PostUpdateOrg)
	app.Post("/orgs/:orgname/delete", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.RequireOrgOwner, handlers.PostDeleteOrg)
	app.Post("/orgs/:orgname/members/add", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.RequireOrgOwner, handlers.PostAddMember)
	app.Post("/orgs/:orgname/leave", handlers.RequireAuth, handlers.PostLeaveOrg)
	app.Post("/orgs/:orgname/members/:member_id<int>/remove", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.RequireOrgOwner, handlers.PostRemoveMember)

	// OAuth Routes
	app.Get("/auth/:provider", handlers.BeginAuth)
	app.Get("/auth/:provider/callback", handlers.AuthCallback)

	// Admin Routes
	admin := app.Group("/admin", handlers.RequireAdmin)
	admin.Get("/", handlers.GetAdminDashboard)
	admin.Get("/users", handlers.GetAdminUsers)
	admin.Get("/resources", handlers.GetAdminResources)
	admin.Get("/organizations", handlers.GetAdminOrganizations)
	admin.Get("/users/:id<int>/edit", handlers.GetEditUser)
	admin.Post("/users/:id<int>/edit", handlers.PostEditUser)
	admin.Post("/users/:id<int>/toggle-admin", handlers.PostToggleAdmin)
	admin.Delete("/users/:id<int>", handlers.DeleteUser)
	admin.Get("/organizations/:id<int>/edit", handlers.GetEditOrganization)
	admin.Post("/organizations/:id<int>/edit", handlers.PostEditOrganization)
	admin.Delete("/organizations/:id<int>", handlers.DeleteOrganization)
	admin.Get("/settings", handlers.GetAdminSettings)
	admin.Post("/settings", handlers.PostAdminSettings)
	admin.Get("/requests", handlers.GetAdminRequests)
	admin.Post("/requests/:id<int>/status", handlers.PostUpdateRequestStatus)
	admin.Delete("/requests/:id<int>", handlers.DeleteRequest)
	admin.Post("/requests/sync", handlers.PostSyncGitHubRequests)
	admin.Get("/audit", handlers.GetAdminAudit)
	admin.Get("/errors", handlers.GetAdminErrors)
	// Admin membership management
	admin.Post("/organizations/:id<int>/members/add", handlers.PostAdminAddMember)
	admin.Delete("/organizations/:id<int>/members/:member_id<int>", handlers.PostAdminRemoveMember)
	admin.Post("/organizations/:id<int>/members/:member_id<int>/role", handlers.PostAdminChangeMemberRole)
	admin.Delete("/users/:id<int>/memberships/:org_id<int>", handlers.DeleteAdminUserMembership)

	// Resource Routes

	// CRUD Operations (resource_crud.go)
	app.Get("/new", handlers.RequireAuth, handlers.GetNewResource)
	app.Post("/new", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.PostNewResource)
	app.Get("/resource/:id<int>/new-version", handlers.RequireAuth, handlers.GetNewVersion)
	app.Post("/resource/:id<int>/version", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.PostNewVersion)
	app.Get("/:username/:resourcename/edit", handlers.RequireAuth, handlers.GetEditResource)
	app.Post("/resource/:id<int>/edit", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.PostEditResource)
	app.Delete("/resource/:id<int>", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.DeleteResource)
	app.Post("/resource/:id<int>/retry-fetch", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.PostRetryFetch)

	// Webhook Handling (resource_webhooks.go)
	app.Get("/new/my-repos", handlers.RequireAuth, handlers.GetMyRepos)
	app.Get("/new/fetch-info", handlers.RequireAuth, handlers.FetchInfo)
	app.Post("/resource/:id<int>/webhook", handlers.HandleWebhook)
	app.Post("/resource/:id<int>/webhook/reset", handlers.RequireAuth, handlers.RequireVerifiedEmail, handlers.PostResetWebhookSecret)
	app.Get("/resource/:id<int>/fetch-readme", handlers.FetchReadme)

	// Social Features (resource_social.go)
	app.Post("/resource/:id<int>/star", handlers.RequireAuth, handlers.ToggleStar)

	// Dev Routes (disabled in production)
	if os.Getenv("ENV") != "production" {
		app.Get("/api/dev/packs", handlers.GetDevelopmentPacks)
	}

	// API Routes (must be before catch-all /:username routes)
	app.Get("/v1/user", handlers.RequireAPIToken(models.ScopeRead), handlers.GetCurrentUserAPI)
	app.Get("/v1/recent", handlers.ListRecentAPI)
	app.Get("/v1/packs", handlers.ListAllPacksAPI)
	app.Get("/v1/packs/search", searchLimiter, handlers.SearchPacksAPI)
	app.Get("/v1/registries", handlers.ListUserRegistriesAPI)
	app.Get("/v1/registries/search", searchLimiter, handlers.SearchRegistriesAPI)
	app.Get("/v1/jobs", handlers.ListAllJobsAPI)
	app.Get("/v1/jobs/search", searchLimiter, handlers.SearchJobsAPI)
	app.Post("/v1/resources", handlers.RequireAPIToken(models.ScopeWrite), apiWriteLimiter, handlers.CreateResourceAPI)
	app.Get("/v1/resources/:id<int>", handlers.RequireAPIToken(models.ScopeRead), handlers.GetResourceAPI)
	app.Patch("/v1/resources/:id<int>", handlers.RequireAPIToken(models.ScopeWrite), apiWriteLimiter, handlers.UpdateResourceAPI)
	app.Delete("/v1/resources/:id<int>", handlers.RequireAPIToken(models.ScopeWrite), apiWriteLimiter, handlers.DeleteResourceAPI)
	app.Get("/v1/resources/:id<int>/versions", handlers.RequireAPIToken(models.ScopeRead), handlers.ListResourceVersionsAPI)
	app.Post("/v1/resources/:id<int>/versions", handlers.RequireAPIToken(models.ScopeWrite), apiWriteLimiter, handlers.CreateResourceVersionAPI)
	app.Post("/v1/resources/:id<int>/versions/:version/retry", handlers.RequireAPIToken(models.ScopeWrite), apiWriteLimiter, handlers.RetryResourceVersionAPI)
	app.Post("/v1/resources/:id<int>/webhook-secret", handlers.RequireAPIToken(models.ScopeWrite), apiWriteLimiter, handlers.RotateWebhookSecretAPI)
	app.Post("/v1/orgs", handlers.RequireAPIToken(models.ScopeWrite), apiWriteLimiter, handlers.CreateOrgAPI)
	app.Get("/v1/orgs/:name", handlers.RequireAPIToken(models.ScopeRead), handlers.GetOrgAPI)
	app.Patch("/v1/orgs/:name", handlers.RequireAPIToken(models.ScopeWrite), apiWriteLimiter, handlers.UpdateOrgAPI)
	app.Delete("/v1/orgs/:name", handlers.RequireAPIToken(models.ScopeWrite), apiWriteLimiter, handlers.DeleteOrgAPI)
	app.Get("/v1/orgs/:name/members", handlers.RequireAPIToken(models.ScopeRead), handlers.ListOrgMembersAPI)
	app.Put("/v1/orgs/:name/members/:username", handlers.RequireAPIToken(models.ScopeWrite), apiWriteLimiter, handlers.PutOrgMemberAPI)
	app.Delete("/v1/orgs/:name/members/:username", handlers.RequireAPIToken(models.ScopeWrite), apiWriteLimiter, handlers.RemoveOrgMemberAPI)
	app.Get("/v1/namespaces/:namespace/resources/:name", handlers.RequireAPIToken(models.ScopeRead), handlers.GetResourceByNameAPI)
	// Unmatched /v1 paths answer with the JSON 404 instead of falling into the
	// /:username catch-alls below. Register every future /v1 route above this.
	app.All("/v1/*", handlers.APINotFound)

	// Webhook Routes
	app.Post("/webhooks/github/issues", handlers.HandleGitHubIssueWebhook)

	// Namespaced Routes (catch-all, must be last)
	app.Get("/:username", handlers.GetUserProfile)
	app.Get("/:username/:resourcename", handlers.GetResource)
	app.Get("/:username/:resourcename/v", handlers.GetResourceVersion)
	app.Get("/:username/:resourcename/raw", handlers.GetRawResource)
	app.Get("/:username/:resourcename/v/:version/raw", handlers.GetRawResourceVersion)
}

// newSearchLimiter limits the HTML /search page and the /v1 search routes;
// only the /v1 branch answers in the JSON error shape.
func newSearchLimiter() fiber.Handler {
	return limiter.New(limiter.Config{
		Max:        60,
		Expiration: 1 * time.Minute,
		KeyGenerator: func(c *fiber.Ctx) string {
			return c.IP()
		},
		LimitReached: func(c *fiber.Ctx) error {
			if handlers.IsAPIPath(c.Path()) {
				return handlers.APIRateLimited(c)
			}
			return c.Status(fiber.StatusTooManyRequests).SendString("Too many search requests. Please try again later.")
		},
	})
}

// fiberConfig builds the Fiber configuration.
func fiberConfig(views fiber.Views) fiber.Config {
	return fiber.Config{
		Views:                   views,
		ErrorHandler:            handlers.APIErrorHandler,
		EnableTrustedProxyCheck: true,
		TrustedProxies:          trustedProxies(os.Getenv("TRUSTED_PROXIES")),
		ProxyHeader:             fiber.HeaderXForwardedFor,
		// X-Forwarded-For may carry a chain ("visitor, edge"); with validation c.IP() is
		// the first valid address rather than the whole header.
		EnableIPValidation: true,
		// The text banner breaks one-JSON-object-per-line; server.started replaces it.
		DisableStartupMessage: true,
	}
}

// useOuterMiddleware registers the outermost backstop and, when withSentry,
// the sentryfiber hub. Repanic is true so a panic in a middleware outside
// recoverPanics reaches recoverOuter instead of being swallowed as a 200;
// handler panics are recovered inside and never re-panic.
func useOuterMiddleware(app *fiber.App, base *slog.Logger, withSentry bool) {
	app.Use(recoverOuter(base))
	if withSentry {
		app.Use(sentryfiber.New(sentryfiber.Options{Repanic: true}))
	}
}

// recoverOuter turns a panic from the request logging middleware itself into
// a 500. No request context exists this far out, so it logs through base and
// marks the line outer. The panic value stays out of the response body.
func recoverOuter(base *slog.Logger) fiber.Handler {
	return func(c *fiber.Ctx) (err error) {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			base.Error("http.panic",
				slog.Bool("outer", true),
				slog.String("panic", fmt.Sprint(r)),
				slog.String("stack", string(debug.Stack())))
			err = fiber.ErrInternalServerError
		}()
		return c.Next()
	}
}

// sentryOptions are the client options for Run. BeforeSend keeps request
// data out of events; SendDefaultPII stays false.
func sentryOptions(dsn, env, release string) sentry.ClientOptions {
	return sentry.ClientOptions{
		Dsn:              dsn,
		Environment:      env,
		Release:          release,
		AttachStacktrace: true,
		BeforeSend:       scrubSentryEvent,
	}
}

// scrubSentryEvent removes the query string, cookies, body and credential
// headers from an event. The SDK only redacts a built-in list of key names.
func scrubSentryEvent(e *sentry.Event, _ *sentry.EventHint) *sentry.Event {
	r := e.Request
	if r == nil {
		return e
	}
	r.QueryString = ""
	r.Cookies = ""
	r.Data = ""
	r.URL, _, _ = strings.Cut(r.URL, "?")
	r.URL, _, _ = strings.Cut(r.URL, "#")
	for k := range r.Headers {
		for _, h := range []string{"Authorization", "Cookie", "X-Hub-Signature-256", "X-Webhook-Timestamp"} {
			if strings.EqualFold(k, h) {
				delete(r.Headers, k)
			}
		}
	}
	return e
}

// useRequestLogging registers request ID tracing, the structured access log
// and panic recovery, in that order. requestid must run first: RequestLogger
// reads the ID it stores. recoverPanics must sit inside RequestLogger so the
// access line sees the 500 and the panic line carries the request_id.
func useRequestLogging(app *fiber.App, base *slog.Logger) {
	app.Use(requestid.New())
	app.Use(logger.RequestLogger(base))
	app.Use(recoverPanics())
}

// recoverPanics turns a handler panic into a 500, logs one http.panic line
// and reports it to Sentry when a hub is present (SENTRY_DSN set). The panic
// value stays out of the response body. Fiber's recover middleware is avoided:
// the default ErrorHandler would write the panic value into the body.
func recoverPanics() fiber.Handler {
	return func(c *fiber.Ctx) (err error) {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			logger.FromContext(c.UserContext()).Error("http.panic",
				slog.String("panic", fmt.Sprint(r)),
				slog.String("stack", string(debug.Stack())))
			if hub := sentryfiber.GetHubFromContext(c); hub != nil {
				hub.RecoverWithContext(context.WithValue(c.UserContext(), sentry.RequestContextKey, c), r)
			}
			err = fiber.ErrInternalServerError
		}()
		return c.Next()
	}
}

// logStarted emits the single startup line that replaces Fiber's banner.
func logStarted(l *slog.Logger, addr, version string) {
	l.Info("server.started", slog.String("addr", addr), slog.String("version", version))
}

// defaultTrustedProxies covers loopback and the RFC1918 ranges, which is where a reverse
// proxy on the same host or private network connects from. TRUSTED_PROXIES (comma-separated
// IPs or CIDRs) replaces the list when the proxy's source address is elsewhere - it must be
// exactly the proxy's range, because whoever is in it may set X-Forwarded-For, which keys the
// rate limiters and the audit log.
var defaultTrustedProxies = []string{"127.0.0.1/8", "::1", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}

func trustedProxies(env string) []string {
	var out []string
	for p := range strings.SplitSeq(env, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return defaultTrustedProxies
	}
	return out
}

// isCSRFExempt reports whether CSRF is skipped for the request.
func isCSRFExempt(c *fiber.Ctx) bool {
	return isWebhookRequest(c) || isCookielessAPIRequest(c)
}

// isCookielessAPIRequest reports whether the request is a /v1 call without a
// session cookie. Such a request carries no ambient credential for CSRF to
// protect: it authenticates by Bearer token or not at all, and an
// unauthenticated one must reach RequireAPIToken for its 401. With a session
// cookie present the request keeps CSRF. The prefix check is exact and
// case-sensitive so odd spellings fail closed.
func isCookielessAPIRequest(c *fiber.Ctx) bool {
	return strings.HasPrefix(c.Path(), "/v1/") &&
		c.Cookies(handlers.SessionCookieName) == ""
}

// resourceWebhookPath matches exactly /resource/<digits>/webhook; the digit
// check keeps non-numeric ids out of the CSRF exemption.
var resourceWebhookPath = regexp.MustCompile(`^/resource/[0-9]+/webhook$`)

// isWebhookRequest reports whether the request is one of the two
// signature-authenticated webhook POSTs that skip CSRF. Exact path shapes only:
// /resource/:id<int>/webhook/reset is a logged-in form action and keeps CSRF.
func isWebhookRequest(c *fiber.Ctx) bool {
	if c.Method() != fiber.MethodPost {
		return false
	}
	p := c.Path()
	return p == "/webhooks/github/issues" || resourceWebhookPath.MatchString(p)
}
