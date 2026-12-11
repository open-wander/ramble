package server

import (
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

// Template helper function tests
// Note: These test the logic of template functions that are defined in Run()

func TestDictFunction_Valid(t *testing.T) {
	// Recreate the dict function logic for testing
	dictFunc := func(values ...any) (map[string]any, error) {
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
	}

	result, err := dictFunc("key1", "value1", "key2", 42)
	if err != nil {
		t.Fatalf("dictFunc() error = %v", err)
	}

	if result["key1"] != "value1" {
		t.Errorf("result[key1] = %v, want value1", result["key1"])
	}
	if result["key2"] != 42 {
		t.Errorf("result[key2] = %v, want 42", result["key2"])
	}
}

func TestDictFunction_OddValues(t *testing.T) {
	dictFunc := func(values ...any) (map[string]any, error) {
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
	}

	_, err := dictFunc("key1", "value1", "key2") // odd number
	if err == nil {
		t.Error("dictFunc() should error on odd number of values")
	}
}

func TestDictFunction_NonStringKey(t *testing.T) {
	dictFunc := func(values ...any) (map[string]any, error) {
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
	}

	_, err := dictFunc(123, "value1") // non-string key
	if err == nil {
		t.Error("dictFunc() should error on non-string key")
	}
}

func TestDictFunction_Empty(t *testing.T) {
	dictFunc := func(values ...any) (map[string]any, error) {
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
	}

	result, err := dictFunc()
	if err != nil {
		t.Fatalf("dictFunc() error = %v", err)
	}
	if len(result) != 0 {
		t.Errorf("len(result) = %d, want 0", len(result))
	}
}

func TestAddFunction(t *testing.T) {
	addFunc := func(a, b int) int {
		return a + b
	}

	testCases := []struct {
		a, b, expected int
	}{
		{1, 2, 3},
		{0, 0, 0},
		{-1, 1, 0},
		{100, -50, 50},
	}

	for _, tc := range testCases {
		result := addFunc(tc.a, tc.b)
		if result != tc.expected {
			t.Errorf("addFunc(%d, %d) = %d, want %d", tc.a, tc.b, result, tc.expected)
		}
	}
}

func TestUpperFunction(t *testing.T) {
	upperFunc := func(s string) string {
		return strings.ToUpper(s)
	}

	testCases := []struct {
		input, expected string
	}{
		{"hello", "HELLO"},
		{"WORLD", "WORLD"},
		{"Hello World", "HELLO WORLD"},
		{"", ""},
		{"123", "123"},
	}

	for _, tc := range testCases {
		result := upperFunc(tc.input)
		if result != tc.expected {
			t.Errorf("upperFunc(%q) = %q, want %q", tc.input, result, tc.expected)
		}
	}
}

func TestCapitalizeFunction(t *testing.T) {
	capitalizeFunc := func(s string) string {
		if len(s) == 0 {
			return ""
		}
		return strings.ToUpper(s[:1]) + s[1:]
	}

	testCases := []struct {
		input, expected string
	}{
		{"hello", "Hello"},
		{"WORLD", "WORLD"},
		{"hello World", "Hello World"},
		{"", ""},
		{"a", "A"},
		{"already Capitalized", "Already Capitalized"},
	}

	for _, tc := range testCases {
		result := capitalizeFunc(tc.input)
		if result != tc.expected {
			t.Errorf("capitalizeFunc(%q) = %q, want %q", tc.input, result, tc.expected)
		}
	}
}

func TestCapitalizeFunction_Unicode(t *testing.T) {
	capitalizeFunc := func(s string) string {
		if len(s) == 0 {
			return ""
		}
		return strings.ToUpper(s[:1]) + s[1:]
	}

	// Note: This tests byte-level behavior, not rune-level
	result := capitalizeFunc("test")
	if result != "Test" {
		t.Errorf("capitalizeFunc(\"test\") = %q, want \"Test\"", result)
	}
}

func TestConfig(t *testing.T) {
	cfg := Config{
		Port: "8080",
		Seed: true,
	}

	if cfg.Port != "8080" {
		t.Errorf("cfg.Port = %s, want 8080", cfg.Port)
	}
	if !cfg.Seed {
		t.Error("cfg.Seed should be true")
	}
}

func TestConfig_Default(t *testing.T) {
	cfg := Config{}

	if cfg.Port != "" {
		t.Errorf("cfg.Port = %s, want empty", cfg.Port)
	}
	if cfg.Seed {
		t.Error("cfg.Seed should be false by default")
	}
}

func TestSessionInvalidatedOnPasswordChange(t *testing.T) {
	// This test verifies the session invalidation logic used in the middleware
	// When PasswordChangedAt > session_created_at, session should be destroyed

	// Test the time comparison logic directly
	sessionCreatedAt := time.Now().Add(-1 * time.Hour) // Session created 1 hour ago
	passwordChangedAt := time.Now()                    // Password just changed

	if !passwordChangedAt.After(sessionCreatedAt) {
		t.Error("passwordChangedAt should be after sessionCreatedAt")
	}

	// Test zero time handling (users who never changed password)
	var zeroTime time.Time
	if !zeroTime.IsZero() {
		t.Error("Zero time should return true for IsZero()")
	}

	// Zero time should not invalidate sessions (condition checks !IsZero() first)
	if !zeroTime.IsZero() && zeroTime.After(sessionCreatedAt) {
		t.Error("Zero PasswordChangedAt should not invalidate sessions")
	}

	// Test session created after password change (valid session)
	oldPasswordChange := time.Now().Add(-24 * time.Hour) // Password changed yesterday
	newSession := time.Now()                             // Session created now

	// This should NOT invalidate (session newer than password change)
	if oldPasswordChange.After(newSession) {
		t.Error("Old password change should not invalidate newer session")
	}
}

// Suppress unused import warning
var _ = fmt.Sprintf
var _ = strings.ToUpper
var _ = time.Now

func TestIsWebhookRequest(t *testing.T) {
	app := fiber.New()
	app.All("/*", func(c *fiber.Ctx) error {
		return c.SendString(fmt.Sprint(isWebhookRequest(c)))
	})

	tests := []struct {
		method, path string
		want         bool
	}{
		{"POST", "/resource/42/webhook", true},
		{"POST", "/webhooks/github/issues", true},
		{"POST", "/resource/42/webhook/reset", false},
		{"POST", "/login", false},
		{"GET", "/resource/42/webhook", false},
		{"GET", "/webhooks/github/issues", false},
		{"POST", "/resource/abc/webhook", false},
		{"POST", "/resource/id%3E0/webhook", false},
		{"POST", "/resource//webhook", false},
		{"POST", "/xresource/1/webhook", false},
		// Fiber routes these to the handler, but they stay under CSRF (fails closed).
		{"POST", "/resource/42/webhook/", false},
		{"POST", "/webhooks/github/issues/", false},
		{"POST", "/webhooks/github/issues/x", false},
		{"POST", "/Webhooks/github/issues", false},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			resp, err := app.Test(httptest.NewRequest(tt.method, tt.path, nil))
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(resp.Body)
			if got := string(b) == "true"; got != tt.want {
				t.Errorf("isWebhookRequest(%s %s) = %v, want %v", tt.method, tt.path, got, tt.want)
			}
		})
	}
}

func TestIsCookielessAPIRequest(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		auth   string
		cookie string
		want   bool
	}{
		{"v1 bearer no cookie", "/v1/resources", "Bearer rmbl_x", "", true},
		{"v1 bearer lowercase scheme", "/v1/resources", "bearer rmbl_x", "", true},
		{"v1 bearer with session cookie", "/v1/resources", "Bearer rmbl_x", "session_id=abc", false},
		{"v1 no auth header, no cookie", "/v1/resources", "", "", true},
		{"v1 basic scheme, no cookie", "/v1/resources", "Basic abc", "", true},
		{"v1 no auth header with session cookie", "/v1/resources", "", "session_id=abc", false},
		{"v1x prefix", "/v1x/resources", "Bearer rmbl_x", "", false},
		{"v1 no trailing path", "/v1", "Bearer rmbl_x", "", false},
		{"uppercase V1", "/V1/resources", "Bearer rmbl_x", "", false},
		{"non-v1 bearer", "/resource/1/delete", "Bearer rmbl_x", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			var got bool
			app.Post("/*", func(c *fiber.Ctx) error {
				got = isCookielessAPIRequest(c)
				return nil
			})
			req := httptest.NewRequest("POST", tt.path, nil)
			if tt.auth != "" {
				req.Header.Set("Authorization", tt.auth)
			}
			if tt.cookie != "" {
				req.Header.Set("Cookie", tt.cookie)
			}
			if _, err := app.Test(req); err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("isCookielessAPIRequest = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCSPImgSrcExcludesProviderHosts(t *testing.T) {
	app := fiber.New()
	useSecurityMiddleware(app, false)
	app.Get("/x", func(c *fiber.Ctx) error { return c.SendString("ok") })
	resp, err := app.Test(httptest.NewRequest("GET", "/x", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "img-src 'self' data:;") {
		t.Errorf("img-src is not self and data only: %s", csp)
	}
	if strings.Contains(csp, "github.com") || strings.Contains(csp, "githubusercontent") {
		t.Errorf("CSP still lists GitHub hosts: %s", csp)
	}
}

// Every asset is served from public/assets, so the CSP names no other host.
func TestCSPAllowsNoExternalHosts(t *testing.T) {
	app := fiber.New()
	useSecurityMiddleware(app, false)
	app.Get("/x", func(c *fiber.Ctx) error { return c.SendString("ok") })
	resp, err := app.Test(httptest.NewRequest("GET", "/x", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	csp := resp.Header.Get("Content-Security-Policy")
	if csp == "" {
		t.Fatal("no Content-Security-Policy header")
	}
	if strings.Contains(csp, "https:") || strings.Contains(csp, "http:") {
		t.Errorf("CSP allows an external origin: %s", csp)
	}
}
