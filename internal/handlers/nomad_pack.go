package handlers

import (
	"errors"
	"fmt"
	"net/url"
	"rmbl/internal/models"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
)

type PackSummary struct {
	ID          uint     `json:"id" example:"42"`
	Name        string   `json:"name"`
	Namespace   string   `json:"namespace"`
	Description string   `json:"description"`
	Tags        []string `json:"tags" example:"database,sql"`
}

type PackDetail struct {
	ID            uint          `json:"id" example:"42"`
	Name          string        `json:"name"`
	Namespace     string        `json:"namespace"`
	Description   string        `json:"description"`
	RepositoryURL string        `json:"repository_url" example:"https://github.com/alice/packs"`
	FilePath      string        `json:"file_path" example:"packs/mysql"`
	License       string        `json:"license" example:"MIT"`
	Tags          []string      `json:"tags" example:"database,sql"`
	Versions      []PackVersion `json:"versions"`
}

// resourceTagNames returns the names of tags, sorted, never nil.
func resourceTagNames(tags []models.Tag) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		out = append(out, t.Name)
	}
	slices.Sort(out)
	return out
}

// packSummary builds the list view of r. r needs User, Organization and Tags
// loaded.
func packSummary(r models.NomadResource) PackSummary {
	return PackSummary{
		ID:          r.ID,
		Name:        r.Name,
		Namespace:   getResourceNamespace(r),
		Description: r.Description,
		Tags:        resourceTagNames(r.Tags),
	}
}

// packDetail builds the detail view of r. r needs User, Organization, Tags and
// Versions loaded.
func packDetail(r models.NomadResource) PackDetail {
	versions := make([]PackVersion, len(r.Versions))
	for i, v := range r.Versions {
		versions[i] = PackVersion{
			Version: v.Version,
			URL:     getDownloadURL(r.RepositoryURL, v.Version),
		}
	}
	return PackDetail{
		ID:            r.ID,
		Name:          r.Name,
		Namespace:     getResourceNamespace(r),
		Description:   r.Description,
		RepositoryURL: r.RepositoryURL,
		FilePath:      r.FilePath,
		License:       r.License,
		Tags:          resourceTagNames(r.Tags),
		Versions:      versions,
	}
}

// listPreloads loads what packSummary and packDetail need, apart from Versions.
func listPreloads(q *gorm.DB) *gorm.DB {
	return q.Preload("User").Preload("Organization").Preload("Tags")
}

type PackVersion struct {
	Version string `json:"version"`
	URL     string `json:"url"`
}

// ListPacksAPI godoc
// @Summary List packs in a namespace
// @Description Fetch a list of all Nomad Packs within a specific user or organization namespace.
// @Tags nomad-pack
// @Produce json
// @Param username path string true "Namespace (user or org)"
// @Success 200 {object} map[string][]PackSummary
// @Failure 404 {object} APIErrorResponse
// @Failure 500 {object} APIErrorResponse
// @ID listNamespacePacks
// @Router /{username}/v1/packs [get]
func ListPacksAPI(c *fiber.Ctx) error {
	namespace := c.Params("username")

	var userID uint
	var orgID *uint

	var user models.User
	if err := reqDB(c).Where(iEq("username"), namespace).First(&user).Error; err == nil {
		userID = user.ID
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
	} else {
		var org models.Organization
		if err := reqDB(c).Where(iEq("name"), namespace).First(&org).Error; err == nil {
			orgID = &org.ID
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
		} else {
			return APIError(c, fiber.StatusNotFound, codeNotFound, "namespace not found")
		}
	}

	var resources []models.NomadResource
	dbQuery := listPreloads(reqDB(c)).Where("type = ?", models.ResourceTypePack)
	if orgID != nil {
		dbQuery = dbQuery.Where("organization_id = ?", *orgID)
	} else {
		dbQuery = dbQuery.Where("user_id = ? AND organization_id IS NULL", userID)
	}

	if err := dbQuery.Find(&resources).Error; err != nil {
		return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
	}

	summaries := make([]PackSummary, len(resources))
	for i, r := range resources {
		summaries[i] = packSummary(r)
	}

	return c.JSON(fiber.Map{"packs": summaries})
}

// ListAllPacksAPI godoc
// @Summary List all packs
// @Description Fetch a list of all Nomad Packs available in the registry across all namespaces.
// @Tags nomad-pack
// @Produce json
// @Success 200 {object} map[string][]PackSummary
// @Failure 500 {object} APIErrorResponse
// @ID listPacks
// @Router /v1/packs [get]
func ListAllPacksAPI(c *fiber.Ctx) error {
	var resources []models.NomadResource
	if err := listPreloads(reqDB(c)).Where("type = ?", models.ResourceTypePack).Find(&resources).Error; err != nil {
		return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
	}

	summaries := make([]PackSummary, len(resources))
	for i, r := range resources {
		summaries[i] = packSummary(r)
	}

	return c.JSON(fiber.Map{"packs": summaries})
}

// getResourceNamespace returns the namespace (username or org name) for a resource
func getResourceNamespace(r models.NomadResource) string {
	if r.OrganizationID != nil && r.Organization.Name != "" {
		return r.Organization.Name
	}
	if r.User.Username != "" {
		return r.User.Username
	}
	return ""
}

// GetPackAPI godoc
// @Summary Get pack details
// @Description Fetch detailed metadata and version history for a specific Nomad Pack.
// @Tags nomad-pack
// @Produce json
// @Param username path string true "Namespace (user or org)"
// @Param packname path string true "Pack name"
// @Success 200 {object} PackDetail
// @Failure 404 {object} APIErrorResponse
// @Failure 500 {object} APIErrorResponse
// @ID getNamespacePack
// @Router /{username}/v1/packs/{packname} [get]
func GetPackAPI(c *fiber.Ctx) error {
	namespace := c.Params("username")
	packname := c.Params("packname")

	var userID uint
	var orgID *uint

	var user models.User
	if err := reqDB(c).Where(iEq("username"), namespace).First(&user).Error; err == nil {
		userID = user.ID
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
	} else {
		var org models.Organization
		if err := reqDB(c).Where(iEq("name"), namespace).First(&org).Error; err == nil {
			orgID = &org.ID
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
		} else {
			return APIError(c, fiber.StatusNotFound, codeNotFound, "namespace not found")
		}
	}

	var resource models.NomadResource
	dbQuery := listPreloads(reqDB(c)).Preload("Versions").Where("type = ?", models.ResourceTypePack).Where(iEq("name"), packname)
	if orgID != nil {
		dbQuery = dbQuery.Where("organization_id = ?", *orgID)
	} else {
		dbQuery = dbQuery.Where("user_id = ? AND organization_id IS NULL", userID)
	}

	if err := dbQuery.First(&resource).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
		}
		return APIError(c, fiber.StatusNotFound, codeNotFound, "pack not found")
	}

	return c.JSON(packDetail(resource))
}

// GetRegistries godoc
// @Summary List all namespaces acting as registries
// @Description Fetch a list of all users and organizations that have published at least one Nomad Pack.
// @Tags registries
// @Produce html
// @Success 200 {string} string "HTML content"
// @Router /registries [get]
func GetRegistries(c *fiber.Ctx) error {
	var registries []struct {
		Name string
		Type string
	}

	// Query for unique owners of resources of type 'pack'
	err := reqDB(c).Table("nomad_resources").
		Select("DISTINCT COALESCE(organizations.name, users.username) as name, CASE WHEN organization_id IS NOT NULL THEN 'organization' ELSE 'user' END as type").
		Joins("LEFT JOIN users ON users.id = nomad_resources.user_id").
		Joins("LEFT JOIN organizations ON organizations.id = nomad_resources.organization_id").
		Where("nomad_resources.type = ?", models.ResourceTypePack).
		Scan(&registries).Error

	if err != nil {
		return c.Status(500).SendString("Database error")
	}

	return c.Render("registries", MergeContext(BaseContext(c), fiber.Map{
		"Page":       "registries",
		"Title":      "User Registries",
		"Registries": registries,
		"Host":       c.Hostname(),
	}), "layouts/main")
}

// ListUserRegistriesAPI godoc
// @Summary List all registry namespaces (JSON)
// @Description Returns a JSON list of all namespaces that contain at least one Nomad Pack.
// @Tags nomad-pack
// @Produce json
// @Success 200 {object} map[string][]string
// @Failure 500 {object} APIErrorResponse
// @ID listRegistries
// @Router /v1/registries [get]
func ListUserRegistriesAPI(c *fiber.Ctx) error {
	var names []string
	err := livePackNamespaces(reqDB(c)).
		Select("DISTINCT COALESCE(organizations.name, users.username)").
		Pluck("coalesce", &names).Error

	if err != nil {
		return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
	}

	return c.JSON(fiber.Map{"registries": names})
}

// livePackNamespaces returns a query over live pack resources joined to their
// owning namespace. Table() gets no soft-delete scope, so every table is
// filtered by hand: the join conditions drop a deleted user or organisation,
// and the owner check requires the namespace that owns the resource to be
// alive. An organisation resource needs a live organisation (it must not fall
// back to the creator's username), while a live organisation stays listed when
// its creator was deleted.
func livePackNamespaces(db *gorm.DB) *gorm.DB {
	return db.Table("nomad_resources").
		Joins("LEFT JOIN users ON users.id = nomad_resources.user_id AND users.deleted_at IS NULL").
		Joins("LEFT JOIN organizations ON organizations.id = nomad_resources.organization_id AND organizations.deleted_at IS NULL").
		Where("nomad_resources.type = ?", models.ResourceTypePack).
		Where("nomad_resources.deleted_at IS NULL").
		Where("((nomad_resources.organization_id IS NOT NULL AND organizations.id IS NOT NULL) OR (nomad_resources.organization_id IS NULL AND users.id IS NOT NULL))")
}

// SearchRegistriesAPI godoc
// @Summary Search registry namespaces
// @Description Search for namespaces (users/orgs) that have published Nomad Packs.
// @Tags nomad-pack
// @Produce json
// @Param q query string true "Search query"
// @Success 200 {object} map[string][]string
// @Failure 429 {object} APIErrorResponse
// @Failure 500 {object} APIErrorResponse
// @ID searchRegistries
// @Router /v1/registries/search [get]
func SearchRegistriesAPI(c *fiber.Ctx) error {
	query := c.Query("q")
	if query == "" {
		return c.JSON(fiber.Map{"registries": []string{}})
	}

	searchParam := "%" + escapeLikeString(query) + "%"
	var names []string
	err := livePackNamespaces(reqDB(c)).
		Select("DISTINCT COALESCE(organizations.name, users.username) as namespace").
		Where("COALESCE(organizations.name, users.username) ILIKE ? ESCAPE '\\'", searchParam).
		Pluck("namespace", &names).Error

	if err != nil {
		return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
	}

	return c.JSON(fiber.Map{"registries": names})
}

// SearchPacksAPI godoc
// @Summary Search packs
// @Description Search for Nomad Packs across all namespaces by name or description.
// @Tags nomad-pack
// @Produce json
// @Param q query string true "Search query"
// @Success 200 {object} map[string][]PackSummary
// @Failure 429 {object} APIErrorResponse
// @Failure 500 {object} APIErrorResponse
// @ID searchPacks
// @Router /v1/packs/search [get]
func SearchPacksAPI(c *fiber.Ctx) error {
	query := c.Query("q")
	if query == "" {
		return c.JSON(fiber.Map{"packs": []PackSummary{}})
	}

	var resources []models.NomadResource
	searchParam := "%" + escapeLikeString(query) + "%"
	err := listPreloads(reqDB(c)).
		Where("type = ? AND (name ILIKE ? ESCAPE '\\' OR description ILIKE ? ESCAPE '\\')", models.ResourceTypePack, searchParam, searchParam).
		Limit(20).Find(&resources).Error

	if err != nil {
		return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
	}

	summaries := make([]PackSummary, len(resources))
	for i, r := range resources {
		summaries[i] = packSummary(r)
	}

	return c.JSON(fiber.Map{"packs": summaries})
}

// JobSummary represents a job in list responses
type JobSummary struct {
	ID          uint     `json:"id" example:"42"`
	Name        string   `json:"name"`
	Namespace   string   `json:"namespace"`
	Description string   `json:"description"`
	Tags        []string `json:"tags" example:"database,sql"`
}

// JobDetail represents detailed job information
type JobDetail struct {
	ID            uint          `json:"id" example:"42"`
	Name          string        `json:"name"`
	Namespace     string        `json:"namespace"`
	Description   string        `json:"description"`
	RepositoryURL string        `json:"repository_url" example:"https://github.com/alice/jobs"`
	FilePath      string        `json:"file_path" example:"jobs/web.nomad.hcl"`
	License       string        `json:"license" example:"MIT"`
	Tags          []string      `json:"tags" example:"database,sql"`
	Versions      []PackVersion `json:"versions"` // Reuse PackVersion structure
}

// ListAllJobsAPI godoc
// @Summary List all jobs
// @Description Fetch a list of all Nomad Jobs available in the registry across all namespaces.
// @Tags nomad-job
// @Produce json
// @Success 200 {object} map[string][]JobSummary
// @Failure 500 {object} APIErrorResponse
// @ID listJobs
// @Router /v1/jobs [get]
func ListAllJobsAPI(c *fiber.Ctx) error {
	var resources []models.NomadResource
	if err := listPreloads(reqDB(c)).Where("type = ?", models.ResourceTypeJob).Find(&resources).Error; err != nil {
		return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
	}

	summaries := make([]JobSummary, len(resources))
	for i, r := range resources {
		summaries[i] = JobSummary(packSummary(r))
	}

	return c.JSON(fiber.Map{"jobs": summaries})
}

// SearchJobsAPI godoc
// @Summary Search jobs
// @Description Search for Nomad Jobs across all namespaces by name or description.
// @Tags nomad-job
// @Produce json
// @Param q query string true "Search query"
// @Success 200 {object} map[string][]JobSummary
// @Failure 429 {object} APIErrorResponse
// @Failure 500 {object} APIErrorResponse
// @ID searchJobs
// @Router /v1/jobs/search [get]
func SearchJobsAPI(c *fiber.Ctx) error {
	query := c.Query("q")
	if query == "" {
		return c.JSON(fiber.Map{"jobs": []JobSummary{}})
	}

	var resources []models.NomadResource
	searchParam := "%" + escapeLikeString(query) + "%"
	err := listPreloads(reqDB(c)).
		Where("type = ? AND (name ILIKE ? ESCAPE '\\' OR description ILIKE ? ESCAPE '\\')", models.ResourceTypeJob, searchParam, searchParam).
		Limit(20).Find(&resources).Error

	if err != nil {
		return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
	}

	summaries := make([]JobSummary, len(resources))
	for i, r := range resources {
		summaries[i] = JobSummary(packSummary(r))
	}

	return c.JSON(fiber.Map{"jobs": summaries})
}

// GetJobAPI godoc
// @Summary Get job details
// @Description Fetch detailed metadata and version history for a specific Nomad Job.
// @Tags nomad-job
// @Produce json
// @Param username path string true "Namespace (user or org)"
// @Param jobname path string true "Job name"
// @Success 200 {object} JobDetail
// @Failure 404 {object} APIErrorResponse
// @Failure 500 {object} APIErrorResponse
// @ID getNamespaceJob
// @Router /{username}/v1/jobs/{jobname} [get]
func GetJobAPI(c *fiber.Ctx) error {
	namespace := c.Params("username")
	jobname := c.Params("jobname")

	var userID uint
	var orgID *uint

	var user models.User
	if err := reqDB(c).Where(iEq("username"), namespace).First(&user).Error; err == nil {
		userID = user.ID
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
	} else {
		var org models.Organization
		if err := reqDB(c).Where(iEq("name"), namespace).First(&org).Error; err == nil {
			orgID = &org.ID
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
		} else {
			return APIError(c, fiber.StatusNotFound, codeNotFound, "namespace not found")
		}
	}

	var resource models.NomadResource
	dbQuery := listPreloads(reqDB(c)).Preload("Versions").Where("type = ?", models.ResourceTypeJob).Where(iEq("name"), jobname)
	if orgID != nil {
		dbQuery = dbQuery.Where("organization_id = ?", *orgID)
	} else {
		dbQuery = dbQuery.Where("user_id = ? AND organization_id IS NULL", userID)
	}

	if err := dbQuery.First(&resource).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
		}
		return APIError(c, fiber.StatusNotFound, codeNotFound, "job not found")
	}

	return c.JSON(JobDetail(packDetail(resource)))
}

// getDownloadURL constructs a tarball download URL for GitHub or GitLab.
func getDownloadURL(repoURL string, version string) string {
	repoURL = strings.TrimSuffix(repoURL, ".git")
	repoURL = strings.TrimSuffix(repoURL, "/")

	version = url.PathEscape(version)

	if strings.Contains(repoURL, "github.com") {
		// https://github.com/owner/repo/archive/refs/tags/v1.0.0.tar.gz
		return fmt.Sprintf("%s/archive/refs/tags/%s.tar.gz", repoURL, version)
	}

	if strings.Contains(repoURL, "gitlab.com") {
		// https://gitlab.com/owner/repo/-/archive/v1.0.0/repo-v1.0.0.tar.gz
		parts := strings.Split(repoURL, "/")
		repoName := parts[len(parts)-1]
		return fmt.Sprintf("%s/-/archive/%s/%s-%s.tar.gz", repoURL, version, repoName, version)
	}

	return repoURL // Fallback to repo URL
}

// RecentResource represents a recently updated resource in the API response.
type RecentResource struct {
	ID            uint      `json:"id"`
	Name          string    `json:"name"`
	Namespace     string    `json:"namespace"`
	Type          string    `json:"type"`
	Description   string    `json:"description"`
	LatestVersion string    `json:"latest_version"`
	Tags          []string  `json:"tags"`
	UpdatedAt     time.Time `json:"updated_at"`
	URL           string    `json:"url"`
}

// ListRecentAPI godoc
// @Summary List recently updated resources
// @Description Fetch a list of recently updated packs and jobs, optionally filtered by time.
// @Tags resources
// @Produce json
// @Param since query string false "ISO8601 timestamp to filter resources updated after this time"
// @Param limit query int false "Maximum number of results (default 50, max 100)"
// @Success 200 {object} map[string][]RecentResource
// @Failure 500 {object} APIErrorResponse
// @ID listRecent
// @Router /v1/recent [get]
func ListRecentAPI(c *fiber.Ctx) error {
	since := c.Query("since")
	limit := min(c.QueryInt("limit", 50), 100)
	if limit < 1 {
		limit = 50
	}

	query := reqDB(c).
		Preload("User").
		Preload("Organization").
		Preload("Tags").
		Preload("Versions", func(db *gorm.DB) *gorm.DB {
			// Note: Don't use Limit(1) here - GORM applies it globally, not per-resource
			return db.Order("created_at DESC")
		}).
		Order("updated_at DESC").
		Limit(limit)

	if since != "" {
		sinceTime, err := time.Parse(time.RFC3339, since)
		if err == nil {
			query = query.Where("updated_at > ?", sinceTime)
		}
	}

	var resources []models.NomadResource
	if err := query.Find(&resources).Error; err != nil {
		return APIError(c, fiber.StatusInternalServerError, codeInternal, "internal error")
	}

	results := make([]RecentResource, len(resources))
	for i, r := range resources {
		namespace := getResourceNamespace(r)

		var latestVersion string
		if len(r.Versions) > 0 {
			latestVersion = r.Versions[0].Version
		}

		tags := make([]string, len(r.Tags))
		for j, t := range r.Tags {
			tags[j] = t.Name
		}

		results[i] = RecentResource{
			ID:            r.ID,
			Name:          r.Name,
			Namespace:     namespace,
			Type:          string(r.Type),
			Description:   r.Description,
			LatestVersion: latestVersion,
			Tags:          tags,
			UpdatedAt:     r.UpdatedAt,
			URL:           fmt.Sprintf("https://%s/%s/%s", c.Hostname(), namespace, r.Name),
		}
	}

	return c.JSON(fiber.Map{"resources": results})
}
