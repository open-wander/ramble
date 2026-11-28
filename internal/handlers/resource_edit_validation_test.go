package handlers

import (
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/database"
	"rmbl/internal/models"
)

func postEditBody(t *testing.T, app *fiber.App, res models.NomadResource, form url.Values) (int, string) {
	t.Helper()
	req := httptest.NewRequest("POST", fmt.Sprintf("/resource/%d/edit", res.ID), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req, -1)
	require.NoError(t, err)
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestEditResource_RejectsInvalidNameAndType(t *testing.T) {
	defer cleanupAuthzTestData(t)
	user := createTestUser(t, "editvalid1")
	res := orgResource(t, "editvalid-res", user.ID, nil)
	app := editApp(user)

	tests := []struct{ name, field, value string }{
		{"name with slash", "name", "bad/name"},
		{"name with space", "name", "bad name"},
		{"empty name", "name", ""},
		{"unknown type", "type", "widget"},
		{"empty type", "type", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			form := editForm(res)
			form.Set(tt.field, tt.value)
			status, _ := postEditBody(t, app, res, form)
			assert.Equal(t, 400, status)
			var got models.NomadResource
			require.NoError(t, database.DB.First(&got, res.ID).Error)
			assert.Equal(t, res.Name, got.Name)
			assert.Equal(t, res.Type, got.Type)
		})
	}
}

func TestEditResource_CollisionIgnoresCase(t *testing.T) {
	defer cleanupAuthzTestData(t)
	user := createTestUser(t, "editcase1")
	org := setupAuthzTestOrg(t, "authzorgeditcase")
	addMember(t, user.ID, org.ID, "member")
	orgResource(t, "existing-name", user.ID, nil)
	res := orgResource(t, "other-name", user.ID, nil)
	orgResource(t, "ORG-NAME", user.ID, &org.ID)
	app := editApp(user)

	t.Run("same namespace, different case", func(t *testing.T) {
		form := editForm(res)
		form.Set("name", "Existing-Name")
		status, body := postEditBody(t, app, res, form)
		assert.Equal(t, 400, status)
		assert.True(t, strings.Contains(body, "already exists"), "body %q", body)
		var got models.NomadResource
		require.NoError(t, database.DB.First(&got, res.ID).Error)
		assert.Equal(t, "other-name", got.Name)
	})

	t.Run("moving into a namespace holding the name in another case", func(t *testing.T) {
		form := editForm(res)
		form.Set("name", "org-name")
		form.Set("owner", fmt.Sprintf("org:%d", org.ID))
		status, body := postEditBody(t, app, res, form)
		assert.Equal(t, 400, status)
		assert.True(t, strings.Contains(body, "already exists"), "body %q", body)
		var got models.NomadResource
		require.NoError(t, database.DB.First(&got, res.ID).Error)
		assert.Nil(t, got.OrganizationID)
	})

	t.Run("changing only the case of its own name is fine", func(t *testing.T) {
		form := editForm(res)
		form.Set("name", "Other-Name")
		status, _ := postEditBody(t, app, res, form)
		assert.Equal(t, 200, status)
	})
}

func TestEditResource_RenameOntoSoftDeletedName(t *testing.T) {
	defer cleanupAuthzTestData(t)
	user := createTestUser(t, "editsoft1")
	old := orgResource(t, "soft-held", user.ID, nil)
	require.NoError(t, database.DB.Delete(&old).Error)
	res := orgResource(t, "soft-mover", user.ID, nil)

	form := editForm(res)
	form.Set("name", "soft-held")
	status, body := postEditBody(t, editApp(user), res, form)
	assert.Equal(t, 200, status, body)
	var got models.NomadResource
	require.NoError(t, database.DB.First(&got, res.ID).Error)
	assert.Equal(t, "soft-held", got.Name)
}

func TestEditResource_CancelLinkUsesNamespace(t *testing.T) {
	defer cleanupAuthzTestData(t)
	creator := createTestUser(t, "editcancel1")
	member := createTestUser(t, "editcancel2")
	org := setupAuthzTestOrg(t, "authzorgcancel")
	addMember(t, creator.ID, org.ID, "owner")
	addMember(t, member.ID, org.ID, "member")
	orgRes := orgResource(t, "cancel-org-res", creator.ID, &org.ID)
	personal := orgResource(t, "cancel-personal-res", member.ID, nil)
	app := editApp(member)

	get := func(path string) string {
		resp, err := app.Test(httptest.NewRequest("GET", path, nil), -1)
		require.NoError(t, err)
		require.Equal(t, 200, resp.StatusCode)
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}

	// The org is addressed in another case: the link uses the stored name.
	body := get("/" + strings.ToUpper(org.Name) + "/" + orgRes.Name + "/edit")
	want := `<a href="/` + org.Name + `/` + orgRes.Name + `"`
	assert.True(t, strings.Contains(body, want), "missing %s", want)
	assert.False(t, strings.Contains(body, `<a href="/`+creator.Username+`/`+orgRes.Name+`"`), "link uses the creator")

	body = get("/" + member.Username + "/" + personal.Name + "/edit")
	want = `<a href="/` + member.Username + `/` + personal.Name + `"`
	assert.True(t, strings.Contains(body, want), "missing %s", want)
}
