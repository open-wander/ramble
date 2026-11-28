package handlers

import (
	"io"
	"net/http/httptest"
	"net/url"
	"rmbl/internal/database"
	"rmbl/internal/models"
	"rmbl/internal/services/resource"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetRawResource(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "rawuser")

	// Create resource with content
	resource := models.NomadResource{
		Name:          "raw-test-job",
		Description:   "Test job for raw content",
		Type:          models.ResourceTypeJob,
		UserID:        user.ID,
		RepositoryURL: "https://github.com/test/raw-test-job",
	}
	err := database.DB.Create(&resource).Error
	require.NoError(t, err)

	version := models.ResourceVersion{
		ResourceID: resource.ID,
		Version:    "v1.0.0",
		Content:    "job \"test\" {\n  type = \"service\"\n}",
	}
	err = database.DB.Create(&version).Error
	require.NoError(t, err)

	app := setupTestApp()
	app.Get("/:username/:resourcename/raw", GetRawResource)

	req := httptest.NewRequest("GET", "/rawuser/raw-test-job/raw", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)

	// Check content type is plain text
	contentType := resp.Header.Get("Content-Type")
	assert.Contains(t, contentType, "text/plain")
}

func TestGetRawResource_NotFound(t *testing.T) {
	defer cleanupTestData(t)

	createTestUser(t, "rawuser2")

	app := setupTestApp()
	app.Get("/:username/:resourcename/raw", GetRawResource)

	req := httptest.NewRequest("GET", "/rawuser2/nonexistent/raw", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 404, resp.StatusCode)
}

func TestDeleteResource_Unauthenticated(t *testing.T) {
	app := setupTestApp()
	// Route should be behind RequireAuth middleware
	app.Delete("/resource/:id", RequireAuth, DeleteResource)

	req := httptest.NewRequest("DELETE", "/resource/1", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	// RequireAuth redirects to login with 302
	assert.Equal(t, 302, resp.StatusCode)
}

func TestDeleteResource_NotOwner(t *testing.T) {
	defer cleanupTestData(t)

	owner := createTestUser(t, "owner1")
	otherUser := createTestUser(t, "other1")
	resource := createTestPack(t, owner.ID, "owned-pack")

	app := fiber.New()
	InitSession()

	// Authenticate as other user (not owner)
	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", otherUser.ID)
		sess.Save()
		c.Locals("UserID", otherUser.ID)
		c.Locals("User", otherUser)
		return c.Next()
	})

	app.Delete("/resource/:id", DeleteResource)

	req := httptest.NewRequest("DELETE", "/resource/"+toString(resource.ID), nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 403, resp.StatusCode)
}

func TestDeleteResource_Owner(t *testing.T) {
	defer cleanupTestData(t)

	owner := createTestUser(t, "deleteowner")
	resource := createTestPack(t, owner.ID, "deletable-pack")
	resourceID := resource.ID

	app := fiber.New()
	InitSession()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", owner.ID)
		sess.Save()
		c.Locals("UserID", owner.ID)
		c.Locals("User", owner)
		return c.Next()
	})

	app.Delete("/resource/:id", DeleteResource)

	req := httptest.NewRequest("DELETE", "/resource/"+toString(resourceID), nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)

	// Verify resource was deleted
	var count int64
	database.DB.Model(&models.NomadResource{}).Where("id = ?", resourceID).Count(&count)
	assert.Equal(t, int64(0), count)
}

func TestGetResourceVersion(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "versionuser")

	resource := models.NomadResource{
		Name:          "versioned-pack",
		Description:   "Pack with versions",
		Type:          models.ResourceTypePack,
		UserID:        user.ID,
		RepositoryURL: "https://github.com/test/versioned",
	}
	err := database.DB.Create(&resource).Error
	require.NoError(t, err)

	// Create multiple versions
	v1 := models.ResourceVersion{ResourceID: resource.ID, Version: "v1.0.0", Readme: "# Version 1"}
	v2 := models.ResourceVersion{ResourceID: resource.ID, Version: "v2.0.0", Readme: "# Version 2"}
	database.DB.Create(&v1)
	database.DB.Create(&v2)

	app := setupTestApp()
	app.Get("/:username/:resourcename/v", GetResourceVersion)

	req := httptest.NewRequest("GET", "/versionuser/versioned-pack/v?version=v1.0.0", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
}

func TestEscapeLikeString(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"normal", "normal"},
		{"with%percent", "with\\%percent"},
		{"with_underscore", "with\\_underscore"},
		{"with\\backslash", "with\\\\backslash"},
		{"combo%_\\test", "combo\\%\\_\\\\test"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result := escapeLikeString(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// Resource Creation Tests

func TestPostNewResource_Unauthenticated(t *testing.T) {
	app := setupTestApp()
	app.Post("/new", RequireAuth, PostNewResource)

	payload := strings.NewReader("name=test-resource&type=pack&version=v1.0.0")
	req := httptest.NewRequest("POST", "/new", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	// RequireAuth redirects to login
	assert.Equal(t, 302, resp.StatusCode)
}

func TestPostNewResource_MissingFields(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "resourcecreator")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/new", PostNewResource)

	// Missing version
	payload := strings.NewReader("name=test-resource&type=pack")
	req := httptest.NewRequest("POST", "/new", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 400, resp.StatusCode)
}

func TestPostNewResource_Success(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "packcreator")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/new", PostNewResource)

	payload := strings.NewReader("name=my-new-pack&type=pack&version=v1.0.0&description=A+test+pack&repository_url=https://github.com/test/my-new-pack")
	req := httptest.NewRequest("POST", "/new", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)

	// Verify resource was created
	var resource models.NomadResource
	err = database.DB.Where("name = ? AND user_id = ?", "my-new-pack", user.ID).First(&resource).Error
	assert.NoError(t, err)
	assert.Equal(t, "A test pack", resource.Description)
	assert.Equal(t, models.ResourceTypePack, resource.Type)
}

func TestPostNewResource_DuplicateName(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "dupcreator")
	createTestPack(t, user.ID, "existing-pack")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/new", PostNewResource)

	// Try to create resource with same name
	payload := strings.NewReader("name=existing-pack&type=pack&version=v1.0.0&repository_url=https://github.com/test/x&license=MIT")
	req := httptest.NewRequest("POST", "/new", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 400, resp.StatusCode)
}

func TestPostNewResource_JobType(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "jobcreator")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/new", PostNewResource)

	payload := strings.NewReader("name=my-new-job&type=job&version=v1.0.0&description=A+test+job&repository_url=https://github.com/test/x&license=MIT")
	req := httptest.NewRequest("POST", "/new", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)

	// Verify job was created
	var resource models.NomadResource
	err = database.DB.Where("name = ? AND user_id = ?", "my-new-job", user.ID).First(&resource).Error
	assert.NoError(t, err)
	assert.Equal(t, models.ResourceTypeJob, resource.Type)
}

func TestPostNewResource_WithTags(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "tagcreator")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/new", PostNewResource)

	payload := strings.NewReader("name=tagged-pack&type=pack&version=v1.0.0&tags=database,redis,cache&repository_url=https://github.com/test/x&license=MIT")
	req := httptest.NewRequest("POST", "/new", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)

	// Verify tags were created
	var resource models.NomadResource
	err = database.DB.Preload("Tags").Where("name = ?", "tagged-pack").First(&resource).Error
	assert.NoError(t, err)
	assert.Len(t, resource.Tags, 3)
}

func TestPostNewResource_TooManyTags(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "tagflood")
	app := setupTestApp()
	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		_ = sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})
	app.Post("/new", PostNewResource)

	post := func(tags []string) (int, string) {
		form := url.Values{
			"name": {"flood-pack"}, "type": {"pack"}, "version": {"v1.0.0"}, "license": {"MIT"},
			"repository_url": {"https://github.com/test/x"}, "tags": {strings.Join(tags, ",")},
		}
		req := httptest.NewRequest("POST", "/new", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := app.Test(req, -1)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	status, body := post(manyTags(resource.MaxTags + 1))
	assert.Equal(t, 400, status, body)
	assert.Contains(t, body, "at most 10 tags")
	var n int64
	require.NoError(t, database.DB.Model(&models.NomadResource{}).Where("name = ?", "flood-pack").Count(&n).Error)
	assert.EqualValues(t, 0, n)

	status, body = post(manyTags(resource.MaxTags))
	assert.Equal(t, 200, status, body)
}

func TestGetRawResourceVersion(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "rawversionuser")

	resource := models.NomadResource{
		Name:          "versioned-raw-job",
		Description:   "Test job with versions",
		Type:          models.ResourceTypeJob,
		UserID:        user.ID,
		RepositoryURL: "https://github.com/test/versioned-raw",
	}
	err := database.DB.Create(&resource).Error
	require.NoError(t, err)

	// Create multiple versions with different content
	v1 := models.ResourceVersion{ResourceID: resource.ID, Version: "v1.0.0", Content: "job v1 content"}
	v2 := models.ResourceVersion{ResourceID: resource.ID, Version: "v2.0.0", Content: "job v2 content"}
	database.DB.Create(&v1)
	database.DB.Create(&v2)

	app := setupTestApp()
	app.Get("/:username/:resourcename/raw/:version", GetRawResourceVersion)

	// Get v1 content
	req := httptest.NewRequest("GET", "/rawversionuser/versioned-raw-job/raw/v1.0.0", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "text/plain")
}

// Webhook Tests

func TestPostNewVersion_Unauthenticated(t *testing.T) {
	app := setupTestApp()
	app.Post("/resource/:id/version", RequireAuth, PostNewVersion)

	payload := strings.NewReader("version=v2.0.0")
	req := httptest.NewRequest("POST", "/resource/1/version", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 302, resp.StatusCode) // Redirect to login
}

func TestPostNewVersion_MissingVersion(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "versioncreator")
	resource := createTestPack(t, user.ID, "version-test-pack")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/resource/:id/version", PostNewVersion)

	// Missing version field
	payload := strings.NewReader("")
	req := httptest.NewRequest("POST", "/resource/"+toString(resource.ID)+"/version", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 400, resp.StatusCode)
}

func TestPostNewVersion_ResourceNotFound(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "versioncreator2")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/resource/:id/version", PostNewVersion)

	payload := strings.NewReader("version=v2.0.0")
	req := httptest.NewRequest("POST", "/resource/99999/version", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 404, resp.StatusCode)
}

func TestPostNewVersion_Success(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "versioncreator3")
	resource := createTestPack(t, user.ID, "version-success-pack")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/resource/:id/version", PostNewVersion)

	payload := strings.NewReader("version=v2.0.0")
	req := httptest.NewRequest("POST", "/resource/"+toString(resource.ID)+"/version", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)

	// Verify version was created
	var version models.ResourceVersion
	err = database.DB.Where("resource_id = ? AND version = ?", resource.ID, "v2.0.0").First(&version).Error
	assert.NoError(t, err)
}

// PostEditResource Tests

func TestPostEditResource_Unauthenticated(t *testing.T) {
	app := setupTestApp()
	app.Post("/resource/:id/edit", RequireAuth, PostEditResource)

	payload := strings.NewReader("name=newname&type=pack")
	req := httptest.NewRequest("POST", "/resource/1/edit", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 302, resp.StatusCode)
}

func TestPostEditResource_NotOwner(t *testing.T) {
	defer cleanupTestData(t)

	owner := createTestUser(t, "editowner")
	otherUser := createTestUser(t, "editother")
	resource := createTestPack(t, owner.ID, "edit-test-pack")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", otherUser.ID)
		sess.Save()
		c.Locals("UserID", otherUser.ID)
		c.Locals("User", otherUser)
		return c.Next()
	})

	app.Post("/resource/:id/edit", PostEditResource)

	payload := strings.NewReader("name=hacked&type=pack&description=hacked")
	req := httptest.NewRequest("POST", "/resource/"+toString(resource.ID)+"/edit", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 403, resp.StatusCode)
}

func TestPostEditResource_Success(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "edituser")
	resource := createTestPack(t, user.ID, "editable-pack")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/resource/:id/edit", PostEditResource)

	// The edit form must carry an allowed repository URL; the service rejects any other.
	payload := strings.NewReader("name=editable-pack&type=pack&description=Updated+description&license=MIT&repository_url=https://github.com/test/x")
	req := httptest.NewRequest("POST", "/resource/"+toString(resource.ID)+"/edit", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)

	// Verify resource was updated
	var updated models.NomadResource
	database.DB.First(&updated, resource.ID)
	assert.Equal(t, "Updated description", updated.Description)
	assert.Equal(t, "MIT", updated.License)
}

func TestPostEditResource_InvalidRepositoryURL(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "editbadurl")
	resource := createTestPack(t, user.ID, "badurl-pack")
	before := resource.RepositoryURL

	app := setupTestApp()
	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})
	app.Post("/resource/:id/edit", PostEditResource)

	for _, u := range []string{"http://github.com/x/y", "https://evil.example/x"} {
		payload := strings.NewReader("name=badurl-pack&type=pack&description=changed&license=MIT&repository_url=" + u)
		req := httptest.NewRequest("POST", "/resource/"+toString(resource.ID)+"/edit", payload)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := app.Test(req)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		assert.Equal(t, 400, resp.StatusCode, u)
		assert.Contains(t, string(body), "repository URL must be an https URL")

		var got models.NomadResource
		database.DB.First(&got, resource.ID)
		assert.Equal(t, before, got.RepositoryURL)
		assert.NotEqual(t, "changed", got.Description)
	}
}

// PostResetWebhookSecret Tests

func TestGetNewVersion_Unauthenticated(t *testing.T) {
	app := setupTestApp()
	app.Get("/resource/:id/new-version", RequireAuth, GetNewVersion)

	req := httptest.NewRequest("GET", "/resource/1/new-version", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 302, resp.StatusCode)
	assert.Equal(t, "/login", resp.Header.Get("Location"))
}

func TestGetNewVersion_Authenticated(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "newversionpage")
	resource := createTestPack(t, user.ID, "newversion-pack")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Get("/resource/:id/new-version", GetNewVersion)

	req := httptest.NewRequest("GET", "/resource/"+toString(resource.ID)+"/new-version", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
}

// GetEditResource Page Tests

func TestGetEditResource_Unauthenticated(t *testing.T) {
	app := setupTestApp()
	app.Get("/:username/:resourcename/edit", RequireAuth, GetEditResource)

	req := httptest.NewRequest("GET", "/someuser/somepack/edit", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 302, resp.StatusCode)
	assert.Equal(t, "/login", resp.Header.Get("Location"))
}

func TestGetEditResource_NotOwner(t *testing.T) {
	defer cleanupTestData(t)

	owner := createTestUser(t, "editpageowner")
	otherUser := createTestUser(t, "editpageother")
	createTestPack(t, owner.ID, "editpage-pack")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", otherUser.ID)
		sess.Save()
		c.Locals("UserID", otherUser.ID)
		c.Locals("User", otherUser)
		return c.Next()
	})

	app.Get("/:username/:resourcename/edit", GetEditResource)

	req := httptest.NewRequest("GET", "/editpageowner/editpage-pack/edit", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 403, resp.StatusCode)
}

func TestGetEditResource_Owner(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "editpageuser")
	createTestPack(t, user.ID, "myeditpack")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Get("/:username/:resourcename/edit", GetEditResource)

	req := httptest.NewRequest("GET", "/editpageuser/myeditpack/edit", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
}

func TestGetEditResource_NotFound(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "editpagenotfound")

	app := setupTestApp()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Get("/:username/:resourcename/edit", GetEditResource)

	req := httptest.NewRequest("GET", "/editpagenotfound/nonexistent/edit", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 404, resp.StatusCode)
}

// Input validation edge cases

func TestPostNewResource_EmptyVersion(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "emptyversion")

	app := fiber.New()
	InitSession()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/new", PostNewResource)

	// Empty version
	payload := strings.NewReader("name=testres&type=pack&version=&repository_url=https://github.com/test/x&license=MIT")
	req := httptest.NewRequest("POST", "/new", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 400, resp.StatusCode)
}

func TestPostNewResource_EmptyName(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "emptyname")

	app := fiber.New()
	InitSession()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/new", PostNewResource)

	// Empty name
	payload := strings.NewReader("name=&type=pack&version=v1.0.0&repository_url=https://github.com/test/x&license=MIT")
	req := httptest.NewRequest("POST", "/new", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 400, resp.StatusCode)
}

func TestPostNewResource_InvalidTags(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "invalidtags")

	app := fiber.New()
	InitSession()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/new", PostNewResource)

	// Tags with invalid characters are silently ignored
	payload := strings.NewReader("name=invalidtagsres&type=pack&version=v1.0.0&tags=x,valid-tag,ab@cd&repository_url=https://github.com/test/x&license=MIT")
	req := httptest.NewRequest("POST", "/new", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode) // Resource created, invalid tags ignored

	// Verify only valid tag was added
	var resource models.NomadResource
	database.DB.Preload("Tags").Where("name = ?", "invalidtagsres").First(&resource)
	// "x" is too short (< 2 chars), "ab@cd" has invalid char
	// Only "valid-tag" should be added
	assert.Equal(t, 1, len(resource.Tags))
	assert.Equal(t, "valid-tag", resource.Tags[0].Name)
}

func TestPostNewVersion_EmptyVersion(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "emptyversionuser")

	resource := models.NomadResource{
		Name:   "emptyversionres",
		Type:   models.ResourceTypePack,
		UserID: user.ID,
	}
	database.DB.Create(&resource)

	app := fiber.New()
	InitSession()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/resource/:id/versions", PostNewVersion)

	payload := strings.NewReader("version=")
	req := httptest.NewRequest("POST", "/resource/"+toString(resource.ID)+"/versions", payload)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 400, resp.StatusCode)
}

func TestPostNewVersion_UnsafeVersion(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "unsafeversionuser")
	resource := models.NomadResource{Name: "unsafeversionres", Type: models.ResourceTypePack, UserID: user.ID}
	database.DB.Create(&resource)

	app := fiber.New()
	InitSession()
	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})
	app.Post("/resource/:id/versions", PostNewVersion)

	for _, v := range []string{"v1.tar.gz#/../../..", "../x", "a/b", "v1%2e%2e"} {
		form := url.Values{"version": {v}}
		req := httptest.NewRequest("POST", "/resource/"+toString(resource.ID)+"/versions", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := app.Test(req)
		assert.NoError(t, err)
		assert.Equal(t, 400, resp.StatusCode, v)
		body, _ := io.ReadAll(resp.Body)
		assert.Contains(t, string(body), "may contain only letters")
	}
	var n int64
	database.DB.Model(&models.ResourceVersion{}).Where("resource_id = ?", resource.ID).Count(&n)
	assert.Zero(t, n)
}

func TestGetRawResource_InvalidFilePath(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "rawfileuser")

	resource := models.NomadResource{
		Name:   "rawfileres",
		Type:   models.ResourceTypeJob,
		UserID: user.ID,
	}
	database.DB.Create(&resource)

	version := models.ResourceVersion{
		ResourceID: resource.ID,
		Version:    "v1.0.0",
		Content:    "job content",
	}
	database.DB.Create(&version)

	app := fiber.New()

	app.Get("/:username/:resourcename/raw", GetRawResource)

	// Test without version query param
	req := httptest.NewRequest("GET", "/"+user.Username+"/rawfileres/raw", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
}

// PostRetryFetch Tests

func TestPostRetryFetch_NotOwner(t *testing.T) {
	defer cleanupTestData(t)

	owner := createTestUser(t, "retryowner")
	otherUser := createTestUser(t, "retryother")
	resource := createTestPack(t, owner.ID, "retry-pack")

	// Set latest version to failed state
	var version models.ResourceVersion
	database.DB.Where("resource_id = ?", resource.ID).First(&version)
	database.DB.Model(&version).Updates(map[string]any{
		"fetch_status": models.FetchStatusFailed,
		"fetch_error":  "test error",
	})

	app := fiber.New()
	InitSession()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", otherUser.ID)
		sess.Save()
		c.Locals("UserID", otherUser.ID)
		c.Locals("User", otherUser)
		return c.Next()
	})

	app.Post("/resource/:id/retry-fetch", PostRetryFetch)

	req := httptest.NewRequest("POST", "/resource/"+toString(resource.ID)+"/retry-fetch", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 403, resp.StatusCode)
}

func TestPostRetryFetch_Owner(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "retryuser")
	resource := createTestPack(t, user.ID, "retry-success-pack")

	// Set latest version to failed state
	var version models.ResourceVersion
	database.DB.Where("resource_id = ?", resource.ID).First(&version)
	database.DB.Model(&version).Updates(map[string]any{
		"fetch_status": models.FetchStatusFailed,
		"fetch_error":  "connection timeout",
	})

	app := fiber.New()
	InitSession()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/resource/:id/retry-fetch", PostRetryFetch)

	req := httptest.NewRequest("POST", "/resource/"+toString(resource.ID)+"/retry-fetch", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)

	// Verify fetch status was reset (may already be "fetching" due to background goroutine)
	var updated models.ResourceVersion
	database.DB.Where("resource_id = ?", resource.ID).First(&updated)
	assert.NotEqual(t, models.FetchStatusFailed, updated.FetchStatus)
	assert.Empty(t, updated.FetchError)
}

func TestPostRetryFetch_NotFailed(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "retrynotfailed")
	resource := createTestPack(t, user.ID, "retry-notfailed-pack")

	// Version is in default state (pending), not failed
	app := fiber.New()
	InitSession()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Post("/resource/:id/retry-fetch", PostRetryFetch)

	req := httptest.NewRequest("POST", "/resource/"+toString(resource.ID)+"/retry-fetch", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 400, resp.StatusCode)
}

func TestDeleteResource_ResourceNotFound(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "deletenotfound")

	app := fiber.New()
	InitSession()

	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})

	app.Delete("/resource/:id", DeleteResource)

	req := httptest.NewRequest("DELETE", "/resource/99999", nil)
	resp, err := app.Test(req)

	assert.NoError(t, err)
	assert.Equal(t, 404, resp.StatusCode)
}

func TestPostNewVersion_DuplicateIsRejected(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "versiondup")
	res := models.NomadResource{Name: "version-dup-pack", Type: models.ResourceTypePack, UserID: user.ID, RepositoryURL: failFastRepoURL}
	require.NoError(t, database.DB.Create(&res).Error)
	require.NoError(t, database.DB.Create(&models.ResourceVersion{ResourceID: res.ID, Version: "v1.0.0", FetchStatus: models.FetchStatusCompleted}).Error)

	app := setupTestApp()
	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})
	app.Post("/resource/:id/version", PostNewVersion)

	req := httptest.NewRequest("POST", "/resource/"+toString(res.ID)+"/version", strings.NewReader("version=v1.0.0"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	assert.Equal(t, 400, resp.StatusCode)
	assert.Contains(t, string(body), "already exists")
	assert.Len(t, versionRowsOf(t, res.ID, "v1.0.0"), 1)

	var audits int64
	require.NoError(t, database.DB.Model(&models.AuditLog{}).Where("action = ? AND target_id = ?", "resource.version_create", res.ID).Count(&audits).Error)
	assert.Zero(t, audits)
}
