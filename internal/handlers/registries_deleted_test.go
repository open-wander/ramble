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

func registryNames(t *testing.T, app *fiber.App, path string) []string {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", path, nil), -1)
	require.NoError(t, err)
	require.Equal(t, 200, resp.StatusCode)
	var out map[string][]string
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out["registries"]
}

// Soft-deleted resources, organisations and users must not be listed as
// registries, and a deleted org must not fall back to its creator's name.
func TestRegistriesAPI_SkipSoftDeleted(t *testing.T) {
	defer cleanupTestData(t)
	defer database.DB.Exec("DELETE FROM organizations WHERE name LIKE 'regdel-%'")

	mkPack := func(name string, userID uint, orgID *uint) models.NomadResource {
		r := models.NomadResource{Name: name, Type: models.ResourceTypePack, UserID: userID, OrganizationID: orgID}
		require.NoError(t, database.DB.Create(&r).Error)
		return r
	}

	// Case 1: deleted resource of a live user.
	delRes := createTestUser(t, "regdel-res")
	r := mkPack("regdel-pack1", delRes.ID, nil)
	require.NoError(t, database.DB.Delete(&r).Error)

	// Case 2: deleted org; the creator is alive and must not be exposed.
	creator := createTestUser(t, "regdel-creator")
	deadOrg := models.Organization{Name: "regdel-deadorg"}
	require.NoError(t, database.DB.Create(&deadOrg).Error)
	mkPack("regdel-pack2", creator.ID, &deadOrg.ID)
	require.NoError(t, database.DB.Delete(&deadOrg).Error)

	// Case 3: live org whose creator was deleted.
	gone := createTestUser(t, "regdel-gone")
	liveOrg := models.Organization{Name: "regdel-liveorg"}
	require.NoError(t, database.DB.Create(&liveOrg).Error)
	mkPack("regdel-pack3", gone.ID, &liveOrg.ID)
	require.NoError(t, database.DB.Delete(&gone).Error)

	// Case 4: user deleted by an admin (resources remain).
	deadUser := createTestUser(t, "regdel-deaduser")
	mkPack("regdel-pack4", deadUser.ID, nil)
	require.NoError(t, database.DB.Delete(&deadUser).Error)

	// Control: everything alive.
	alive := createTestUser(t, "regdel-alive")
	mkPack("regdel-pack5", alive.ID, nil)

	app := fiber.New()
	app.Get("/v1/registries", ListUserRegistriesAPI)
	app.Get("/v1/registries/search", SearchRegistriesAPI)

	for _, path := range []string{"/v1/registries", "/v1/registries/search?q=regdel"} {
		t.Run(path, func(t *testing.T) {
			names := registryNames(t, app, path)
			assert.Contains(t, names, alive.Username)
			assert.Contains(t, names, "regdel-liveorg", "live org stays listed when its creator was deleted")
			assert.NotContains(t, names, delRes.Username, "deleted resource")
			assert.NotContains(t, names, "regdel-deadorg", "deleted org")
			assert.NotContains(t, names, creator.Username, "deleted org must not fall back to the creator")
			assert.NotContains(t, names, gone.Username)
			assert.NotContains(t, names, deadUser.Username, "deleted user")
		})
	}
}
