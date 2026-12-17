package handlers

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"rmbl/internal/database"
	"rmbl/internal/models"
)

// The public list and detail responses carry what the CLI's info command
// shows: id, namespace, tags, and (detail only) licence, repository URL and
// file path.
func TestPublicResourceResponsesCarryMetadata(t *testing.T) {
	defer cleanupTestData(t)
	user := createTestUser(t, "fieldsuser")

	tags := []models.Tag{{Name: "workflow"}, {Name: "automation"}}
	for i := range tags {
		require.NoError(t, database.DB.Where(models.Tag{Name: tags[i].Name}).FirstOrCreate(&tags[i]).Error)
	}
	job := models.NomadResource{
		Name: "fields-job", Type: models.ResourceTypeJob, UserID: user.ID,
		Description: "A job", License: "MPL-2.0", FilePath: "n8n.nomad.hcl",
		RepositoryURL: "https://github.com/fieldsuser/fields-job", Tags: tags,
	}
	require.NoError(t, database.DB.Create(&job).Error)
	require.NoError(t, database.DB.Create(&models.ResourceVersion{ResourceID: job.ID, Version: "v1.0.0"}).Error)
	pack := models.NomadResource{
		Name: "fields-pack", Type: models.ResourceTypePack, UserID: user.ID,
		Description: "A pack", License: "MIT", FilePath: "packs/p",
		RepositoryURL: "https://github.com/fieldsuser/fields-pack", Tags: tags[:1],
	}
	require.NoError(t, database.DB.Create(&pack).Error)
	require.NoError(t, database.DB.Create(&models.ResourceVersion{ResourceID: pack.ID, Version: "v2.0.0"}).Error)

	app := setupTestApp()
	app.Get("/v1/packs/search", SearchPacksAPI)
	app.Get("/v1/jobs/search", SearchJobsAPI)
	app.Get("/v1/packs", ListAllPacksAPI)
	app.Get("/v1/jobs", ListAllJobsAPI)
	app.Get("/:username/v1/packs/:packname", GetPackAPI)
	app.Get("/:username/v1/jobs/:jobname", GetJobAPI)
	app.Get("/:username/v1/packs", ListPacksAPI)
	app.Get("/:username/:resourcename", GetResource)

	get := func(path string) map[string]any {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Accept", "application/json")
		resp, err := app.Test(req, -1)
		require.NoError(t, err)
		require.Equal(t, fiber.StatusOK, resp.StatusCode, path)
		var out map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out), path)
		return out
	}
	find := func(list any, name string) map[string]any {
		t.Helper()
		for _, e := range list.([]any) {
			if m := e.(map[string]any); m["name"] == name {
				return m
			}
		}
		t.Fatalf("%s not in %v", name, list)
		return nil
	}

	checkSummary := func(t *testing.T, m map[string]any, r models.NomadResource, wantTags []any) {
		assert.EqualValues(t, r.ID, m["id"])
		assert.Equal(t, "fieldsuser", m["namespace"])
		assert.Equal(t, wantTags, m["tags"])
	}
	jobTags := []any{"automation", "workflow"}
	packTags := []any{"workflow"}

	t.Run("lists", func(t *testing.T) {
		checkSummary(t, find(get("/v1/jobs")["jobs"], "fields-job"), job, jobTags)
		checkSummary(t, find(get("/v1/jobs/search?q=fields")["jobs"], "fields-job"), job, jobTags)
		checkSummary(t, find(get("/v1/packs")["packs"], "fields-pack"), pack, packTags)
		checkSummary(t, find(get("/v1/packs/search?q=fields")["packs"], "fields-pack"), pack, packTags)
		checkSummary(t, find(get("/fieldsuser/v1/packs")["packs"], "fields-pack"), pack, packTags)
	})

	checkDetail := func(t *testing.T, m map[string]any, r models.NomadResource, wantTags []any) {
		checkSummary(t, m, r, wantTags)
		assert.Equal(t, r.License, m["license"])
		assert.Equal(t, r.RepositoryURL, m["repository_url"])
		assert.Equal(t, r.FilePath, m["file_path"])
		assert.Len(t, m["versions"], 1)
	}

	t.Run("details", func(t *testing.T) {
		checkDetail(t, get("/fieldsuser/v1/jobs/fields-job"), job, jobTags)
		checkDetail(t, get("/fieldsuser/v1/packs/fields-pack"), pack, packTags)
		// The CLI's info command reads the resource page as JSON.
		checkDetail(t, get("/fieldsuser/fields-job"), job, jobTags)
		checkDetail(t, get("/fieldsuser/fields-pack"), pack, packTags)
	})

	t.Run("no tags is an empty list, not null", func(t *testing.T) {
		bare := models.NomadResource{Name: "fields-bare", Type: models.ResourceTypeJob, UserID: user.ID,
			RepositoryURL: "https://github.com/fieldsuser/bare"}
		require.NoError(t, database.DB.Create(&bare).Error)
		assert.Equal(t, []any{}, find(get("/v1/jobs")["jobs"], "fields-bare")["tags"])
	})
}
