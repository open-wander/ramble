package handlers

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"

	"rmbl/internal/models"
	"rmbl/internal/security"
	"rmbl/internal/services/logger"
)

const (
	// avatarMaxBytes is the largest avatar accepted.
	avatarMaxBytes = 1 << 20
	// avatarTTL is how long a cached avatar is served before a refetch.
	avatarTTL = 7 * 24 * time.Hour
	// avatarRetryAfter is how long after a failed fetch a user's avatar is not
	// fetched again, so a broken upstream cannot be hit on every request.
	avatarRetryAfter = 15 * time.Minute
)

// avatarFailures holds the time of each user's last failed fetch (uint to
// time.Time). It is bounded by the number of users with an avatar URL.
var avatarFailures sync.Map

// avatarHosts are the hosts avatar URLs may point at: GitHub's avatar hosts
// and the GitLab ones (uploads on gitlab.com, Gravatar for users without an
// upload).
var avatarHosts = []string{
	"avatars.githubusercontent.com",
	"github.com",
	"gitlab.com",
	"secure.gravatar.com",
}

var (
	protectedAvatarClient     *http.Client
	protectedAvatarClientErr  error
	protectedAvatarClientOnce sync.Once
)

// avatarHTTPClient returns the client used for provider fetches. Tests replace it.
var avatarHTTPClient = func() (*http.Client, error) {
	protectedAvatarClientOnce.Do(func() {
		protectedAvatarClient, protectedAvatarClientErr = security.NewProtectedClient(security.SSRFConfig{
			AllowedHosts: avatarHosts,
			Timeout:      10 * time.Second,
		})
		if protectedAvatarClientErr == nil {
			checkHost := protectedAvatarClient.CheckRedirect
			protectedAvatarClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				if req.URL.Scheme != "https" {
					return errors.New("avatar redirect is not https")
				}
				return checkHost(req, via)
			}
		}
	})
	return protectedAvatarClient, protectedAvatarClientErr
}

// avatarHostAllowed reports whether a stored avatar URL's host may be fetched.
// Tests replace it.
var avatarHostAllowed = defaultAvatarHostAllowed

func defaultAvatarHostAllowed(host string) bool {
	host = strings.ToLower(host)
	return slices.Contains(avatarHosts, host)
}

// GetAvatar serves a user's profile picture from the database copy, fetching
// it from the provider when the copy is missing or older than avatarTTL, so
// visitors' browsers never contact the provider.
func GetAvatar(c *fiber.Ctx) error {
	id, err := paramID(c, "id")
	if err != nil {
		return c.SendStatus(fiber.StatusNotFound)
	}

	var user models.User
	if err := reqDB(c).Select("id", "avatar_url").Where("id = ?", id).First(&user).Error; err != nil || user.AvatarURL == "" {
		return c.SendStatus(fiber.StatusNotFound)
	}

	var cached models.Avatar
	haveCopy := reqDB(c).Where("user_id = ?", user.ID).First(&cached).Error == nil

	if (!haveCopy || time.Since(cached.FetchedAt) > avatarTTL) && !avatarRecentlyFailed(user.ID) {
		data, ctype, err := fetchAvatar(c, user.AvatarURL)
		if err != nil {
			avatarFailures.Store(user.ID, time.Now())
			logger.Log.Debug("avatar.fetch_failed", "user_id", user.ID, logger.Err(err))
		} else {
			avatarFailures.Delete(user.ID)
			cached = models.Avatar{UserID: user.ID, ContentType: ctype, Data: data, FetchedAt: time.Now()}
			if err := storeAvatar(reqDB(c), cached, user.AvatarURL); err != nil {
				logger.Log.Debug("avatar.store_failed", "user_id", user.ID, logger.Err(err))
			}
			haveCopy = true
		}
	}
	if !haveCopy {
		return c.SendStatus(fiber.StatusNotFound)
	}

	c.Set(fiber.HeaderContentType, cached.ContentType)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set(fiber.HeaderCacheControl, "public, max-age=86400")
	return c.Send(cached.Data)
}

// avatarRecentlyFailed reports whether the user's last fetch failed less than
// avatarRetryAfter ago.
func avatarRecentlyFailed(userID uint) bool {
	v, ok := avatarFailures.Load(userID)
	return ok && time.Since(v.(time.Time)) < avatarRetryAfter
}

// storeAvatar upserts the copy only while the user is live and still has the
// avatar URL it was fetched from. FOR SHARE waits for a concurrent erasure to
// commit, so an in-flight fetch cannot write the bytes back after EraseUser
// removed them.
func storeAvatar(db *gorm.DB, a models.Avatar, avatarURL string) error {
	return db.Exec(`INSERT INTO avatars (user_id, content_type, data, fetched_at)
SELECT id, ?, ?, ? FROM users
WHERE id = ? AND deleted_at IS NULL AND avatar_url = ?
FOR SHARE
ON CONFLICT (user_id) DO UPDATE
SET content_type = EXCLUDED.content_type, data = EXCLUDED.data, fetched_at = EXCLUDED.fetched_at`,
		a.ContentType, a.Data, a.FetchedAt, a.UserID, avatarURL).Error
}

// fetchAvatar downloads rawURL and returns the body with its sniffed image type.
// The error never carries the URL, which may hold a query string.
func fetchAvatar(c *fiber.Ctx, rawURL string) ([]byte, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || !avatarHostAllowed(u.Hostname()) {
		return nil, "", errors.New("avatar url not allowed")
	}
	client, err := avatarHTTPClient()
	if err != nil {
		return nil, "", fmt.Errorf("avatar client: %w", err)
	}
	req, err := http.NewRequestWithContext(c.UserContext(), http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", errors.New("avatar request")
	}
	resp, err := client.Do(req) // #nosec G704 -- protected client, allowlisted host
	if err != nil {
		return nil, "", errors.New("avatar fetch failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("avatar status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, avatarMaxBytes+1))
	if err != nil {
		return nil, "", errors.New("avatar read failed")
	}
	if len(data) > avatarMaxBytes {
		return nil, "", errors.New("avatar too large")
	}
	ctype := http.DetectContentType(data)
	switch ctype {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return data, ctype, nil
	}
	return nil, "", errors.New("avatar is not an accepted image type")
}
