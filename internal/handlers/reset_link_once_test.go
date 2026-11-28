package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/database"
	"rmbl/internal/models"
	"rmbl/internal/services/apitoken"
)

func resetLinkUser(t *testing.T, name, token string) models.User {
	t.Helper()
	sum := sha256.Sum256([]byte(token))
	u := models.User{
		Username: name, Email: name + "@test.com", EmailVerified: true,
		ResetToken:        hex.EncodeToString(sum[:]),
		ResetTokenExpires: time.Now().Add(time.Hour),
	}
	require.NoError(t, database.DB.Create(&u).Error)
	return u
}

func postReset(app *fiber.App, token, password string) (int, error) {
	req := httptest.NewRequest("POST", "/reset-password", strings.NewReader("token="+token+"&password="+password))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req, -1)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

// The link is marked used by one conditional UPDATE, so a second reset with
// the same link fails and the used marker survives the password write.
func TestPostResetPassword_LinkUsedOnce(t *testing.T) {
	defer cleanupTestData(t)
	u := resetLinkUser(t, "resetonce1", "once-token-1")
	app := setupTestApp()
	app.Post("/reset-password", PostResetPassword)

	status, err := postReset(app, "once-token-1", "FirstPassword123!")
	require.NoError(t, err)
	assert.Equal(t, 200, status)

	var got models.User
	require.NoError(t, database.DB.First(&got, u.ID).Error)
	assert.NotNil(t, got.ResetTokenUsedAt, "reset_token_used_at must be set after a successful reset")
	hash := got.PasswordHash

	status, err = postReset(app, "once-token-1", "SecondPassword123!")
	require.NoError(t, err)
	assert.Equal(t, 400, status)
	require.NoError(t, database.DB.First(&got, u.ID).Error)
	assert.Equal(t, hash, got.PasswordHash, "a used link must not change the password again")
}

// Two concurrent resets with one link: exactly one wins and the password and
// token revocation happen once.
func TestPostResetPassword_ConcurrentOneWinner(t *testing.T) {
	defer cleanupTestData(t)
	apitoken.Init(database.DB)
	u := resetLinkUser(t, "resetrace1", "race-token-1")
	app := setupTestApp()
	app.Post("/reset-password", PostResetPassword)

	const n = 6
	statuses := make([]int, n)
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			statuses[i], errs[i] = postReset(app, "race-token-1", "RacePassword12"+string(rune('a'+i))+"!")
		})
	}
	close(start)
	wg.Wait()

	ok, bad := 0, 0
	for i := range n {
		require.NoError(t, errs[i])
		switch statuses[i] {
		case 200:
			ok++
		case 400:
			bad++
		}
	}
	assert.Equal(t, 1, ok, "exactly one reset may succeed: %v", statuses)
	assert.Equal(t, n-1, bad, "the others answer as an invalid link: %v", statuses)

	var got models.User
	require.NoError(t, database.DB.First(&got, u.ID).Error)
	assert.NotNil(t, got.ResetTokenUsedAt)
}
