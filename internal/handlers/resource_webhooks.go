package handlers

import (
	"context"
	"errors"
	"log/slog"
	"rmbl/internal/crypto"
	"rmbl/internal/database"
	"rmbl/internal/models"
	"rmbl/internal/services/logger"
	resourcesvc "rmbl/internal/services/resource"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
)

type GitRepoInfo struct {
	Name        string `json:"name"`
	FullURL     string `json:"html_url"`
	Description string `json:"description"`
}

func GetMyRepos(c *fiber.Ctx) error {
	sess, err := Store.Get(c)
	if err != nil || sess.Get("user_id") == nil {
		return c.Status(401).SendString("Unauthorized")
	}
	userID := sess.Get("user_id").(uint)
	var user models.User
	reqDB(c).First(&user, userID)
	if user.AccessToken == "" {
		return c.SendString("<p class='text-sm text-red-500'>No access token found. Please logout and login again.</p>")
	}

	// Decrypt the access token
	accessToken, err := crypto.DecryptToken(user.AccessToken)
	if err != nil {
		return c.SendString("<p class='text-sm text-red-500'>Failed to decrypt access token.</p>")
	}

	var repos []GitRepoInfo
	if user.Provider == "github" {
		agent := fiber.Get("https://api.github.com/user/repos?sort=updated&per_page=50")
		agent.Set("Authorization", "token "+accessToken)
		agent.Set("User-Agent", "RMBL-Registry")
		statusCode, _, errs := agent.Struct(&repos)
		if len(errs) > 0 || statusCode != 200 {
			return c.SendString("<p class='text-sm text-red-500'>Failed to fetch GitHub repositories.</p>")
		}
	} else if user.Provider == "gitlab" {
		type GitLabProject struct {
			Name        string `json:"name"`
			WebURL      string `json:"web_url"`
			Description string `json:"description"`
		}
		var gitlabRepos []GitLabProject
		agent := fiber.Get("https://gitlab.com/api/v4/projects?membership=true&simple=true&per_page=50")
		agent.Set("Authorization", "Bearer "+accessToken)
		statusCode, _, errs := agent.Struct(&gitlabRepos)
		if len(errs) > 0 || statusCode != 200 {
			return c.SendString("<p class='text-sm text-red-500'>Failed to fetch GitLab projects.</p>")
		}
		for _, r := range gitlabRepos {
			repos = append(repos, GitRepoInfo{Name: r.Name, FullURL: r.WebURL, Description: r.Description})
		}
	}
	return c.Render("partials/repo_importer_list", fiber.Map{"Repos": repos})
}

func FetchInfo(c *fiber.Ctx) error {
	repoURL := c.Query("repository_url")
	currentType := c.Query("type")
	existingTags := c.Query("tags")
	if repoURL == "" {
		return c.SendString("")
	}

	// Try to get token from session
	var token string
	sess, err := Store.Get(c)
	if err == nil {
		if uID := sess.Get("user_id"); uID != nil {
			var user models.User
			reqDB(c).First(&user, uID.(uint))
			if user.AccessToken != "" {
				decryptedToken, _ := crypto.DecryptToken(user.AccessToken)
				token = decryptedToken
			}
		}
	}

	name := ""
	description := ""
	license := ""
	filePath := ""
	version := "v1.0.0"
	var tags []string
	if strings.Contains(repoURL, "github.com") {
		repo, err := fetchGitHubMetadata(repoURL, token)
		if err == nil {
			name = repo.Name
			description = repo.Description
			license = repo.License.SpdxID
			tags = append(tags, repo.Topics...)
		}

		if currentType == "job" {
			if v, err := fetchGitHubLatestTag(repoURL, token); err == nil {
				version = v
			}
			if f, err := fetchGitHubJobFile(repoURL, token); err == nil {
				filePath = f
			}
		}
	} else if strings.Contains(repoURL, "gitlab.com") {
		repo, err := fetchGitLabMetadata(repoURL, token)
		if err == nil {
			name = repo.Name
			description = repo.Description
			tags = append(tags, repo.TagList...)
		}

		if currentType == "job" {
			if v, err := fetchGitLabLatestTag(repoURL, token); err == nil {
				version = v
			}
			if f, err := fetchGitLabJobFile(repoURL, token); err == nil {
				filePath = f
			}
		}
	}

	// Merge with existing tags from the form
	tagMap := make(map[string]bool)
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" {
			tagMap[t] = true
		}
	}
	if existingTags != "" {
		for t := range strings.SplitSeq(existingTags, ",") {
			t = strings.ToLower(strings.TrimSpace(t))
			if t != "" {
				tagMap[t] = true
			}
		}
	}

	var mergedTags []string
	for t := range tagMap {
		mergedTags = append(mergedTags, t)
	}
	tagsString := strings.Join(mergedTags, ", ")

	if name == "" {
		trimmedURL := strings.TrimSuffix(repoURL, "/")
		trimmedURL = strings.TrimSuffix(trimmedURL, ".git")
		parts := strings.Split(trimmedURL, "/")
		if len(parts) > 0 {
			name = parts[len(parts)-1]
		}
	}
	if currentType == "job" && filePath == "" {
		filePath = name + ".nomad.hcl"
	} else if currentType == "pack" {
		if metaBody, err := downloadFile(repoURL, "metadata.hcl"); err == nil && metaBody != "" {
			if meta, err := parsePackMetadata(metaBody); err == nil {
				name = meta.Pack.Name
				description = meta.Pack.Description
				return c.Render("partials/resource_form_fields", fiber.Map{"Name": name, "License": license, "Description": description, "Version": meta.Pack.Version, "Type": currentType, "FilePath": filePath, "Tags": tagsString})
			}
		}
	}
	return c.Render("partials/resource_form_fields", fiber.Map{"Name": name, "License": license, "Description": description, "Version": version, "Type": currentType, "FilePath": filePath, "Tags": tagsString})
}

// HandleWebhook godoc
// @Summary Receive Git webhooks
// @Description Endpoint for receiving push and tag events from GitHub or GitLab. Automatically refreshes documentation or creates new versions.
// @Tags webhooks
// @Accept json
// @Param id path string true "Resource ID"
// @Param secret query string true "Webhook secret"
// @Success 200 {string} string "OK"
// @Failure 403 {string} string "Forbidden"
// @Router /resource/{id}/webhook [post]
func HandleWebhook(c *fiber.Ctx) error {
	// Parse before querying: GORM treats a non-numeric string as raw SQL.
	idNum, err := paramID(c, "id")
	if err != nil {
		return c.SendStatus(404)
	}

	var resource models.NomadResource
	if err := reqDB(c).Preload("Versions", func(db *gorm.DB) *gorm.DB {
		return db.Order("resource_versions.created_at DESC")
	}).First(&resource, idNum).Error; err != nil {
		return c.SendStatus(404)
	}

	// Create webhook logger
	webhookLog := logger.FromContext(c.UserContext()).With(
		slog.String("operation", "webhook"),
		slog.Uint64("resource_id", uint64(idNum)),
	)

	valid, isLegacy, reason := validateResourceWebhook(c.Body(), webhookCreds{
		Signature:   c.Get("X-Hub-Signature-256"),
		Timestamp:   c.Get("X-Webhook-Timestamp"),
		GitLabToken: c.Get("X-Gitlab-Token"),
		QuerySecret: c.Query("secret"),
	}, resource.WebhookSecret)

	if !valid {
		// Log validation failure with reason (for debugging)
		webhookLog.Warn("webhook.validation_failed", slog.String("reason", reason))

		// Record failure in database
		resource.LastWebhookDelivery = time.Now()
		resource.LastWebhookStatus = "failure"
		resource.LastWebhookError = "Invalid or missing secret"
		reqDB(c).Save(&resource)

		// Return generic error to client (401 with no details)
		return c.Status(401).SendString("Invalid webhook signature")
	}

	// Handle legacy auth deprecation warning
	if isLegacy {
		c.Set("X-Deprecation-Warning", "Query parameter authentication is deprecated. Migrate to X-Hub-Signature-256 headers.")
		webhookLog.Warn("webhook.legacy_auth_deprecated")
	}

	webhookLog.Info("webhook.validated", slog.Bool("legacy_auth", isLegacy))

	// Initial success state (might be updated later if fetch fails)
	resource.LastWebhookDelivery = time.Now()
	resource.LastWebhookStatus = "success"
	resource.LastWebhookError = ""
	reqDB(c).Save(&resource)

	type GitHubPayload struct {
		Ref     string `json:"ref"`
		RefType string `json:"ref_type"` // "tag"
	}
	type GitLabPayload struct {
		ObjectKind string `json:"object_kind"` // "tag_push"
		Ref        string `json:"ref"`         // "refs/tags/v1.0.0"
	}

	var ghPayload GitHubPayload
	var glPayload GitLabPayload

	newVersion := ""
	isTagEvent := false

	// Try parsing payloads
	if c.Get("X-GitHub-Event") == "create" {
		if err := c.BodyParser(&ghPayload); err != nil {
			return c.Status(fiber.StatusBadRequest).SendString("Invalid GitHub payload")
		}
		if ghPayload.RefType == "tag" {
			newVersion = ghPayload.Ref
			isTagEvent = true
		}
	} else if c.Get("X-Gitlab-Event") == "Tag Push Hook" {
		if err := c.BodyParser(&glPayload); err != nil {
			return c.Status(fiber.StatusBadRequest).SendString("Invalid GitLab payload")
		}
		newVersion = strings.TrimPrefix(glPayload.Ref, "refs/tags/")
		isTagEvent = true
	}

	newVersion = strings.TrimSpace(newVersion)
	if isTagEvent && newVersion != "" {
		created, err := resourcesvc.Service.WithContext(c.UserContext()).ProcessTagEvent(resource.ID, newVersion)
		switch {
		case errors.Is(err, resourcesvc.ErrInvalidVersion):
			webhookLog.Warn("webhook.version_rejected", slog.String("version", newVersion))
			resource.LastWebhookStatus = "failure"
			resource.LastWebhookError = "Tag name is not a valid version"
			reqDB(c).Save(&resource)
			return c.Status(fiber.StatusUnprocessableEntity).SendString("Tag name is not a valid version")
		case err != nil:
			webhookLog.Error("webhook.version_create_failed", logger.Err(err))
			return c.Status(fiber.StatusInternalServerError).SendString("Could not record version")
		case created:
			webhookLog.Info("webhook.version_received", slog.String("version", newVersion))

			// Background Fetch for the NEW version with error propagation to webhook status
			go finishWebhookFetch(detachedLogCtx(c), webhookLog, resource.ID, newVersion, resource.RepositoryURL, string(resource.Type), resource.Name, resource.FilePath, descriptionReplace)

			return c.SendStatus(200)
		}
	}

	// Default behavior: Refresh latest version
	if len(resource.Versions) > 0 {
		latest := resource.Versions[0]

		webhookLog.Info("webhook.latest_version_refresh", slog.String("version", latest.Version))

		// Background Fetch for refresh with error propagation to webhook status
		go finishWebhookFetch(detachedLogCtx(c), webhookLog, resource.ID, latest.Version, resource.RepositoryURL, string(resource.Type), resource.Name, resource.FilePath, descriptionFillEmpty)
	}

	return c.SendStatus(200)
}

// finishWebhookFetch runs the version fetch for a webhook, then records a failed fetch on the resource's webhook status.
func finishWebhookFetch(ctx context.Context, log *slog.Logger, resID uint, vStr, repoURL, resType, resName, filePath string, descMode descriptionMode) {
	fetchVersion(ctx, resID, vStr, repoURL, resType, resName, filePath, descMode)

	// Check if the fetch failed and update webhook error status
	var version models.ResourceVersion
	if err := database.DB.WithContext(ctx).Where("resource_id = ? AND version = ?", resID, vStr).First(&version).Error; err == nil {
		if version.FetchStatus == models.FetchStatusFailed {
			database.DB.WithContext(ctx).Model(&models.NomadResource{}).
				Where("id = ?", resID).
				Updates(map[string]any{
					"last_webhook_status": "failure",
					"last_webhook_error":  "Fetch failed: " + version.FetchError,
				})
			log.Warn("webhook.fetch_failed",
				slog.String("version", vStr),
				slog.String("fetch_error", version.FetchError))
		}
	}
}

func PostResetWebhookSecret(c *fiber.Ctx) error {
	resourceID, err := paramID(c, "id")
	if err != nil {
		return c.Status(404).SendString("Resource not found")
	}
	sess, _ := Store.Get(c)
	currentUserID := sess.Get("user_id").(uint)

	// Reset webhook secret via service
	if _, err := resourcesvc.Service.WithContext(c.UserContext()).ResetWebhookSecret(resourceID, currentUserID); err != nil {
		if errors.Is(err, resourcesvc.ErrUnauthorized) {
			return c.Status(403).SendString("Unauthorized")
		}
		if errors.Is(err, resourcesvc.ErrResourceNotFound) {
			return c.Status(404).SendString("Resource not found")
		}
		return c.Status(fiber.StatusInternalServerError).SendString(err.Error())
	}

	AuditLog(c, "resource.reset_webhook", "resource", resourceID, "", nil)
	SetFlash(c, "success", "Webhook secret has been rotated. Please update your repository settings.")
	c.Set("HX-Refresh", "true")
	return c.SendStatus(200)
}
