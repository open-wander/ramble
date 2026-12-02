package org

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"rmbl/internal/database"
	"rmbl/internal/models"
)

func TestRemoveMemberAs(t *testing.T) {
	owner := mkUser(t, "rma-owner")
	plain := mkUser(t, "rma-plain")
	other := mkUser(t, "rma-other")
	outsider := mkUser(t, "rma-outsider")
	o := mkOrg(t, "rma-org", owner)
	for _, u := range []models.User{plain, other} {
		_, err := AddMember(database.DB, o.ID, u.Username, RoleMember)
		require.NoError(t, err)
	}

	require.ErrorIs(t, RemoveMemberAs(database.DB, o.ID, plain.ID, owner.ID), ErrNotOwner)
	require.ErrorIs(t, RemoveMemberAs(database.DB, o.ID, outsider.ID, other.ID), ErrNotOwner)
	require.ErrorIs(t, RemoveMemberAs(database.DB, o.ID, outsider.ID, outsider.ID), ErrNotOwner)
	require.ErrorIs(t, RemoveMemberAs(database.DB, o.ID, owner.ID, owner.ID), ErrLastOwner)
	require.ErrorIs(t, RemoveMemberAs(database.DB, 0, owner.ID, plain.ID), ErrNotFound)
	assert.EqualValues(t, 3, liveMembers(t, o.ID))

	require.NoError(t, RemoveMemberAs(database.DB, o.ID, plain.ID, plain.ID), "a member may leave")
	require.NoError(t, RemoveMemberAs(database.DB, o.ID, owner.ID, other.ID), "an owner may remove a member")
	assert.EqualValues(t, 1, liveMembers(t, o.ID))
}

func TestRemoveMemberByUsername(t *testing.T) {
	owner := mkUser(t, "rmu-owner")
	plain := mkUser(t, "rmu-plain")
	gone := mkUser(t, "rmu-gone")
	outsider := mkUser(t, "rmu-outsider")
	elsewhere := mkUser(t, "rmu-elsewhere")
	o := mkOrg(t, "rmu-org", owner)
	mkOrg(t, "rmu-other-org", elsewhere)
	for _, u := range []models.User{plain, gone} {
		_, err := AddMember(database.DB, o.ID, u.Username, RoleMember)
		require.NoError(t, err)
	}
	require.NoError(t, database.DB.Delete(&gone).Error)
	require.NoError(t, database.DB.Delete(&elsewhere).Error)

	tests := []struct {
		name     string
		actor    models.User
		username string
		want     error
	}{
		{"non-member, existing user", outsider, plain.Username, ErrNotOwner},
		{"non-member, unknown user", outsider, "rmu-nobody", ErrNotOwner},
		{"member, other member", plain, "RMU-OWNER", ErrNotOwner},
		{"member, unknown user", plain, "rmu-nobody", ErrNotOwner},
		{"owner, unknown user", owner, "rmu-nobody", ErrNotMember},
		{"owner, deleted user of another org", owner, elsewhere.Username, ErrNotMember},
		{"owner, user without membership", owner, outsider.Username, ErrNotMember},
		{"owner, last owner", owner, "RMU-OWNER", ErrLastOwner},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := RemoveMemberByUsername(database.DB, o.ID, tt.actor.ID, tt.username)
			assert.ErrorIs(t, err, tt.want)
		})
	}
	assert.EqualValues(t, 3, liveMembers(t, o.ID))

	t.Run("owner removes a deleted account", func(t *testing.T) {
		u, self, err := RemoveMemberByUsername(database.DB, o.ID, owner.ID, "RMU-GONE")
		require.NoError(t, err)
		assert.Equal(t, gone.ID, u.ID)
		assert.False(t, self)
		assert.EqualValues(t, 2, liveMembers(t, o.ID))
	})
	t.Run("member leaves", func(t *testing.T) {
		u, self, err := RemoveMemberByUsername(database.DB, o.ID, plain.ID, "RMU-PLAIN")
		require.NoError(t, err)
		assert.Equal(t, plain.ID, u.ID)
		assert.True(t, self)
		assert.EqualValues(t, 1, liveMembers(t, o.ID))
	})
}

func TestRemoveMemberByUsername_DeletedOwner(t *testing.T) {
	owner := mkUser(t, "rmd-owner")
	ghost := mkUser(t, "rmd-ghost")
	o := mkOrg(t, "rmd-org", owner)
	_, err := AddMember(database.DB, o.ID, ghost.Username, RoleOwner)
	require.NoError(t, err)
	require.NoError(t, database.DB.Delete(&ghost).Error)

	// The deleted owner can go while a live owner remains; the live owner
	// cannot then remove themself.
	_, _, err = RemoveMemberByUsername(database.DB, o.ID, owner.ID, ghost.Username)
	require.NoError(t, err)
	_, _, err = RemoveMemberByUsername(database.DB, o.ID, owner.ID, owner.Username)
	assert.ErrorIs(t, err, ErrLastOwner)
}

func TestAddMemberAs(t *testing.T) {
	owner := mkUser(t, "ama-owner")
	plain := mkUser(t, "ama-plain")
	outsider := mkUser(t, "ama-outsider")
	target := mkUser(t, "ama-target")
	o := mkOrg(t, "ama-org", owner)
	_, err := AddMember(database.DB, o.ID, plain.Username, RoleMember)
	require.NoError(t, err)

	_, err = AddMemberAs(database.DB, o.ID, plain.ID, target.Username, RoleMember)
	assert.ErrorIs(t, err, ErrNotOwner)
	_, err = AddMemberAs(database.DB, o.ID, outsider.ID, target.Username, RoleMember)
	assert.ErrorIs(t, err, ErrNotOwner)
	_, err = AddMemberAs(database.DB, 0, owner.ID, target.Username, RoleMember)
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = AddMemberAs(database.DB, o.ID, owner.ID, target.Username, "admin")
	assert.ErrorIs(t, err, ErrInvalidRole)
	assert.EqualValues(t, 2, liveMembers(t, o.ID))

	m, err := AddMemberAs(database.DB, o.ID, owner.ID, "AMA-TARGET", RoleMember)
	require.NoError(t, err)
	assert.Equal(t, target.ID, m.UserID)
}

// blockedOrg holds the organisation row lock in an open transaction and
// demotes the actor inside it, the way a concurrent role change would.
// release commits it.
func blockedOrg(t *testing.T, orgID, actorID uint) (release func()) {
	t.Helper()
	tx := database.DB.Begin()
	require.NoError(t, tx.Error)
	released := false
	release = func() {
		if !released {
			released = true
			require.NoError(t, tx.Commit().Error)
		}
	}
	t.Cleanup(func() {
		if !released {
			released = true
			tx.Rollback()
		}
	})
	require.NoError(t, tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&models.Organization{}, orgID).Error)
	require.NoError(t, tx.Model(&models.Membership{}).
		Where("user_id = ? AND organization_id = ?", actorID, orgID).
		Update("role", RoleMember).Error)
	return release
}

// waitForLockWait polls until some other backend waits on a lock. It fails
// when the call under test finishes first, which means it did not wait.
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

// TestMembershipChecksRunUnderTheOrgLock proves the actor's role is read after
// the organisation row lock is taken: a demotion committed while the call
// waits for the lock is seen by the call.
func TestMembershipChecksRunUnderTheOrgLock(t *testing.T) {
	calls := map[string]func(o models.Organization, actor, victim models.User) error{
		"RemoveMemberAs": func(o models.Organization, actor, victim models.User) error {
			return RemoveMemberAs(database.DB, o.ID, actor.ID, victim.ID)
		},
		"RemoveMemberByUsername": func(o models.Organization, actor, victim models.User) error {
			_, _, err := RemoveMemberByUsername(database.DB, o.ID, actor.ID, victim.Username)
			return err
		},
		"AddMemberAs": func(o models.Organization, actor, victim models.User) error {
			_, err := AddMemberAs(database.DB, o.ID, actor.ID, victim.Username, RoleMember)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			prefix := "lk-" + strings.ToLower(name) + "-"
			actor := mkUser(t, prefix+"actor")
			victim := mkUser(t, prefix+"victim")
			o := mkOrg(t, prefix+"org", actor)
			if name != "AddMemberAs" {
				_, err := AddMember(database.DB, o.ID, victim.Username, RoleMember)
				require.NoError(t, err)
			}
			// A second owner so demoting the actor is allowed.
			second := mkUser(t, prefix+"second")
			_, err := AddMember(database.DB, o.ID, second.Username, RoleOwner)
			require.NoError(t, err)

			release := blockedOrg(t, o.ID, actor.ID)
			done := make(chan error, 1)
			go func() { done <- call(o, actor, victim) }()
			waitForLockWait(t, done)
			release()

			select {
			case err := <-done:
				assert.ErrorIs(t, err, ErrNotOwner)
			case <-time.After(10 * time.Second):
				t.Fatal("call did not finish after the lock was released")
			}
			var m models.Membership
			err = database.DB.Where("user_id = ? AND organization_id = ?", victim.ID, o.ID).First(&m).Error
			if name == "AddMemberAs" {
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// Usernames that differ only by case can both hold a membership when one
// account is deleted: the name given must pick the exact spelling, and an
// ambiguous spelling must remove nobody.
func TestRemoveMemberByUsername_CaseCollision(t *testing.T) {
	owner := mkUser(t, "rcc-owner")
	deleted := mkUser(t, "Rcc-Alice")
	o := mkOrg(t, "rcc-org", owner)
	_, err := AddMember(database.DB, o.ID, deleted.Username, RoleMember)
	require.NoError(t, err)
	require.NoError(t, database.DB.Delete(&deleted).Error)
	live := mkUser(t, "rcc-alice")
	_, err = AddMember(database.DB, o.ID, live.Username, RoleMember)
	require.NoError(t, err)

	_, _, err = RemoveMemberByUsername(database.DB, o.ID, owner.ID, "RCC-ALICE")
	require.ErrorIs(t, err, ErrNotMember, "ambiguous case-insensitive match")
	assert.EqualValues(t, 3, liveMembers(t, o.ID))

	u, _, err := RemoveMemberByUsername(database.DB, o.ID, owner.ID, "Rcc-Alice")
	require.NoError(t, err)
	assert.Equal(t, deleted.ID, u.ID)
	assert.True(t, len(membershipRows(t, o.ID, live.ID)) == 1 && !membershipRows(t, o.ID, live.ID)[0].DeletedAt.Valid)

	u, _, err = RemoveMemberByUsername(database.DB, o.ID, owner.ID, "rcc-alice")
	require.NoError(t, err)
	assert.Equal(t, live.ID, u.ID)

	// A single case-insensitive match still resolves.
	single := mkUser(t, "rcc-Single")
	_, err = AddMember(database.DB, o.ID, single.Username, RoleMember)
	require.NoError(t, err)
	u, _, err = RemoveMemberByUsername(database.DB, o.ID, owner.ID, "RCC-SINGLE")
	require.NoError(t, err)
	assert.Equal(t, single.ID, u.ID)
}
