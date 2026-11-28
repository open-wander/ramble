package handlers

import (
	"bytes"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/database"
	"rmbl/internal/models"
	orgsvc "rmbl/internal/services/org"
)

func liveMembership(t *testing.T, orgID, userID uint) bool {
	t.Helper()
	var n int64
	require.NoError(t, database.DB.Model(&models.Membership{}).Where("user_id = ? AND organization_id = ?", userID, orgID).Count(&n).Error)
	return n > 0
}

func orgWithOwner(t *testing.T, name string, owner models.User) models.Organization {
	t.Helper()
	org := models.Organization{Name: name}
	require.NoError(t, database.DB.Create(&org).Error)
	addMember(t, owner.ID, org.ID, "owner")
	return org
}

func lifecycleApp(t *testing.T, user models.User) *fiber.App {
	t.Helper()
	app := setupTestApp()
	app.Use(func(c *fiber.Ctx) error {
		sess, _ := Store.Get(c)
		sess.Set("user_id", user.ID)
		_ = sess.Save()
		c.Locals("UserID", user.ID)
		c.Locals("User", user)
		return c.Next()
	})
	app.Get("/orgs/:orgname/settings", RequireOrgOwner, GetOrgSettings)
	app.Post("/orgs/:orgname/leave", PostLeaveOrg)
	app.Post("/orgs/:orgname/members/:member_id<int>/remove", RequireOrgOwner, PostRemoveMember)
	app.Get("/:username", GetUserProfile)
	return app
}

// bareRemoveApp mounts PostRemoveMember without RequireOrgOwner, so the
// service's own authorisation is what answers.
func bareRemoveApp(t *testing.T, user models.User, orgID uint) *fiber.App {
	t.Helper()
	var buf bytes.Buffer
	app := orgAppAs(t, user, &buf)
	app.Post("/orgs/:orgname/members/:member_id<int>/remove", func(c *fiber.Ctx) error {
		c.Locals("OrgID", orgID)
		return PostRemoveMember(c)
	})
	return app
}

func getPage(t *testing.T, app *fiber.App, path string) (int, string) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", path, nil), -1)
	require.NoError(t, err)
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestOrgPages_SoftDeletedMemberRenders(t *testing.T) {
	defer cleanupOrgTestData(t)
	owner := createTestUser(t, "lifepageowner")
	gone := createTestUser(t, "lifepagegone")
	org := orgWithOwner(t, "testlifepages", owner)
	addMember(t, gone.ID, org.ID, "member")
	require.NoError(t, database.DB.Delete(&gone).Error)

	app := lifecycleApp(t, owner)

	status, body := getPage(t, app, "/"+org.Name)
	require.Equal(t, 200, status)
	assert.False(t, strings.Contains(body, gone.Username), "unexpected %s", gone.Username)
	assert.True(t, strings.Contains(body, owner.Username), "missing %s", owner.Username)

	status, body = getPage(t, app, "/orgs/"+org.Name+"/settings")
	require.Equal(t, 200, status)
	assert.True(t, strings.Contains(body, "Deleted account"), "missing %s", "Deleted account")
	assert.False(t, strings.Contains(body, gone.Username), "unexpected %s", gone.Username)
	assert.True(t, strings.Contains(body, "/members/"), "missing %s", "/members/")
}

func TestPostRemoveMember_SoftDeletedMember(t *testing.T) {
	defer cleanupOrgTestData(t)
	owner := createTestUser(t, "liferemowner")
	gone := createTestUser(t, "liferemgone")
	org := orgWithOwner(t, "testliferem", owner)
	addMember(t, gone.ID, org.ID, "member")
	require.NoError(t, database.DB.Delete(&gone).Error)

	app := lifecycleApp(t, owner)
	assert.Equal(t, 200, postForm(t, app, "/orgs/"+org.Name+"/members/"+toString(gone.ID)+"/remove", ""))
	assert.False(t, liveMembership(t, org.ID, gone.ID))
}

func TestPostRemoveMember_SoftDeletedLastOwnerKept(t *testing.T) {
	defer cleanupOrgTestData(t)
	owner := createTestUser(t, "liferemlastowner")
	gone := createTestUser(t, "liferemlastgone")
	org := orgWithOwner(t, "testliferemlast", owner)
	addMember(t, gone.ID, org.ID, "owner")
	require.NoError(t, database.DB.Delete(&gone).Error)

	// The live owner removing themself would leave only the deleted owner.
	app := lifecycleApp(t, owner)
	assert.Equal(t, 400, postForm(t, app, "/orgs/"+org.Name+"/members/"+toString(owner.ID)+"/remove", ""))
	assert.True(t, liveMembership(t, org.ID, owner.ID))
	// The deleted owner can go while a live owner remains.
	assert.Equal(t, 200, postForm(t, app, "/orgs/"+org.Name+"/members/"+toString(gone.ID)+"/remove", ""))
}

func TestPostRemoveMember_PlainMemberCannotRemoveOthers(t *testing.T) {
	defer cleanupOrgTestData(t)
	owner := createTestUser(t, "lifeplainowner")
	member := createTestUser(t, "lifeplainmember")
	outsider := createTestUser(t, "lifeplainout")
	org := orgWithOwner(t, "testlifeplain", owner)
	addMember(t, member.ID, org.ID, "member")

	path := "/orgs/" + org.Name + "/members/" + toString(owner.ID) + "/remove"
	assert.Equal(t, 403, postForm(t, bareRemoveApp(t, member, org.ID), path, ""))
	assert.Equal(t, 403, postForm(t, bareRemoveApp(t, outsider, org.ID), path, ""))
	assert.True(t, liveMembership(t, org.ID, owner.ID))
}

func TestPostLeaveOrg(t *testing.T) {
	defer cleanupOrgTestData(t)
	owner := createTestUser(t, "lifeleaveowner")
	member := createTestUser(t, "lifeleavemember")
	outsider := createTestUser(t, "lifeleaveout")
	org := orgWithOwner(t, "testlifeleave", owner)
	addMember(t, member.ID, org.ID, "member")
	path := "/orgs/" + org.Name + "/leave"

	t.Run("non-member", func(t *testing.T) {
		assert.Equal(t, 404, postForm(t, lifecycleApp(t, outsider), path, ""))
	})
	t.Run("last owner", func(t *testing.T) {
		assert.Equal(t, 400, postForm(t, lifecycleApp(t, owner), path, ""))
		assert.True(t, liveMembership(t, org.ID, owner.ID))
	})
	t.Run("unknown org", func(t *testing.T) {
		assert.Equal(t, 404, postForm(t, lifecycleApp(t, member), "/orgs/testlifenone/leave", ""))
	})
	t.Run("member leaves", func(t *testing.T) {
		app := lifecycleApp(t, member)
		req := httptest.NewRequest("POST", path, strings.NewReader(""))
		resp, err := app.Test(req, -1)
		require.NoError(t, err)
		assert.Equal(t, 200, resp.StatusCode)
		assert.Equal(t, "/", resp.Header.Get("HX-Redirect"))
		assert.False(t, liveMembership(t, org.ID, member.ID))
		rows := auditRows(t, "org.remove_member", org.ID)
		require.Len(t, rows, 1)
		assert.Contains(t, rows[0].Details, `"self":true`)
	})
	t.Run("owner leaves once another exists", func(t *testing.T) {
		second := createTestUser(t, "lifeleavesecond")
		addMember(t, second.ID, org.ID, "owner")
		assert.Equal(t, 200, postForm(t, lifecycleApp(t, owner), path, ""))
		assert.False(t, liveMembership(t, org.ID, owner.ID))
	})
}

func TestProfile_LeaveButtonOnlyForMembers(t *testing.T) {
	defer cleanupOrgTestData(t)
	owner := createTestUser(t, "lifebtnowner")
	outsider := createTestUser(t, "lifebtnout")
	org := orgWithOwner(t, "testlifebtn", owner)

	_, body := getPage(t, lifecycleApp(t, owner), "/"+org.Name)
	assert.True(t, strings.Contains(body, `hx-post="/orgs/`+org.Name+`/leave"`), "missing %s", `hx-post="/orgs/`+org.Name+`/leave"`)
	_, body = getPage(t, lifecycleApp(t, outsider), "/"+org.Name)
	assert.False(t, strings.Contains(body, "/leave"), "unexpected %s", "/leave")
}

func TestRemoveOrgMemberAPI_SoftDeletedAndLeave(t *testing.T) {
	f := newMemberFixture(t)
	gone := mkAPIUser(t, "ghost", true, "")
	_, err := orgsvc.AddMember(database.DB, f.org.ID, gone.Username, orgsvc.RoleMember)
	require.NoError(t, err)
	require.NoError(t, database.DB.Delete(&gone).Error)

	t.Run("deleted member is removable by an owner", func(t *testing.T) {
		status, body := sendJSON(t, f.app, "DELETE", f.ownerW, f.path(strings.ToUpper(gone.Username)), "")
		require.Equal(t, 204, status, body)
		assert.False(t, liveMembership(t, f.org.ID, gone.ID))
		status, _ = sendJSON(t, f.app, "DELETE", f.ownerW, f.path(gone.Username), "")
		assert.Equal(t, 404, status)
	})

	t.Run("username without a membership here stays 404", func(t *testing.T) {
		other := mkAPIUser(t, "elsewhere", true, "")
		otherOrg := mkOrgWithMember(t, other, "owner")
		require.NoError(t, database.DB.Delete(&other).Error)
		status, _ := sendJSON(t, f.app, "DELETE", f.ownerW, f.path(other.Username), "")
		assert.Equal(t, 404, status)
		assert.True(t, liveMembership(t, otherOrg.ID, other.ID))
	})

	t.Run("non-member cannot probe usernames", func(t *testing.T) {
		for _, name := range []string{f.member.Username, "no-such-user"} {
			status, body := sendJSON(t, f.app, "DELETE", f.outW, f.path(name), "")
			assert.Equal(t, 403, status, body)
		}
	})

	t.Run("plain member cannot probe usernames", func(t *testing.T) {
		status, body := sendJSON(t, f.app, "DELETE", f.memberW, f.path("no-such-user"), "")
		assert.Equal(t, 403, status, body)
	})

	t.Run("member leaves", func(t *testing.T) {
		status, body := sendJSON(t, f.app, "DELETE", f.memberW, f.path(f.member.Username), "")
		require.Equal(t, 204, status, body)
		assert.False(t, liveMembership(t, f.org.ID, f.member.ID))
		rows := auditRows(t, "org.remove_member", f.org.ID)
		require.NotEmpty(t, rows)
		assert.Contains(t, rows[len(rows)-1].Details, `"self":true`)
	})

	t.Run("last owner cannot leave", func(t *testing.T) {
		status, body := sendJSON(t, f.app, "DELETE", f.ownerW, f.path(f.unverified.Username), "")
		require.Equal(t, 204, status, body)
		status, body = sendJSON(t, f.app, "DELETE", f.ownerW, f.path(f.owner.Username), "")
		require.Equal(t, 409, status, body)
		assert.Equal(t, "last_owner", apiErrCode(t, body))
	})
}
