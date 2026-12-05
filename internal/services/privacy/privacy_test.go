package privacy

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"rmbl/internal/database"
	"rmbl/internal/models"
)

func TestPurgeAuditLogs(t *testing.T) {
	orig := database.DB
	t.Cleanup(func() { database.DB = orig })
	db, cleanup := database.SetupTestDB()
	t.Cleanup(cleanup)

	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	cutoff := now.AddDate(0, -12, 0)

	rows := []models.AuditLog{
		{Action: "old.a", CreatedAt: cutoff.Add(-time.Minute)},
		{Action: "old.b", CreatedAt: cutoff.AddDate(-3, 0, 0)},
		{Action: "new.inside", CreatedAt: cutoff.Add(time.Minute)},
		{Action: "new.cutoff", CreatedAt: cutoff},
		{Action: "new.recent", CreatedAt: now},
	}
	require.NoError(t, db.Create(&rows).Error)

	n, err := PurgeAuditLogs(context.Background(), db, now)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)

	var left []string
	require.NoError(t, db.Model(&models.AuditLog{}).Order("action").Pluck("action", &left).Error)
	assert.Equal(t, []string{"new.cutoff", "new.inside", "new.recent"}, left)

	n, err = PurgeAuditLogs(context.Background(), db, now)
	require.NoError(t, err)
	assert.EqualValues(t, 0, n)
}

func setupDB(t *testing.T) *gorm.DB {
	t.Helper()
	orig := database.DB
	t.Cleanup(func() { database.DB = orig })
	db, cleanup := database.SetupTestDB()
	t.Cleanup(cleanup)
	return db
}

func fullUser(t *testing.T, db *gorm.DB, username string) models.User {
	t.Helper()
	used := time.Now()
	u := models.User{
		Username: username, Email: username + "@example.com", Name: "Name " + username,
		AvatarURL: "https://example.com/a.png", PasswordHash: "hash", Provider: "github",
		ProviderID: "123" + username, AccessToken: "at", ResetToken: "rt",
		ResetTokenExpires: time.Now().Add(time.Hour), ResetTokenUsedAt: &used,
		VerificationToken: "vt", VerificationTokenExpires: time.Now().Add(time.Hour),
		EmailVerified: true,
	}
	require.NoError(t, db.Create(&u).Error)
	return u
}

func addToken(t *testing.T, db *gorm.DB, userID uint, hash string) {
	t.Helper()
	require.NoError(t, db.Create(&models.APIToken{
		UserID: userID, Name: "t", Prefix: "rmbl_x", Hash: hash, Scope: models.ScopeRead,
		ExpiresAt: time.Now().Add(time.Hour),
	}).Error)
}

func reload(t *testing.T, db *gorm.DB, id uint) models.User {
	t.Helper()
	var u models.User
	require.NoError(t, db.Unscoped().First(&u, id).Error)
	return u
}

func TestEraseUser(t *testing.T) {
	db := setupDB(t)
	a := fullUser(t, db, "erasea")
	b := fullUser(t, db, "eraseb")
	other := fullUser(t, db, "keeper")
	addToken(t, db, a.ID, "ha1")
	addToken(t, db, a.ID, "ha2")
	addToken(t, db, other.ID, "ho1")
	require.NoError(t, db.Delete(&a).Error)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return EraseUser(tx, a.ID) }))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return EraseUser(tx, b.ID) }))

	got := reload(t, db, a.ID)
	assert.Equal(t, "erasea", got.Username)
	assert.True(t, got.DeletedAt.Valid, "stays soft-deleted")
	assert.True(t, strings.HasPrefix(got.Email, "deleted-"+strconv.Itoa(int(a.ID))+"-"), got.Email)
	assert.NotContains(t, got.Email, "@")
	assert.Empty(t, got.Name)
	assert.Empty(t, got.AvatarURL)
	assert.Empty(t, got.PasswordHash)
	assert.Empty(t, got.Provider)
	assert.Empty(t, got.ProviderID)
	assert.Empty(t, got.AccessToken)
	assert.Empty(t, got.ResetToken)
	assert.Empty(t, got.VerificationToken)
	assert.False(t, got.EmailVerified)
	assert.True(t, got.ResetTokenExpires.IsZero())
	assert.True(t, got.VerificationTokenExpires.IsZero())
	assert.Nil(t, got.ResetTokenUsedAt)
	assert.WithinDuration(t, time.Now(), got.PasswordChangedAt, time.Minute)

	assert.NotEqual(t, got.Email, reload(t, db, b.ID).Email)

	var n int64
	db.Model(&models.APIToken{}).Where("user_id = ?", a.ID).Count(&n)
	assert.EqualValues(t, 0, n)
	db.Model(&models.APIToken{}).Where("user_id = ?", other.ID).Count(&n)
	assert.EqualValues(t, 1, n)
	assert.Equal(t, "keeper@example.com", reload(t, db, other.ID).Email)
}

func TestEraseUser_Missing(t *testing.T) {
	db := setupDB(t)
	err := db.Transaction(func(tx *gorm.DB) error { return EraseUser(tx, 99999) })
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestEraseDeletedUsers(t *testing.T) {
	db := setupDB(t)
	dead := fullUser(t, db, "dead")
	live := fullUser(t, db, "live")
	addToken(t, db, dead.ID, "hd1")
	require.NoError(t, db.Delete(&dead).Error)

	n, err := EraseDeletedUsers(context.Background(), db)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)

	got := reload(t, db, dead.ID)
	assert.NotContains(t, got.Email, "@")
	assert.Empty(t, got.PasswordHash)
	assert.Equal(t, "dead", got.Username)

	l := reload(t, db, live.ID)
	assert.Equal(t, "live@example.com", l.Email)
	assert.Equal(t, "hash", l.PasswordHash)

	n, err = EraseDeletedUsers(context.Background(), db)
	require.NoError(t, err)
	assert.EqualValues(t, 0, n)
}

// Email is not validated at sign-up and OAuth accounts may have none, so a
// soft-deleted row without "@" must still be erased, and a live user whose
// email looks like a placeholder must not block or fake an erasure.
func TestEraseDeletedUsers_EmailWithoutAt(t *testing.T) {
	db := setupDB(t)
	noAt := fullUser(t, db, "noat")
	empty := fullUser(t, db, "empty")
	require.NoError(t, db.Model(&noAt).Update("email", "not-an-address").Error)
	require.NoError(t, db.Model(&empty).Update("email", "").Error)
	addToken(t, db, empty.ID, "he1")
	require.NoError(t, db.Delete(&noAt).Error)
	require.NoError(t, db.Delete(&empty).Error)

	id := strconv.Itoa(int(noAt.ID))
	squat1 := fullUser(t, db, "squat1")
	squat2 := fullUser(t, db, "squat2")
	require.NoError(t, db.Model(&squat1).Update("email", "deleted-"+id).Error)
	require.NoError(t, db.Model(&squat2).Update("email", "deleted-"+id+"-").Error)

	n, err := EraseDeletedUsers(context.Background(), db)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)

	for _, u := range []models.User{noAt, empty} {
		got := reload(t, db, u.ID)
		assert.Empty(t, got.PasswordHash, u.Username)
		assert.Empty(t, got.ProviderID, u.Username)
		assert.Empty(t, got.Name, u.Username)
	}
	var tokens int64
	db.Model(&models.APIToken{}).Where("user_id = ?", empty.ID).Count(&tokens)
	assert.EqualValues(t, 0, tokens)
	assert.Equal(t, "deleted-"+id, reload(t, db, squat1.ID).Email)

	n, err = EraseDeletedUsers(context.Background(), db)
	require.NoError(t, err)
	assert.EqualValues(t, 0, n)
}

func TestEraseDeletedUsers_ContinuesAfterFailure(t *testing.T) {
	db := setupDB(t)
	bad := fullUser(t, db, "badrow")
	good := fullUser(t, db, "goodrow")
	require.NoError(t, db.Delete(&bad).Error)
	require.NoError(t, db.Delete(&good).Error)
	require.NoError(t, db.Exec(`CREATE FUNCTION fail_erase() RETURNS trigger AS $$
BEGIN RAISE EXCEPTION 'erase refused'; END $$ LANGUAGE plpgsql`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER fail_erase BEFORE UPDATE ON users
FOR EACH ROW WHEN (OLD.username = 'badrow') EXECUTE FUNCTION fail_erase()`).Error)

	n, err := EraseDeletedUsers(context.Background(), db)
	assert.ErrorContains(t, err, "erase refused")
	assert.EqualValues(t, 1, n)
	assert.Empty(t, reload(t, db, good.ID).PasswordHash)
	assert.Equal(t, "badrow@example.com", reload(t, db, bad.ID).Email)
}

func TestEraseUser_DeletesAvatar(t *testing.T) {
	db := setupDB(t)
	u := fullUser(t, db, "avataruser")
	other := fullUser(t, db, "avatarother")
	require.NoError(t, db.Create(&[]models.Avatar{
		{UserID: u.ID, ContentType: "image/png", Data: []byte("x"), FetchedAt: time.Now()},
		{UserID: other.ID, ContentType: "image/png", Data: []byte("y"), FetchedAt: time.Now()},
	}).Error)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return EraseUser(tx, u.ID) }))

	var n int64
	require.NoError(t, db.Model(&models.Avatar{}).Where("user_id = ?", u.ID).Count(&n).Error)
	assert.EqualValues(t, 0, n)
	require.NoError(t, db.Model(&models.Avatar{}).Where("user_id = ?", other.ID).Count(&n).Error)
	assert.EqualValues(t, 1, n)
}
