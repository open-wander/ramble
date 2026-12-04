package handlers

import (
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"rmbl/internal/models"
	"rmbl/internal/services/logger"
	orgsvc "rmbl/internal/services/org"
	"rmbl/internal/services/privacy"

	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
)

// RequireAdmin middleware ensures the user is an admin
func RequireAdmin(c *fiber.Ctx) error {
	userLoc := c.Locals("User")
	if userLoc == nil {
		return c.Redirect("/login")
	}
	user := userLoc.(models.User)
	if !user.IsAdmin {
		SetFlash(c, "error", "Access denied: Administrator privileges required.")
		return c.Redirect("/")
	}
	return c.Next()
}

func GetAdminDashboard(c *fiber.Ctx) error {
	var userCount int64
	var orgCount int64
	var resourceCount int64
	var starCount int64

	reqDB(c).Model(&models.User{}).Count(&userCount)
	reqDB(c).Model(&models.Organization{}).Count(&orgCount)
	reqDB(c).Model(&models.NomadResource{}).Count(&resourceCount)
	reqDB(c).Table("user_stars").Count(&starCount)

	var latestUsers []models.User
	reqDB(c).Order("created_at desc").Limit(5).Find(&latestUsers)

	var latestResources []models.NomadResource
	reqDB(c).Preload("User").Preload("Tags").Order("created_at desc").Limit(5).Find(&latestResources)

	return c.Render("admin/dashboard", MergeContext(BaseContext(c), fiber.Map{
		"UserCount":       userCount,
		"OrgCount":        orgCount,
		"ResourceCount":   resourceCount,
		"StarCount":       starCount,
		"LatestUsers":     latestUsers,
		"LatestResources": latestResources,
		"Page":            "admin",
	}), "layouts/main")
}

func GetAdminUsers(c *fiber.Ctx) error {
	var users []models.User
	reqDB(c).Order("id asc").Find(&users)

	return c.Render("admin/users", MergeContext(BaseContext(c), fiber.Map{
		"Users": users,
		"Page":  "admin_users",
	}), "layouts/main")
}

func GetAdminResources(c *fiber.Ctx) error {
	var resources []models.NomadResource
	reqDB(c).Preload("User").Preload("Tags").Order("id asc").Find(&resources)

	return c.Render("admin/resources", MergeContext(BaseContext(c), fiber.Map{
		"Resources": resources,
		"Page":      "admin_resources",
	}), "layouts/main")
}

// PostToggleAdmin toggles a user's admin status
func PostToggleAdmin(c *fiber.Ctx) error {
	userID, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("User not found")
	}

	var user models.User
	if err := reqDB(c).First(&user, userID).Error; err != nil {
		return c.Status(404).SendString("User not found")
	}

	// Prevent admin from removing their own admin status
	currentUser := c.Locals("User").(models.User)
	if currentUser.ID == user.ID {
		return c.Status(400).SendString("Cannot modify your own admin status")
	}

	// Toggle admin status
	user.IsAdmin = !user.IsAdmin
	reqDB(c).Save(&user)

	AuditLog(c, "admin.toggle_admin", "user", user.ID, user.Username, map[string]any{
		"new_status": user.IsAdmin,
	})

	// Return updated user row HTML
	return c.Render("partials/admin_user_row", fiber.Map{
		"User":      user,
		"CSRFToken": c.Locals("CSRFToken"),
	})
}

// DeleteUser deletes a user account
func DeleteUser(c *fiber.Ctx) error {
	userID, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("User not found")
	}

	var user models.User
	if err := reqDB(c).First(&user, userID).Error; err != nil {
		return c.Status(404).SendString("User not found")
	}

	// Prevent admin from deleting themselves
	currentUser := c.Locals("User").(models.User)
	if currentUser.ID == user.ID {
		return c.Status(400).SendString("Cannot delete your own account")
	}

	// Soft-delete keeps the username reserved; erasure drops the personal data
	// in the same transaction so a failure leaves the user untouched.
	err := reqDB(c).Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&user).Error; err != nil {
			return err
		}
		return privacy.EraseUser(tx, user.ID)
	})
	if err != nil {
		logger.FromContext(c.UserContext()).LogAttrs(c.UserContext(), slog.LevelError, "admin.delete_user_failed", logger.Err(err))
		return c.Status(500).SendString("Failed to delete user")
	}

	AuditLog(c, "admin.delete_user", "user", user.ID, user.Username, nil)

	// Return empty response (HTMX will swap with empty content, removing the row)
	return c.SendString("")
}

// GetEditUser returns the edit modal for a user
func GetEditUser(c *fiber.Ctx) error {
	userID, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("User not found")
	}

	var user models.User
	if err := reqDB(c).Preload("Memberships.Organization").First(&user, userID).Error; err != nil {
		return c.Status(404).SendString("User not found")
	}

	return c.Render("partials/admin_user_edit_modal", fiber.Map{
		"User":      user,
		"CSRFToken": c.Locals("CSRFToken"),
	})
}

// PostEditUser saves user edits
func PostEditUser(c *fiber.Ctx) error {
	userID, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("User not found")
	}

	var user models.User
	if err := reqDB(c).First(&user, userID).Error; err != nil {
		return c.Status(404).SendString("User not found")
	}

	type EditInput struct {
		Username      string `form:"username"`
		Name          string `form:"name"`
		Email         string `form:"email"`
		EmailVerified string `form:"email_verified"`
	}
	var input EditInput
	if err := c.BodyParser(&input); err != nil {
		return c.Status(400).SendString("Invalid input")
	}

	// A stored name that is already reserved stays editable; only a change
	// to a reserved name is rejected.
	if !strings.EqualFold(input.Username, user.Username) && IsReservedName(input.Username) {
		return c.Status(400).SendString("This name is reserved")
	}

	// Gate on an exact change so edits to other fields keep working for
	// legacy case-variant duplicates.
	if input.Username != user.Username {
		taken, err := nameTaken(reqDB(c), input.Username, user.ID, 0)
		if err != nil {
			return c.Status(500).SendString("Failed to check username")
		}
		if taken {
			return c.Status(400).SendString("This name is already taken")
		}
	}

	// Update user fields
	user.Username = input.Username
	user.Name = input.Name
	user.Email = input.Email
	user.EmailVerified = input.EmailVerified == "on"

	if err := reqDB(c).Save(&user).Error; err != nil {
		return c.Status(500).SendString("Failed to update user")
	}

	AuditLog(c, "admin.edit_user", "user", user.ID, user.Username, nil)

	// Return updated user row
	return c.Render("partials/admin_user_row", fiber.Map{
		"User":      user,
		"CSRFToken": c.Locals("CSRFToken"),
	})
}

// GetAdminOrganizations lists all organizations
func GetAdminOrganizations(c *fiber.Ctx) error {
	var orgs []models.Organization
	reqDB(c).Preload("Memberships.User").Preload("Resources").Order("id asc").Find(&orgs)

	return c.Render("admin/organizations", MergeContext(BaseContext(c), fiber.Map{
		"Organizations": orgs,
		"Page":          "admin_orgs",
	}), "layouts/main")
}

// GetEditOrganization returns the edit modal for an organization
func GetEditOrganization(c *fiber.Ctx) error {
	orgID, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("Organization not found")
	}

	var org models.Organization
	if err := reqDB(c).Preload("Memberships.User").Preload("Resources").First(&org, orgID).Error; err != nil {
		return c.Status(404).SendString("Organization not found")
	}

	return c.Render("partials/admin_org_edit_modal", fiber.Map{
		"Org":       org,
		"CSRFToken": c.Locals("CSRFToken"),
	})
}

// PostEditOrganization saves organization edits
func PostEditOrganization(c *fiber.Ctx) error {
	orgID, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("Organization not found")
	}

	var org models.Organization
	if err := reqDB(c).Preload("Memberships").Preload("Resources").First(&org, orgID).Error; err != nil {
		return c.Status(404).SendString("Organization not found")
	}

	type OrgEditInput struct {
		Name        string `form:"name"`
		Description string `form:"description"`
	}
	var input OrgEditInput
	if err := c.BodyParser(&input); err != nil {
		return c.Status(400).SendString("Invalid input")
	}

	if !strings.EqualFold(input.Name, org.Name) && IsReservedName(input.Name) {
		return c.Status(400).SendString("This name is reserved")
	}

	if input.Name != org.Name {
		taken, err := nameTaken(reqDB(c), input.Name, 0, org.ID)
		if err != nil {
			return c.Status(500).SendString("Failed to check organization name")
		}
		if taken {
			return c.Status(400).SendString("This name is already taken")
		}
	}

	// Update organization fields
	org.Name = input.Name
	org.Description = input.Description

	if err := reqDB(c).Save(&org).Error; err != nil {
		return c.Status(500).SendString("Failed to update organization")
	}

	AuditLog(c, "admin.edit_org", "organization", org.ID, org.Name, nil)

	// Return updated org row
	return c.Render("partials/admin_org_row", fiber.Map{
		"Org":       org,
		"CSRFToken": c.Locals("CSRFToken"),
	})
}

// DeleteOrganization deletes an organization and all its resources
func DeleteOrganization(c *fiber.Ctx) error {
	orgID, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("Organization not found")
	}

	var org models.Organization
	if err := reqDB(c).First(&org, orgID).Error; err != nil {
		return c.Status(404).SendString("Organization not found")
	}

	AuditLog(c, "admin.delete_org", "organization", org.ID, org.Name, nil)

	// Delete organization (cascade deletes resources and memberships)
	reqDB(c).Delete(&org)

	// Return empty response (HTMX will swap with empty content, removing the row)
	return c.SendString("")
}

// GetAdminSettings shows the site settings page
func GetAdminSettings(c *fiber.Ctx) error {
	var settings []models.SiteSetting
	reqDB(c).Find(&settings)

	settingsMap := make(map[string]string)
	for _, s := range settings {
		settingsMap[s.Key] = s.Value
	}

	return c.Render("admin/settings", MergeContext(BaseContext(c), fiber.Map{
		"Settings": settingsMap,
		"Page":     "admin_settings",
	}), "layouts/main")
}

// PostAdminSettings saves site settings
func PostAdminSettings(c *fiber.Ctx) error {
	type SettingsInput struct {
		GitHubRequestsRepo string `form:"github_requests_repo"`
		GitHubReleasesURL  string `form:"github_releases_url"`
	}
	var input SettingsInput
	if err := c.BodyParser(&input); err != nil {
		return c.Status(400).SendString("Invalid input")
	}

	// Note: GITHUB_REQUESTS_TOKEN is configured via environment variable, not here
	settings := map[string]string{
		"github_requests_repo": input.GitHubRequestsRepo,
		"github_releases_url":  input.GitHubReleasesURL,
	}

	for key, value := range settings {
		reqDB(c).Where(models.SiteSetting{Key: key}).
			Assign(models.SiteSetting{Value: value}).
			FirstOrCreate(&models.SiteSetting{})
	}

	AuditLog(c, "admin.update_settings", "settings", 0, "", nil)

	SetFlash(c, "success", "Settings updated successfully!")
	c.Set("HX-Redirect", "/admin/settings")
	return c.SendStatus(200)
}

// GetAdminRequests lists all pack/job requests for admin management
func GetAdminRequests(c *fiber.Ctx) error {
	var requests []models.PackRequest
	reqDB(c).Preload("User").Order("created_at desc").Find(&requests)

	return c.Render("admin/requests", MergeContext(BaseContext(c), fiber.Map{
		"Requests": requests,
		"Page":     "admin_requests",
	}), "layouts/main")
}

// PostUpdateRequestStatus updates a request's status
func PostUpdateRequestStatus(c *fiber.Ctx) error {
	id, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("Request not found")
	}
	status := c.FormValue("status")

	// Validate status value
	validStatuses := map[string]bool{
		string(models.RequestStatusOpen):       true,
		string(models.RequestStatusInProgress): true,
		string(models.RequestStatusCompleted):  true,
		string(models.RequestStatusClosed):     true,
	}
	if !validStatuses[status] {
		return c.Status(400).SendString("Invalid status value")
	}

	var request models.PackRequest
	if err := reqDB(c).Preload("User").First(&request, id).Error; err != nil {
		return c.Status(404).SendString("Request not found")
	}

	request.Status = models.RequestStatus(status)
	reqDB(c).Save(&request)

	// Sync status to GitHub in background
	go func(req models.PackRequest) {
		if err := SyncRequestToGitHub(req); err != nil {
			logger.Log.Error("github.sync_request_failed",
				logger.Err(err),
				slog.String("operation", "github_sync"),
				slog.Uint64("pack_request_id", uint64(req.ID)))
		}
	}(request)

	AuditLog(c, "admin.update_request_status", "request", request.ID, request.Title, map[string]any{
		"new_status": status,
	})

	return c.Render("partials/admin_request_row", fiber.Map{
		"Request":   request,
		"CSRFToken": c.Locals("CSRFToken"),
	})
}

// DeleteRequest deletes a pack/job request (admin only)
func DeleteRequest(c *fiber.Ctx) error {
	id, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("Request not found")
	}

	var request models.PackRequest
	if err := reqDB(c).First(&request, id).Error; err != nil {
		return c.Status(404).SendString("Request not found")
	}

	AuditLog(c, "admin.delete_request", "request", request.ID, request.Title, nil)

	reqDB(c).Delete(&request)

	return c.SendString("")
}

// GetAdminAudit shows the audit log viewer
func GetAdminAudit(c *fiber.Ctx) error {
	page, _ := strconv.Atoi(c.Query("page", "1"))
	if page < 1 {
		page = 1
	}
	actionFilter := c.Query("action", "")
	pageSize := 50

	var logs []models.AuditLog
	query := reqDB(c).Order("created_at desc").Limit(pageSize).Offset((page - 1) * pageSize)

	if actionFilter != "" {
		escapedFilter := escapeLikeString(actionFilter)
		query = query.Where("action LIKE ? ESCAPE '\\'", escapedFilter+"%")
	}

	query.Find(&logs)

	// Check if there are more pages
	var totalCount int64
	countQuery := reqDB(c).Model(&models.AuditLog{})
	if actionFilter != "" {
		escapedFilter := escapeLikeString(actionFilter)
		countQuery = countQuery.Where("action LIKE ? ESCAPE '\\'", escapedFilter+"%")
	}
	countQuery.Count(&totalCount)

	hasNextPage := int64(page*pageSize) < totalCount
	hasPrevPage := page > 1

	return c.Render("admin/audit", MergeContext(BaseContext(c), fiber.Map{
		"Logs":         logs,
		"CurrentPage":  page,
		"ActionFilter": actionFilter,
		"HasNextPage":  hasNextPage,
		"HasPrevPage":  hasPrevPage,
		"Page":         "admin_audit",
	}), "layouts/main")
}

// PostAdminAddMember adds a user to an organization (admin only)
func PostAdminAddMember(c *fiber.Ctx) error {
	orgID, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("Organization not found")
	}
	username := c.FormValue("username")
	role := c.FormValue("role")

	if role != "member" && role != "owner" {
		role = "member"
	}

	var org models.Organization
	if err := reqDB(c).First(&org, orgID).Error; err != nil {
		return c.Status(404).SendString("Organization not found")
	}

	var user models.User
	if err := reqDB(c).Where("username = ?", username).First(&user).Error; err != nil {
		return c.Status(404).SendString("User not found")
	}

	// Check if already a member
	var existing models.Membership
	if err := reqDB(c).Where("user_id = ? AND organization_id = ?", user.ID, org.ID).First(&existing).Error; err == nil {
		return c.Status(400).SendString("User is already a member")
	}

	membership := models.Membership{
		UserID:         user.ID,
		OrganizationID: org.ID,
		Role:           role,
	}
	reqDB(c).Create(&membership)

	// Reload membership with user data for the response
	reqDB(c).Preload("User").First(&membership, membership.ID)

	AuditLog(c, "admin.add_member", "organization", org.ID, org.Name, map[string]any{
		"member":   username,
		"role":     role,
		"added_by": "admin",
	})

	return c.Render("partials/admin_member_row", fiber.Map{
		"Membership": membership,
		"OrgID":      org.ID,
		"CSRFToken":  c.Locals("CSRFToken"),
	})
}

// adminMembershipError answers a failed admin membership change on a row
// targeted by htmx. The row stays: in the organisation modal (orgID set) the
// message goes to the members error line, elsewhere nothing is swapped.
// roleChange picks the 500 log line.
func adminMembershipError(c *fiber.Ctx, err error, roleChange bool, orgID uint) error {
	if orgID != 0 {
		c.Set("HX-Retarget", fmt.Sprintf("#admin-members-error-%d", orgID))
		c.Set("HX-Reswap", "innerHTML")
	} else {
		c.Set("HX-Reswap", "none")
	}
	switch {
	case errors.Is(err, orgsvc.ErrLastOwner):
		return c.Status(400).SendString("An organization needs at least one owner")
	case errors.Is(err, orgsvc.ErrInvalidRole):
		return c.Status(400).SendString("Invalid role")
	case errors.Is(err, orgsvc.ErrNotFound):
		return c.Status(404).SendString("Organization not found")
	case errors.Is(err, orgsvc.ErrNotMember):
		return c.Status(404).SendString("Member not found")
	}
	log := logger.FromContext(c.UserContext())
	if roleChange {
		log.Error("org.member_role_change_failed", logger.Err(err))
	} else {
		log.Error("org.member_remove_failed", logger.Err(err))
	}
	return c.Status(500).SendString("Failed to update membership")
}

// PostAdminRemoveMember removes a member from an organization (admin only).
// The last owner cannot be removed.
func PostAdminRemoveMember(c *fiber.Ctx) error {
	orgID, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("Organization not found")
	}
	memberID, idErr := paramID(c, "member_id")
	if idErr != nil {
		return c.Status(404).SendString("Member not found")
	}

	var org models.Organization
	if err := reqDB(c).First(&org, orgID).Error; err != nil {
		return c.Status(404).SendString("Organization not found")
	}

	var membership models.Membership
	if err := reqDB(c).Preload("User").First(&membership, memberID).Error; err != nil {
		return c.Status(404).SendString("Member not found")
	}

	if membership.OrganizationID != org.ID {
		return c.Status(400).SendString("Member does not belong to this organization")
	}

	err := orgsvc.RemoveMember(reqDB(c), org.ID, membership.UserID)
	if errors.Is(err, orgsvc.ErrNotMember) {
		// Already removed: nothing to audit.
		return c.SendString("")
	}
	if err != nil {
		return adminMembershipError(c, err, false, org.ID)
	}

	AuditLog(c, "admin.remove_member", "organization", org.ID, org.Name, map[string]any{
		"member":     membership.User.Username,
		"member_id":  membership.UserID,
		"removed_by": "admin",
	})

	// Return empty string for HTMX to remove the row
	return c.SendString("")
}

// PostAdminChangeMemberRole changes a member's role in an organization (admin
// only). The last owner cannot be demoted.
func PostAdminChangeMemberRole(c *fiber.Ctx) error {
	orgID, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("Organization not found")
	}
	memberID, idErr := paramID(c, "member_id")
	if idErr != nil {
		return c.Status(404).SendString("Member not found")
	}
	newRole := c.FormValue("role")

	if newRole != "member" && newRole != "owner" {
		return c.Status(400).SendString("Invalid role")
	}

	var org models.Organization
	if err := reqDB(c).First(&org, orgID).Error; err != nil {
		return c.Status(404).SendString("Organization not found")
	}

	var existing models.Membership
	if err := reqDB(c).First(&existing, memberID).Error; err != nil {
		return c.Status(404).SendString("Member not found")
	}
	if existing.OrganizationID != org.ID {
		return c.Status(400).SendString("Member does not belong to this organization")
	}

	membership, oldRole, err := orgsvc.ChangeMemberRole(reqDB(c), org.ID, existing.ID, newRole)
	if err != nil {
		return adminMembershipError(c, err, true, org.ID)
	}

	AuditLog(c, "admin.change_member_role", "organization", org.ID, org.Name, map[string]any{
		"member":    membership.User.Username,
		"member_id": membership.UserID,
		"old_role":  oldRole,
		"new_role":  newRole,
	})

	return c.Render("partials/admin_member_row", fiber.Map{
		"Membership": membership,
		"OrgID":      org.ID,
		"CSRFToken":  c.Locals("CSRFToken"),
	})
}

// DeleteAdminUserMembership removes a user from an organization (from user
// edit modal). The last owner cannot be removed.
func DeleteAdminUserMembership(c *fiber.Ctx) error {
	userID, idErr := paramID(c, "id")
	if idErr != nil {
		return c.Status(404).SendString("User not found")
	}
	orgID, idErr := paramID(c, "org_id")
	if idErr != nil {
		return c.Status(404).SendString("Organization not found")
	}

	var user models.User
	if err := reqDB(c).First(&user, userID).Error; err != nil {
		return c.Status(404).SendString("User not found")
	}

	var org models.Organization
	if err := reqDB(c).First(&org, orgID).Error; err != nil {
		return c.Status(404).SendString("Organization not found")
	}

	err := orgsvc.RemoveMember(reqDB(c), org.ID, user.ID)
	if errors.Is(err, orgsvc.ErrNotMember) {
		return c.Status(404).SendString("Membership not found")
	}
	if err != nil {
		return adminMembershipError(c, err, false, 0)
	}

	AuditLog(c, "admin.remove_user_membership", "user", user.ID, user.Username, map[string]any{
		"organization": org.Name,
		"removed_by":   "admin",
	})

	// Return empty string for HTMX to remove the row
	return c.SendString("")
}

// ErrorRecord represents a unified error entry for the admin dashboard
type ErrorRecord struct {
	Type         string
	ResourceName string
	ResourceID   uint
	Version      string
	ErrorMessage string
	Timestamp    *time.Time
}

// GetAdminErrors shows the error dashboard with failed operations
func GetAdminErrors(c *fiber.Ctx) error {
	page, _ := strconv.Atoi(c.Query("page", "1"))
	if page < 1 {
		page = 1
	}
	operationType := c.Query("type", "")
	pageSize := 50

	var allErrors []ErrorRecord

	// Query failed downloads
	if operationType == "" || operationType == "download" {
		var versions []models.ResourceVersion
		reqDB(c).Where("fetch_status = ?", models.FetchStatusFailed).
			Order("fetch_completed_at desc").
			Find(&versions)

		// Load resources for all versions
		resourceIDs := make([]uint, 0, len(versions))
		for _, v := range versions {
			resourceIDs = append(resourceIDs, v.ResourceID)
		}

		resourceMap := make(map[uint]models.NomadResource)
		if len(resourceIDs) > 0 {
			var resources []models.NomadResource
			reqDB(c).Preload("User").Where("id IN ?", resourceIDs).Find(&resources)
			for _, r := range resources {
				resourceMap[r.ID] = r
			}
		}

		for _, v := range versions {
			resourceName := ""
			if r, ok := resourceMap[v.ResourceID]; ok && r.User.Username != "" {
				resourceName = fmt.Sprintf("%s/%s", r.User.Username, r.Name)
			}
			allErrors = append(allErrors, ErrorRecord{
				Type:         "download",
				ResourceName: resourceName,
				ResourceID:   v.ResourceID,
				Version:      v.Version,
				ErrorMessage: v.FetchError,
				Timestamp:    v.FetchCompletedAt,
			})
		}
	}

	// Query webhook errors
	if operationType == "" || operationType == "webhook" {
		var resources []models.NomadResource
		reqDB(c).Preload("User").
			Where("last_webhook_error != '' AND last_webhook_error IS NOT NULL").
			Order("last_webhook_delivery desc").
			Find(&resources)

		for _, r := range resources {
			resourceName := ""
			if r.User.Username != "" {
				resourceName = fmt.Sprintf("%s/%s", r.User.Username, r.Name)
			}
			timestamp := r.LastWebhookDelivery
			allErrors = append(allErrors, ErrorRecord{
				Type:         "webhook",
				ResourceName: resourceName,
				ResourceID:   r.ID,
				Version:      "",
				ErrorMessage: r.LastWebhookError,
				Timestamp:    &timestamp,
			})
		}
	}

	// Sort by timestamp descending (handle nil timestamps)
	sort.Slice(allErrors, func(i, j int) bool {
		if allErrors[i].Timestamp == nil && allErrors[j].Timestamp == nil {
			return false
		}
		if allErrors[i].Timestamp == nil {
			return false
		}
		if allErrors[j].Timestamp == nil {
			return true
		}
		return allErrors[i].Timestamp.After(*allErrors[j].Timestamp)
	})

	totalErrors := len(allErrors)

	// Apply pagination
	start := (page - 1) * pageSize
	end := start + pageSize
	if start > len(allErrors) {
		start = len(allErrors)
	}
	if end > len(allErrors) {
		end = len(allErrors)
	}
	paginatedErrors := allErrors[start:end]

	hasNextPage := totalErrors > page*pageSize
	hasPrevPage := page > 1

	return c.Render("admin/errors", MergeContext(BaseContext(c), fiber.Map{
		"Errors":        paginatedErrors,
		"CurrentPage":   page,
		"OperationType": operationType,
		"HasNextPage":   hasNextPage,
		"HasPrevPage":   hasPrevPage,
		"TotalErrors":   totalErrors,
		"Page":          "admin_errors",
	}), "layouts/main")
}
