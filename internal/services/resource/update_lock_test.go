package resource

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"

	"rmbl/internal/database"
	"rmbl/internal/models"
)

// waitForLockWait polls until another backend waits on a lock. It fails when
// the call under test finishes first, which means it did not wait.
func waitForLockWait(t *testing.T, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("call finished without waiting for the lock: %v", err)
		default:
		}
		var n int64
		require.NoError(t, database.DB.Raw(
			"SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database() AND pid <> pg_backend_pid()").
			Scan(&n).Error)
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no backend waited for the lock")
}

// TestUpdateResource_AuthorisationReadUnderOrgLock proves the owner check for
// leaving an organisation is made after the organisation lock is acquired: a
// demotion committed while the update waits is seen by it.
func TestUpdateResource_AuthorisationReadUnderOrgLock(t *testing.T) {
	e := newUpdateEnv(t, "upd-lock")
	res := e.create(t, "upd-lock-res", e.ownerA.ID, &e.orgA.ID)

	tx := database.DB.Begin()
	require.NoError(t, tx.Error)
	committed := false
	t.Cleanup(func() {
		if !committed {
			tx.Rollback()
		}
	})
	require.NoError(t, tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&models.Organization{}, e.orgA.ID).Error)
	require.NoError(t, tx.Model(&models.Membership{}).
		Where("user_id = ? AND organization_id = ?", e.ownerA.ID, e.orgA.ID).
		Update("role", RoleMember).Error)

	done := make(chan error, 1)
	go func() {
		_, err := e.svc.UpdateResource(res.ID, updateInput(res, OwnerPersonal), e.ownerA.ID)
		done <- err
	}()
	waitForLockWait(t, done)
	committed = true
	require.NoError(t, tx.Commit().Error)

	select {
	case err := <-done:
		assert.ErrorIs(t, err, ErrUnauthorized)
	case <-time.After(10 * time.Second):
		t.Fatal("update did not finish after the lock was released")
	}
	got := reload(t, res.ID)
	require.NotNil(t, got.OrganizationID)
	assert.Equal(t, e.orgA.ID, *got.OrganizationID)
}

// TestUpdateResource_TargetOrgMembershipReadUnderLock does the same for the
// membership check on the organisation a resource moves into.
func TestUpdateResource_TargetOrgMembershipReadUnderLock(t *testing.T) {
	e := newUpdateEnv(t, "upd-tlock")
	res := e.create(t, "upd-tlock-res", e.ownerA.ID, nil)

	tx := database.DB.Begin()
	require.NoError(t, tx.Error)
	committed := false
	t.Cleanup(func() {
		if !committed {
			tx.Rollback()
		}
	})
	require.NoError(t, tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&models.Organization{}, e.orgB.ID).Error)
	require.NoError(t, tx.Where("user_id = ? AND organization_id = ?", e.ownerA.ID, e.orgB.ID).Delete(&models.Membership{}).Error)

	done := make(chan error, 1)
	go func() {
		_, err := e.svc.UpdateResource(res.ID, updateInput(res, orgOwner(e.orgB.ID)), e.ownerA.ID)
		done <- err
	}()
	waitForLockWait(t, done)
	committed = true
	require.NoError(t, tx.Commit().Error)

	select {
	case err := <-done:
		assert.ErrorIs(t, err, ErrUnauthorized)
	case <-time.After(10 * time.Second):
		t.Fatal("update did not finish after the lock was released")
	}
	assert.Nil(t, reload(t, res.ID).OrganizationID)
}

// TestUpdateResource_SavesCurrentRow proves the row is read under its lock:
// a counter bumped by a transaction that commits while the update waits is
// not overwritten by a stale copy.
func TestUpdateResource_SavesCurrentRow(t *testing.T) {
	e := newUpdateEnv(t, "upd-fresh")
	res := e.create(t, "upd-fresh-res", e.ownerA.ID, nil)

	tx := database.DB.Begin()
	require.NoError(t, tx.Error)
	committed := false
	t.Cleanup(func() {
		if !committed {
			tx.Rollback()
		}
	})
	require.NoError(t, tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&models.NomadResource{}, res.ID).Error)
	require.NoError(t, tx.Model(&models.NomadResource{}).Where("id = ?", res.ID).Update("star_count", 7).Error)

	done := make(chan error, 1)
	go func() {
		in := updateInput(res, "")
		in.Description = "edited"
		_, err := e.svc.UpdateResource(res.ID, in, e.ownerA.ID)
		done <- err
	}()
	waitForLockWait(t, done)
	committed = true
	require.NoError(t, tx.Commit().Error)

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("update did not finish after the lock was released")
	}
	got := reload(t, res.ID)
	assert.Equal(t, "edited", got.Description)
	assert.EqualValues(t, 7, got.StarCount)
}
