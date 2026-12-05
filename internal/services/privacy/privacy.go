// Package privacy removes personal data the server must not keep.
package privacy

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"rmbl/internal/models"
)

// auditRetentionMonths is how long audit rows, which carry IP addresses and
// user agents, are kept.
const auditRetentionMonths = 12

// PurgeAuditLogs deletes audit rows older than the retention period and
// returns how many it removed. AuditLog has no soft delete, so this is a real
// DELETE.
func PurgeAuditLogs(ctx context.Context, db *gorm.DB, now time.Time) (int64, error) {
	cutoff := now.AddDate(0, -auditRetentionMonths, 0)
	res := db.WithContext(ctx).Where("created_at < ?", cutoff).Delete(&models.AuditLog{})
	if res.Error != nil {
		return 0, fmt.Errorf("purge audit logs: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// erasedEmailPrefix starts every placeholder written over a deleted user's
// email.
const erasedEmailPrefix = "deleted-"

// erasedEmail is the placeholder written over a deleted user's email. It has no
// "@", so it is never mistaken for an address. Email addresses are not
// validated, so a live user could enter "deleted-<id>"; the random part keeps
// such an entry from colliding with the unique index and blocking erasure.
// "deleted-<id>-" is what marks a row as already erased.
func erasedEmail(userID uint) string {
	return fmt.Sprintf("%s%d-%s", erasedEmailPrefix, userID, rand.Text())
}

// EraseUser removes a user's personal data inside the caller's transaction.
// The row may already be soft-deleted. Username is kept so the name stays
// reserved. PasswordChangedAt is set so existing web sessions stop validating.
func EraseUser(tx *gorm.DB, userID uint) error {
	zero := time.Time{}
	res := tx.Unscoped().Model(&models.User{}).Where("id = ?", userID).Updates(map[string]any{
		"email":                      erasedEmail(userID),
		"name":                       "",
		"avatar_url":                 "",
		"password_hash":              "",
		"provider":                   "",
		"provider_id":                "",
		"access_token":               "",
		"reset_token":                "",
		"reset_token_expires":        zero,
		"reset_token_used_at":        nil,
		"verification_token":         "",
		"verification_token_expires": zero,
		"email_verified":             false,
		"password_changed_at":        time.Now(),
	})
	if res.Error != nil {
		return fmt.Errorf("erase user %d: %w", userID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("erase user %d: %w", userID, gorm.ErrRecordNotFound)
	}
	if err := tx.Where("user_id = ?", userID).Delete(&models.APIToken{}).Error; err != nil {
		return fmt.Errorf("erase user %d tokens: %w", userID, err)
	}
	if err := tx.Where("user_id = ?", userID).Delete(&models.Avatar{}).Error; err != nil {
		return fmt.Errorf("erase user %d avatar: %w", userID, err)
	}
	return nil
}

// EraseDeletedUsers erases every soft-deleted user whose email is not yet a
// placeholder, each in its own transaction, and returns how many it erased. It
// keeps going after a failure and returns the joined errors.
func EraseDeletedUsers(ctx context.Context, db *gorm.DB) (int64, error) {
	var ids []uint
	err := db.WithContext(ctx).Unscoped().Model(&models.User{}).
		Where("deleted_at IS NOT NULL AND email NOT LIKE (? || id::text || '-%')", erasedEmailPrefix).
		Order("id").Pluck("id", &ids).Error
	if err != nil {
		return 0, fmt.Errorf("find deleted users: %w", err)
	}
	var n int64
	var errs []error
	for _, id := range ids {
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return EraseUser(tx, id)
		})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}
