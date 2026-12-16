package handlers

import (
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// markdownSourceOpen matches an element whose text is rendered by
// renderMarkdown(my.textContent), up to the end of its opening tag.
var markdownSourceOpen = regexp.MustCompile(`_="on load call renderMarkdown\(my\.textContent\)[^"]*">`)

// The Markdown source must start right after the opening tag. Whitespace from
// template indentation becomes part of textContent, and marked reads a first
// line indented by four or more spaces as a code block, so a README's
// "# Title" showed as code until the README was refreshed.
func TestMarkdownSourceHasNoLeadingWhitespace(t *testing.T) {
	files, err := filepath.Glob("../../views/**/*.html")
	require.NoError(t, err)
	top, err := filepath.Glob("../../views/*.html")
	require.NoError(t, err)
	files = append(files, top...)

	found := 0
	for _, f := range files {
		b, err := os.ReadFile(f) //#nosec G304 -- test reads the repository's own templates
		require.NoError(t, err)
		s := string(b)
		for _, loc := range markdownSourceOpen.FindAllStringIndex(s, -1) {
			found++
			rest := s[loc[1]:]
			assert.False(t, strings.HasPrefix(rest, "\n") || strings.HasPrefix(rest, " "),
				"%s: Markdown source must start right after the opening tag", f)
		}
	}
	assert.GreaterOrEqual(t, found, 2, "expected the README and docs templates to render Markdown")
}

func TestResourcePageReadmeSourceUnindented(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "readmeindent1")
	createTestPack(t, user.ID, "readme-indent-pack")

	app := setupTestApp()
	app.Get("/:username/:resourcename", func(c *fiber.Ctx) error {
		c.Locals("UserID", user.ID)
		c.Locals("User", &user)
		return c.Next()
	}, GetResource)

	req := httptest.NewRequest("GET", "/readmeindent1/readme-indent-pack", nil)
	req.Host = "ramble.example"
	resp, err := app.Test(req, -1)
	require.NoError(t, err)
	require.Equal(t, 200, resp.StatusCode)
	b, _ := io.ReadAll(resp.Body)
	page := string(b)

	i := strings.Index(page, `id="readme-content"`)
	require.GreaterOrEqual(t, i, 0, "README element missing")
	loc := markdownSourceOpen.FindStringIndex(page[i:])
	require.NotNil(t, loc)
	assert.True(t, strings.HasPrefix(page[i+loc[1]:], "# readme-indent-pack"),
		"README source must start with its first line: %q", page[i+loc[1]:i+loc[1]+40])
}
