package handlers

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"rmbl/internal/database"
	"rmbl/internal/models"
	"rmbl/internal/services/logger"
	resourcesvc "rmbl/internal/services/resource"
)

// stubRepoDescription makes repoDescription return desc and err, and counts
// calls.
func stubRepoDescription(t *testing.T, desc string, err error) *int {
	t.Helper()
	calls := 0
	orig := repoDescription
	repoDescription = func(string) (string, error) {
		calls++
		return desc, err
	}
	t.Cleanup(func() { repoDescription = orig })
	return &calls
}

func descriptionOf(t *testing.T, id uint) string {
	t.Helper()
	var r models.NomadResource
	require.NoError(t, database.DB.First(&r, id).Error)
	return r.Description
}

func setDescription(t *testing.T, id uint, d string) {
	t.Helper()
	require.NoError(t, database.DB.Model(&models.NomadResource{}).Where("id = ?", id).Update("description", d).Error)
}

func TestSyncDescription(t *testing.T) {
	defer cleanupTestData(t)
	user := createTestUser(t, "descsync1")
	res := createTestJob(t, user.ID, "desc-sync-job")
	ctx := context.Background()
	log := logger.Log

	tests := []struct {
		name     string
		stored   string
		repo     string
		repoErr  error
		mode     descriptionMode
		expected string
	}{
		{"fill empty", "", "From GitHub", nil, descriptionFillEmpty, "From GitHub"},
		{"fill keeps an owner's description", "Owner text", "From GitHub", nil, descriptionFillEmpty, "Owner text"},
		{"replace on a new release", "Old text", "New text", nil, descriptionReplace, "New text"},
		{"empty repo description never clears", "Owner text", "", nil, descriptionReplace, "Owner text"},
		{"whitespace-only repo description never clears", "Owner text", "  \n", nil, descriptionReplace, "Owner text"},
		{"lookup failure leaves it", "Owner text", "", errors.New("status 403"), descriptionReplace, "Owner text"},
		{"trimmed", "", "  Padded  ", nil, descriptionFillEmpty, "Padded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setDescription(t, res.ID, tt.stored)
			stubRepoDescription(t, tt.repo, tt.repoErr)
			syncDescription(ctx, log, res.ID, string(models.ResourceTypeJob), "", "https://github.com/o/r", tt.mode)
			assert.Equal(t, tt.expected, descriptionOf(t, res.ID))
		})
	}

	t.Run("capped length", func(t *testing.T) {
		setDescription(t, res.ID, "")
		stubRepoDescription(t, strings.Repeat("é", maxSyncedDescription+50), nil)
		syncDescription(ctx, log, res.ID, string(models.ResourceTypeJob), "", "https://github.com/o/r", descriptionFillEmpty)
		assert.Equal(t, maxSyncedDescription, len([]rune(descriptionOf(t, res.ID))))
	})

	t.Run("no repository URL skips the lookup", func(t *testing.T) {
		calls := stubRepoDescription(t, "x", nil)
		syncDescription(ctx, log, res.ID, string(models.ResourceTypeJob), "", "", descriptionReplace)
		assert.Zero(t, *calls)
	})
}

func TestSourceDescriptionPrefersPackMetadata(t *testing.T) {
	calls := stubRepoDescription(t, "From GitHub", nil)
	meta := "pack {\n  name = \"p\"\n  description = \"From metadata\"\n  version = \"1.0.0\"\n}\n"

	d, err := sourceDescription(string(models.ResourceTypePack), meta, "https://github.com/o/r")
	require.NoError(t, err)
	assert.Equal(t, "From metadata", d)
	assert.Zero(t, *calls, "metadata.hcl wins without an API call")

	d, err = sourceDescription(string(models.ResourceTypeJob), meta, "https://github.com/o/r")
	require.NoError(t, err)
	assert.Equal(t, "From GitHub", d, "a job ignores pack metadata")

	d, err = sourceDescription(string(models.ResourceTypePack), "not hcl {", "https://github.com/o/r")
	require.NoError(t, err)
	assert.Equal(t, "From GitHub", d, "unparseable metadata falls back to the repository")
}

// A webhook's new tag replaces the description; a refresh of the latest
// version only fills an empty one. The fetch itself fails fast (unsupported
// host); the description sync still runs.
func TestWebhookFetchDescriptionModes(t *testing.T) {
	defer cleanupTestData(t)
	user := createTestUser(t, "descsync2")
	res := createTestJob(t, user.ID, "desc-webhook-job")
	require.NoError(t, database.DB.Create(&models.ResourceVersion{ResourceID: res.ID, Version: "v2.0.0"}).Error)

	origSvc := resourcesvc.Service
	resourcesvc.Service = resourcesvc.NewResourceService(database.DB)
	t.Cleanup(func() { resourcesvc.Service = origSvc })

	stubRepoDescription(t, "Release text", nil)
	ctx := context.Background()

	setDescription(t, res.ID, "Owner text")
	finishWebhookFetch(ctx, logger.Log, res.ID, "v2.0.0", failFastRepoURL, string(res.Type), res.Name, "", descriptionFillEmpty)
	assert.Equal(t, "Owner text", descriptionOf(t, res.ID), "a refresh keeps an existing description")

	finishWebhookFetch(ctx, logger.Log, res.ID, "v2.0.0", failFastRepoURL, string(res.Type), res.Name, "", descriptionReplace)
	assert.Equal(t, "Release text", descriptionOf(t, res.ID), "a new release takes the repository's description")
}

// Every other fetch (create, new version via API or CLI, retry) fills an empty
// description only.
func TestFetchVersionContentFillsEmptyDescription(t *testing.T) {
	defer cleanupTestData(t)
	user := createTestUser(t, "descsync3")
	res := createTestJob(t, user.ID, "desc-fill-job")
	require.NoError(t, database.DB.Create(&models.ResourceVersion{ResourceID: res.ID, Version: "v3.0.0"}).Error)

	origSvc := resourcesvc.Service
	resourcesvc.Service = resourcesvc.NewResourceService(database.DB)
	t.Cleanup(func() { resourcesvc.Service = origSvc })

	stubRepoDescription(t, "Repo text", nil)

	setDescription(t, res.ID, "Owner text")
	fetchVersionContent(context.Background(), res.ID, "v3.0.0", failFastRepoURL, string(res.Type), res.Name, "")
	assert.Equal(t, "Owner text", descriptionOf(t, res.ID))

	setDescription(t, res.ID, "")
	fetchVersionContent(context.Background(), res.ID, "v3.0.0", failFastRepoURL, string(res.Type), res.Name, "")
	assert.Equal(t, "Repo text", descriptionOf(t, res.ID))
}

func TestHandleWebhookDescription(t *testing.T) {
	defer cleanupTestData(t)
	user := createTestUser(t, "descsync4")
	res := models.NomadResource{
		Name:          "desc-webhook-handler",
		Description:   "Owner text",
		Type:          models.ResourceTypeJob,
		UserID:        user.ID,
		WebhookSecret: "desc-secret",
		RepositoryURL: failFastRepoURL,
	}
	require.NoError(t, database.DB.Create(&res).Error)
	require.NoError(t, database.DB.Create(&models.ResourceVersion{ResourceID: res.ID, Version: "v1.0.0"}).Error)

	origSvc := resourcesvc.Service
	resourcesvc.Service = resourcesvc.NewResourceService(database.DB)
	t.Cleanup(func() { resourcesvc.Service = origSvc })
	stubRepoDescription(t, "Release text", nil)

	app := setupTestApp()
	app.Post("/webhook/:id", HandleWebhook)
	deliver := func(event string, body []byte) {
		req := httptest.NewRequest("POST", "/webhook/"+toString(res.ID), strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-Hub-Signature-256", githubSignature(body, "desc-secret"))
		resp, err := app.Test(req)
		require.NoError(t, err)
		require.Equal(t, 200, resp.StatusCode)
	}
	fetchDone := func(version string) func() bool {
		return func() bool {
			var v models.ResourceVersion
			return database.DB.Where("resource_id = ? AND version = ?", res.ID, version).First(&v).Error == nil &&
				v.FetchStatus == models.FetchStatusFailed
		}
	}

	// A delivery that is not a new tag refreshes the latest version and keeps
	// the owner's description.
	deliver("push", []byte(`{"ref": "refs/heads/main"}`))
	require.Eventually(t, fetchDone("v1.0.0"), 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, "Owner text", descriptionOf(t, res.ID))

	// A new tag is a release: the repository's description replaces it.
	deliver("create", []byte(`{"ref": "v2.0.0", "ref_type": "tag"}`))
	require.Eventually(t, fetchDone("v2.0.0"), 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, "Release text", descriptionOf(t, res.ID))
}
