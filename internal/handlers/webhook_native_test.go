package handlers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"

	"rmbl/internal/database"
	"rmbl/internal/models"
)

// githubSignature is what GitHub sends: HMAC-SHA256 of the body alone.
func githubSignature(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestValidateResourceWebhook(t *testing.T) {
	const secret = "s3cret"
	body := []byte(`{"ref":"v1.2.3","ref_type":"tag"}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)

	tests := []struct {
		name   string
		creds  webhookCreds
		stored string
		legacy bool // ALLOW_LEGACY_WEBHOOK_AUTH
		want   bool
	}{
		{"github signature", webhookCreds{Signature: githubSignature(body, secret)}, secret, false, true},
		{"github wrong secret", webhookCreds{Signature: githubSignature(body, "other")}, secret, false, false},
		{"github tampered body", webhookCreds{Signature: githubSignature([]byte(`{"ref":"v9"}`), secret)}, secret, false, false},
		{"github no sha256 prefix", webhookCreds{Signature: strings.TrimPrefix(githubSignature(body, secret), "sha256=")}, secret, false, false},
		{"github empty stored secret", webhookCreds{Signature: githubSignature(body, "")}, "", false, false},
		{"gitlab token", webhookCreds{GitLabToken: secret}, secret, false, true},
		{"gitlab wrong token", webhookCreds{GitLabToken: "nope"}, secret, false, false},
		{"gitlab empty stored secret", webhookCreds{GitLabToken: "x"}, "", false, false},
		{"ramble timestamp format", webhookCreds{Signature: computeTestSignature(body, ts, secret), Timestamp: ts}, secret, false, true},
		// A GitHub-style signature with a timestamp is checked as the Ramble format.
		{"github signature with timestamp", webhookCreds{Signature: githubSignature(body, secret), Timestamp: ts}, secret, false, false},
		{"nothing", webhookCreds{}, secret, false, false},
		{"legacy query secret disabled", webhookCreds{QuerySecret: secret}, secret, false, false},
		{"legacy query secret enabled", webhookCreds{QuerySecret: secret}, secret, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.legacy {
				t.Setenv("ALLOW_LEGACY_WEBHOOK_AUTH", "true")
			} else {
				t.Setenv("ALLOW_LEGACY_WEBHOOK_AUTH", "")
			}
			got, _, reason := validateResourceWebhook(body, tt.creds, tt.stored)
			if got != tt.want {
				t.Errorf("valid = %v (%s), want %v", got, reason, tt.want)
			}
		})
	}
}

// TestHandleWebhook_GitHubNativeDelivery sends a request shaped exactly like a
// GitHub "create" delivery: signature over the body, no timestamp header.
func TestHandleWebhook_GitHubNativeDelivery(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "webhooknative1")
	resource := models.NomadResource{
		Name:          "webhook-native1",
		Type:          models.ResourceTypePack,
		UserID:        user.ID,
		WebhookSecret: "gh-native-secret",
		RepositoryURL: "https://github.com/test/webhook-native1",
	}
	database.DB.Create(&resource)
	database.DB.Create(&models.ResourceVersion{ResourceID: resource.ID, Version: "v1.0.0"})

	app := setupTestApp()
	app.Post("/webhook/:id", HandleWebhook)

	body := []byte(`{"ref": "v2.0.0", "ref_type": "tag"}`)
	req := httptest.NewRequest("POST", "/webhook/"+toString(resource.ID), strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitHub-Event", "create")
	req.Header.Set("X-Hub-Signature-256", githubSignature(body, "gh-native-secret"))

	resp, err := app.Test(req)
	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)

	var n int64
	database.DB.Model(&models.ResourceVersion{}).Where("resource_id = ? AND version = ?", resource.ID, "v2.0.0").Count(&n)
	assert.Equal(t, int64(1), n, "tag v2.0.0 recorded as a version")

	// The same delivery signed with another secret is refused.
	req = httptest.NewRequest("POST", "/webhook/"+toString(resource.ID), strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitHub-Event", "create")
	req.Header.Set("X-Hub-Signature-256", githubSignature(body, "wrong"))
	resp, err = app.Test(req)
	assert.NoError(t, err)
	assert.Equal(t, 401, resp.StatusCode)
}

func TestHandleWebhook_GitLabNativeDelivery(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "webhooknative2")
	resource := models.NomadResource{
		Name:          "webhook-native2",
		Type:          models.ResourceTypePack,
		UserID:        user.ID,
		WebhookSecret: "gl-native-secret",
		RepositoryURL: "https://gitlab.com/test/webhook-native2",
	}
	database.DB.Create(&resource)
	database.DB.Create(&models.ResourceVersion{ResourceID: resource.ID, Version: "v1.0.0"})

	app := setupTestApp()
	app.Post("/webhook/:id", HandleWebhook)

	body := []byte(`{"object_kind": "tag_push", "ref": "refs/tags/v3.0.0"}`)
	req := httptest.NewRequest("POST", "/webhook/"+toString(resource.ID), strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Gitlab-Event", "Tag Push Hook")
	req.Header.Set("X-Gitlab-Token", "gl-native-secret")

	resp, err := app.Test(req)
	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)

	var n int64
	database.DB.Model(&models.ResourceVersion{}).Where("resource_id = ? AND version = ?", resource.ID, "v3.0.0").Count(&n)
	assert.Equal(t, int64(1), n, "tag v3.0.0 recorded as a version")
}

// TestResourcePageWebhookInstructions checks the owner sees GitHub's and
// GitLab's own settings and a webhook URL built by GetBaseURL (plain HTTP here,
// so http://).
func TestResourcePageWebhookInstructions(t *testing.T) {
	defer cleanupTestData(t)

	user := createTestUser(t, "webhookpage1")
	pack := createTestPack(t, user.ID, "webhook-page-pack")

	app := setupTestApp()
	app.Get("/:username/:resourcename", func(c *fiber.Ctx) error {
		c.Locals("UserID", user.ID)
		c.Locals("User", &user)
		return c.Next()
	}, GetResource)

	req := httptest.NewRequest("GET", "/webhookpage1/webhook-page-pack", nil)
	req.Host = "ramble.example"
	resp, err := app.Test(req, -1)
	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
	b, _ := io.ReadAll(resp.Body)
	page := string(b)

	assert.Contains(t, page, "http://ramble.example/resource/"+toString(pack.ID)+"/webhook")
	assert.Contains(t, page, "Branch or tag creation")
	assert.Contains(t, page, "Tag push events")
	assert.NotContains(t, page, "X-Webhook-Timestamp")
	assert.NotContains(t, page, "timestamp.body")
}
