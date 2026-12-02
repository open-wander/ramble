package handlers

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/database"
	"rmbl/internal/models"
)

func adminOrgApp(t *testing.T, admin models.User) *fiber.App {
	t.Helper()
	app := setupTestApp()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("UserID", admin.ID)
		c.Locals("User", admin)
		return c.Next()
	})
	app.Get("/admin/organizations", RequireAdmin, GetAdminOrganizations)
	app.Get("/admin/organizations/:id<int>/edit", RequireAdmin, GetEditOrganization)
	app.Delete("/admin/organizations/:id<int>/members/:member_id<int>", RequireAdmin, PostAdminRemoveMember)
	app.Post("/admin/organizations/:id<int>/members/:member_id<int>/role", RequireAdmin, PostAdminChangeMemberRole)
	app.Delete("/admin/users/:id<int>/memberships/:org_id<int>", RequireAdmin, DeleteAdminUserMembership)
	return app
}

func adminDo(t *testing.T, app *fiber.App, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req, -1)
	require.NoError(t, err)
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(b)
}

func membershipID(t *testing.T, orgID, userID uint) uint {
	t.Helper()
	var m models.Membership
	require.NoError(t, database.DB.Unscoped().Where("user_id = ? AND organization_id = ?", userID, orgID).First(&m).Error)
	return m.ID
}

func memberPath(org models.Organization, id uint) string {
	return "/admin/organizations/" + toString(org.ID) + "/members/" + toString(id)
}

func TestAdminOrgPages_SoftDeletedMemberRenders(t *testing.T) {
	defer cleanupOrgTestData(t)
	admin := createAdminUser(t, "adminpgadmin")
	owner := createTestUser(t, "adminpgowner")
	gone := createTestUser(t, "adminpggone")
	org := orgWithOwner(t, "testadminpages", owner)
	addMember(t, gone.ID, org.ID, "member")
	require.NoError(t, database.DB.Delete(&gone).Error)
	app := adminOrgApp(t, admin)
	goneMID := membershipID(t, org.ID, gone.ID)

	status, body := getPage(t, app, "/admin/organizations")
	require.Equal(t, 200, status)
	assert.Contains(t, body, org.Name)

	status, body = getPage(t, app, "/admin/organizations/"+toString(org.ID)+"/edit")
	require.Equal(t, 200, status)
	assert.Contains(t, body, "Deleted account")
	assert.NotContains(t, body, gone.Username)
	assert.Contains(t, body, owner.Username)
	assert.Contains(t, body, memberPath(org, goneMID)+"\"", "remove control stays")
	assert.Contains(t, body, memberPath(org, goneMID)+"/role", "role control stays")
	assert.NotContains(t, body, `href="/"`)

	status, body = adminDo(t, app, "POST", memberPath(org, goneMID)+"/role", "role=owner")
	require.Equal(t, 200, status, body)
	assert.Contains(t, body, "Deleted account")
	assert.NotContains(t, body, gone.Username)
	assert.Equal(t, "owner", roleOfMembership(t, goneMID))
}

func roleOfMembership(t *testing.T, id uint) string {
	t.Helper()
	var m models.Membership
	require.NoError(t, database.DB.First(&m, id).Error)
	return m.Role
}

func TestAdminRemoveMember(t *testing.T) {
	defer cleanupOrgTestData(t)
	admin := createAdminUser(t, "adminremadmin")
	owner := createTestUser(t, "adminremowner")
	ghost := createTestUser(t, "adminremghost")
	member := createTestUser(t, "adminremmember")
	org := orgWithOwner(t, "testadminrem", owner)
	other := orgWithOwner(t, "testadminrem2", createTestUser(t, "adminremowner2"))
	addMember(t, ghost.ID, org.ID, "owner")
	addMember(t, member.ID, org.ID, "member")
	require.NoError(t, database.DB.Delete(&ghost).Error)
	app := adminOrgApp(t, admin)
	ownerMID := membershipID(t, org.ID, owner.ID)

	// The only live owner stays, even though a deleted owner also exists.
	status, body := adminDo(t, app, "DELETE", memberPath(org, ownerMID), "")
	assert.Equal(t, 400, status, body)
	assert.True(t, liveMembership(t, org.ID, owner.ID))
	assert.Empty(t, auditRows(t, "admin.remove_member", org.ID))

	// A membership of another organisation is refused.
	status, _ = adminDo(t, app, "DELETE", memberPath(org, membershipID(t, other.ID, mustOwnerOf(t, other.ID))), "")
	assert.Equal(t, 400, status)
	status, _ = adminDo(t, app, "DELETE", memberPath(org, 999999), "")
	assert.Equal(t, 404, status)

	status, body = adminDo(t, app, "DELETE", memberPath(org, membershipID(t, org.ID, member.ID)), "")
	assert.Equal(t, 200, status, body)
	assert.False(t, liveMembership(t, org.ID, member.ID))
	assert.Len(t, auditRows(t, "admin.remove_member", org.ID), 1)

	// Removing the deleted owner is fine while a live owner remains.
	status, _ = adminDo(t, app, "DELETE", memberPath(org, membershipID(t, org.ID, ghost.ID)), "")
	assert.Equal(t, 200, status)

	// An already removed membership is not found and is not audited again.
	status, _ = adminDo(t, app, "DELETE", memberPath(org, membershipID(t, org.ID, member.ID)), "")
	assert.Equal(t, 404, status)
	assert.Len(t, auditRows(t, "admin.remove_member", org.ID), 2)
}

func mustOwnerOf(t *testing.T, orgID uint) uint {
	t.Helper()
	var m models.Membership
	require.NoError(t, database.DB.Where("organization_id = ?", orgID).First(&m).Error)
	return m.UserID
}

func TestAdminChangeMemberRole_LastOwnerKept(t *testing.T) {
	defer cleanupOrgTestData(t)
	admin := createAdminUser(t, "adminroleadmin")
	owner := createTestUser(t, "adminroleowner")
	ghost := createTestUser(t, "adminroleghost")
	org := orgWithOwner(t, "testadminrole", owner)
	addMember(t, ghost.ID, org.ID, "owner")
	require.NoError(t, database.DB.Delete(&ghost).Error)
	app := adminOrgApp(t, admin)
	path := memberPath(org, membershipID(t, org.ID, owner.ID)) + "/role"

	status, body := adminDo(t, app, "POST", path, "role=member")
	assert.Equal(t, 400, status, body)
	assert.Equal(t, "owner", roleOfMembership(t, membershipID(t, org.ID, owner.ID)))
	assert.Empty(t, auditRows(t, "admin.change_member_role", org.ID))

	status, _ = adminDo(t, app, "POST", path, "role=admin")
	assert.Equal(t, 400, status)

	status, body = adminDo(t, app, "POST", path, "role=owner")
	assert.Equal(t, 200, status, body)
	assert.Len(t, auditRows(t, "admin.change_member_role", org.ID), 1)
}

func TestDeleteAdminUserMembership_LastOwnerKept(t *testing.T) {
	defer cleanupOrgTestData(t)
	admin := createAdminUser(t, "adminumadmin")
	owner := createTestUser(t, "adminumowner")
	member := createTestUser(t, "adminummember")
	org := orgWithOwner(t, "testadminum", owner)
	addMember(t, member.ID, org.ID, "member")
	app := adminOrgApp(t, admin)

	status, body := adminDo(t, app, "DELETE", "/admin/users/"+toString(owner.ID)+"/memberships/"+toString(org.ID), "")
	assert.Equal(t, 400, status, body)
	assert.True(t, liveMembership(t, org.ID, owner.ID))
	assert.Empty(t, auditRows(t, "admin.remove_user_membership", owner.ID))

	status, _ = adminDo(t, app, "DELETE", "/admin/users/"+toString(member.ID)+"/memberships/"+toString(org.ID), "")
	assert.Equal(t, 200, status)
	assert.False(t, liveMembership(t, org.ID, member.ID))
	assert.Len(t, auditRows(t, "admin.remove_user_membership", member.ID), 1)
}

// A refused admin change keeps the member row and shows the reason in the
// organisation modal's members error line.
func TestAdminMembershipError_ShownInModal(t *testing.T) {
	defer cleanupOrgTestData(t)
	admin := createAdminUser(t, "adminerradmin")
	owner := createTestUser(t, "adminerrowner")
	org := orgWithOwner(t, "testadminerr", owner)
	app := adminOrgApp(t, admin)
	target := "#admin-members-error-" + toString(org.ID)

	for _, tc := range []struct{ method, path, body string }{
		{"DELETE", memberPath(org, membershipID(t, org.ID, owner.ID)), ""},
		{"POST", memberPath(org, membershipID(t, org.ID, owner.ID)) + "/role", "role=member"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := app.Test(req, -1)
		require.NoError(t, err)
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.Equal(t, 400, resp.StatusCode)
		assert.Equal(t, "An organization needs at least one owner", string(b))
		assert.Equal(t, target, resp.Header.Get("HX-Retarget"), tc.path)
		assert.Equal(t, "innerHTML", resp.Header.Get("HX-Reswap"), tc.path)
	}

	// The user-edit modal has no such line: nothing is swapped there.
	req := httptest.NewRequest("DELETE", "/admin/users/"+toString(owner.ID)+"/memberships/"+toString(org.ID), nil)
	resp, err := app.Test(req, -1)
	require.NoError(t, err)
	assert.Equal(t, 400, resp.StatusCode)
	assert.Equal(t, "none", resp.Header.Get("HX-Reswap"))
	assert.Empty(t, resp.Header.Get("HX-Retarget"))

	// The modal renders the line the message is sent to.
	status, body := adminDo(t, app, "GET", "/admin/organizations/"+toString(org.ID)+"/edit", "")
	assert.Equal(t, 200, status)
	assert.Contains(t, body, `id="admin-members-error-`+toString(org.ID)+`"`)
}
