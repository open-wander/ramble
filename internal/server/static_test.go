package server

import (
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
)

// TestStaticFilesServed fetches real files through the routes the server
// registers. fasthttp 1.82 broke Fiber v2's Static (Fiber appends a slash to
// every rewritten path, and fasthttp then wants a directory), so every
// /public file answered 404 while the whole suite stayed green.
func TestStaticFilesServed(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	assets, err := filepath.Glob(filepath.Join("public", "assets", "*"))
	if err != nil || len(assets) == 0 {
		t.Fatalf("no files in public/assets: %v", err)
	}

	app := fiber.New()
	registerRoutes(app)

	paths := []string{"/public/css/style.css", "/favicon.ico", "/robots.txt", "/.well-known/security.txt"}
	for _, a := range assets {
		paths = append(paths, "/"+filepath.ToSlash(a))
	}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			// app.Test gives up after 1s by default, which a busy CI runner can exceed
			// on the first reads from disk.
			resp, err := app.Test(httptest.NewRequest("GET", p, nil), 10_000)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("GET %s: status %d", p, resp.StatusCode)
			}
			got, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join("public", strings.TrimPrefix(p, "/"))
			if strings.HasPrefix(p, "/public/") {
				file = strings.TrimPrefix(p, "/")
			}
			want, err := os.ReadFile(filepath.FromSlash(file)) // #nosec G304 -- the repository's own public directory
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Errorf("GET %s: body differs from the file (%d bytes, want %d)", p, len(got), len(want))
			}
		})
	}
}
