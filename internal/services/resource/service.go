package resource

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rmbl/internal/models"
	"rmbl/internal/security"
)

var tagRegex = regexp.MustCompile(`^[a-z0-9-]+$`)

// Tag length bounds, in bytes (tags are ASCII once valid).
const (
	minTagLen = 2
	maxTagLen = 20
)

// MaxTags is the most tags one resource can have. The API and the web forms
// both refuse a longer list instead of truncating it.
const MaxTags = 10

// maxTagsInputLen bounds the raw comma-separated web input in bytes: MaxTags
// tags of maxTagLen plus a separator and a little padding each.
const maxTagsInputLen = MaxTags * (maxTagLen + 2)

// maxQuotedTagRunes caps how much of a rejected tag an error message echoes.
const maxQuotedTagRunes = 32

// ValidateCanonicalTags reports whether every tag is already in its stored
// form: lowercase, 2-20 characters of a-z, 0-9 and dash, each tag once. It
// never normalises; the web form does that through normaliseTags. The
// list holds at most MaxTags tags. The returned error wraps ErrInvalidTags;
// the count is checked first, so an oversized list is refused without any
// per-tag work, and otherwise it names the first offending tag.
func ValidateCanonicalTags(tags []string) error {
	if len(tags) > MaxTags {
		return fmt.Errorf("%w: at most %d tags", ErrInvalidTags, MaxTags)
	}
	seen := make(map[string]struct{}, len(tags))
	for _, t := range tags {
		shown := t
		if r := []rune(t); len(r) > maxQuotedTagRunes {
			shown = string(r[:maxQuotedTagRunes]) + "..."
		}
		if len(t) < minTagLen || len(t) > maxTagLen {
			return fmt.Errorf("%w: tag %q must be %d-%d characters", ErrInvalidTags, shown, minTagLen, maxTagLen)
		}
		if !tagRegex.MatchString(t) {
			if l := strings.ToLower(t); l != t && tagRegex.MatchString(l) {
				return fmt.Errorf("%w: tag %q must be lowercase: use %q", ErrInvalidTags, shown, l)
			}
			return fmt.Errorf("%w: tag %q may contain only a-z, 0-9 and -", ErrInvalidTags, shown)
		}
		if _, dup := seen[t]; dup {
			return fmt.Errorf("%w: tag %q is duplicated", ErrInvalidTags, shown)
		}
		seen[t] = struct{}{}
	}
	return nil
}

// Sentinel errors for authorization checks.
var (
	ErrUnauthorized     = errors.New("unauthorized")
	ErrResourceNotFound = errors.New("resource not found")
	ErrInvalidTags      = errors.New("invalid tags")
)

// Role constants matching models.Membership.Role values.
const (
	RoleOwner  = "owner"
	RoleMember = "member"
)

// maxFetchErrorLen is the maximum number of runes stored in the fetch_error
// column. The column type is text (unbounded), so we cap here to prevent
// runaway driver errors or panic strings from bloating the database.
const maxFetchErrorLen = 1000

// truncateFetchError caps msg to maxFetchErrorLen runes. When truncation
// occurs a short marker is appended; the total length is guaranteed to be
// <= maxFetchErrorLen runes and the result is always valid UTF-8.
func truncateFetchError(msg string) string {
	const marker = " ...(truncated)"
	if utf8.RuneCountInString(msg) <= maxFetchErrorLen {
		return msg
	}
	// Leave room for the marker.
	keep := maxFetchErrorLen - utf8.RuneCountInString(marker)
	runes := []rune(msg)
	return string(runes[:keep]) + marker
}

// ResourceServicer defines business logic operations for resources
type ResourceServicer interface {
	CreateResource(input CreateInput, userID uint, orgID *uint) (*models.NomadResource, error)
	UpdateResource(id uint, input UpdateInput, userID uint) (UpdateResult, error)
	PatchResource(id, userID uint, in PatchInput) error
	DeleteResource(id uint, userID uint) error
	ToggleStar(resourceID, userID uint) (isStarred bool, starCount int64, err error)
	ValidateOwnership(resourceID, userID uint) (bool, error)
	ValidateOrgMembership(userID, orgID uint) (bool, error)
	GenerateWebhookSecret() (string, error)
	ResetWebhookSecret(resourceID, userID uint) (string, error)
	ListVersions(resourceID uint) ([]models.ResourceVersion, error)
	AddVersion(resourceID, userID uint, version string) (*models.ResourceVersion, error)
	RetryVersion(resourceID, userID uint, version string) (*models.ResourceVersion, error)
	// AuthorizeResourceAction checks whether userID may perform an action on the
	// given resource. Pass requireOwner=true for destructive actions (delete).
	// Returns ErrResourceNotFound or ErrUnauthorized as appropriate.
	AuthorizeResourceAction(resourceID, userID uint, requireOwner bool) error
	// RecordFetchFailed marks a resource version fetch as FAILED with the supplied
	// error message. It updates only FetchStatus, FetchError, and FetchCompletedAt;
	// it never clears content columns.
	RecordFetchFailed(resourceID uint, version, errMsg string) error
}

var _ ResourceServicer = (*ResourceService)(nil)

// ResourceService implements ResourceServicer
type ResourceService struct {
	db            *gorm.DB
	fetchFile     FileFetcher
	lookupLicense LicenseLookup
}

// NewResourceService creates a new resource service
func NewResourceService(db *gorm.DB) *ResourceService {
	return &ResourceService{db: db}
}

// WithContext returns a service whose queries and transactions run on ctx, so
// SQL log lines carry the request logger (and request_id) stored in it.
func (s *ResourceService) WithContext(ctx context.Context) *ResourceService {
	return &ResourceService{db: s.db.WithContext(ctx), fetchFile: s.fetchFile, lookupLicense: s.lookupLicense}
}

// Package-level service variable for global access
var Service *ResourceService

// Init initializes the resource service
func Init(db *gorm.DB) {
	Service = NewResourceService(db)
}

// CreateInput defines the input for creating a resource
type CreateInput struct {
	Name          string
	Type          string
	Owner         string
	Description   string
	RepositoryURL string
	FilePath      string
	Version       string
	License       string
	Tags          string
}

// UpdateInput defines the input for updating a resource
type UpdateInput struct {
	Name          string
	Type          string
	Owner         string
	Description   string
	RepositoryURL string
	FilePath      string
	License       string
	Tags          string
}

// OwnerPersonal is the UpdateInput.Owner value that selects the acting user's
// personal namespace. An empty Owner leaves the owner unchanged.
const OwnerPersonal = "personal"

// ErrInvalidOwner is returned for an Owner value that is not empty, "personal"
// or "org:<id>".
var ErrInvalidOwner = errors.New("invalid owner")

// UpdateResult describes the owner change UpdateResource applied, so callers
// can audit what actually happened.
type UpdateResult struct {
	Transferred bool
	FromOrgID   *uint
	ToOrgID     *uint
	FromUserID  uint
	ToUserID    uint
}

// parseOwner resolves an Owner value to a target organisation. keep reports
// that the owner is unchanged; personal that the acting user's namespace is
// the target.
func parseOwner(owner string) (orgID *uint, keep, personal bool, err error) {
	switch {
	case owner == "":
		return nil, true, false, nil
	case owner == OwnerPersonal:
		return nil, false, true, nil
	}
	rest, ok := strings.CutPrefix(owner, "org:")
	if !ok {
		return nil, false, false, ErrInvalidOwner
	}
	oid, perr := strconv.ParseUint(rest, 10, 64)
	if perr != nil || oid == 0 {
		return nil, false, false, ErrInvalidOwner
	}
	id := uint(oid)
	return &id, false, false, nil
}

func sameOrg(a, b *uint) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// UpdateResource updates an existing resource with authorization checks.
//
// Owner: "" keeps the current owner, "personal" moves the resource into the
// acting user's personal namespace and "org:<id>" into that organisation.
// Moving a resource out of an organisation requires the owner role there;
// moving into one requires membership. A missing target organisation and a
// non-member one return the same ErrUnauthorized.
func (s *ResourceService) UpdateResource(id uint, input UpdateInput, userID uint) (UpdateResult, error) {
	var result UpdateResult

	// Cheap pre-checks; the authorisation decision is made again below under
	// the row locks.
	if err := s.AuthorizeResourceAction(id, userID, false); err != nil {
		return result, err
	}

	// Same rule as the API: a stored URL must be an allowed https git host.
	if err := security.ValidateRepositoryURL(input.RepositoryURL); err != nil {
		return result, ErrInvalidRepositoryURL
	}

	// Refuse a bad tag list before any further database work.
	names, err := normaliseTags(input.Tags)
	if err != nil {
		return result, err
	}

	targetOrgID, keep, personal, err := parseOwner(input.Owner)
	if err != nil {
		return result, err
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		result = UpdateResult{}
		// Lock the resource row and read it again: the decision and the
		// save use the current row, not a copy loaded before the lock.
		var resource models.NomadResource
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&resource, id).Error; err != nil {
			return ErrResourceNotFound
		}

		// Validate name and type as create does, but only when they change:
		// a resource stored under an older, looser rule stays editable.
		if input.Name != resource.Name || input.Type != string(resource.Type) {
			if err := validateNameAndType(input.Name, input.Type); err != nil {
				return err
			}
		}

		targetUserID := resource.UserID
		target := targetOrgID
		switch {
		case keep:
			target = resource.OrganizationID
		case personal:
			target = nil
			targetUserID = userID
		}

		orgChanged := !sameOrg(resource.OrganizationID, target)
		moved := orgChanged || targetUserID != resource.UserID

		// Share-lock the source and target organisations in id order, the
		// lock CreateResource takes. Role changes and removals hold the row
		// lock, so the checks below cannot race with them. The source is
		// locked unscoped: an organisation an admin deleted can still own
		// live resources.
		lockIDs := make([]uint, 0, 2)
		if resource.OrganizationID != nil {
			lockIDs = append(lockIDs, *resource.OrganizationID)
		}
		if orgChanged && target != nil {
			lockIDs = append(lockIDs, *target)
		}
		slices.Sort(lockIDs)
		for _, oid := range lockIDs {
			var o models.Organization
			if err := tx.Unscoped().Clauses(clause.Locking{Strength: "SHARE"}).Limit(1).Find(&o, oid).Error; err != nil {
				return fmt.Errorf("failed to lock organization: %w", err)
			}
		}

		txSvc := &ResourceService{db: tx}
		if err := txSvc.AuthorizeResourceAction(id, userID, false); err != nil {
			return err
		}
		if moved && resource.OrganizationID != nil {
			// Leaving an organisation needs the owner role there.
			if err := txSvc.AuthorizeResourceAction(id, userID, true); err != nil {
				return err
			}
		}
		if orgChanged && target != nil {
			isMember, err := txSvc.ValidateOrgMembership(userID, *target)
			if err != nil {
				return err
			}
			if !isMember {
				return ErrUnauthorized
			}
		}

		// Name collision in the target namespace, ignoring case and the
		// resource itself.
		if input.Name != resource.Name || moved {
			var count int64
			if err := namespaceNameScope(tx.Model(&models.NomadResource{}), input.Name, targetUserID, target).
				Where("id <> ?", id).Count(&count).Error; err != nil {
				return fmt.Errorf("failed to check name: %w", err)
			}
			if count > 0 {
				return ErrDuplicateName
			}
			if err := purgeDeletedName(tx, input.Name, targetUserID, target); err != nil {
				return err
			}
		}

		result = UpdateResult{
			Transferred: moved,
			FromOrgID:   resource.OrganizationID,
			ToOrgID:     target,
			FromUserID:  resource.UserID,
			ToUserID:    targetUserID,
		}

		resource.Name = input.Name
		resource.Type = models.ResourceType(input.Type)
		resource.OrganizationID = target
		resource.UserID = targetUserID
		resource.Description = input.Description
		resource.RepositoryURL = input.RepositoryURL
		resource.FilePath = input.FilePath
		resource.License = input.License

		tags, err := txSvc.resolveTags(names)
		if err != nil {
			return err
		}
		if err := tx.Model(&resource).Association("Tags").Replace(tags); err != nil {
			return fmt.Errorf("failed to update tags: %w", err)
		}
		if err := tx.Save(&resource).Error; err != nil {
			if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == pgUniqueViolationSQL {
				return ErrDuplicateName
			}
			return fmt.Errorf("failed to save resource: %w", err)
		}
		return nil
	})
	if err != nil {
		return UpdateResult{}, err
	}
	return result, nil
}

// DeleteResource deletes a resource after authorization check.
// For org-owned resources, only the org owner may delete (requireOwner=true).
// For personal resources, only the owning user may delete.
func (s *ResourceService) DeleteResource(id uint, userID uint) error {
	if err := s.AuthorizeResourceAction(id, userID, true); err != nil {
		return err
	}

	var resource models.NomadResource
	if err := s.db.First(&resource, id).Error; err != nil {
		// AuthorizeResourceAction already loaded the resource; this is a safety net.
		return ErrResourceNotFound
	}

	if err := s.db.Delete(&resource).Error; err != nil {
		return fmt.Errorf("failed to delete resource: %w", err)
	}

	return nil
}

// ToggleStar toggles the star status for a resource and returns new state
func (s *ResourceService) ToggleStar(resourceID, userID uint) (isStarred bool, starCount int64, err error) {
	var resource models.NomadResource
	if err := s.db.Preload("StarredBy").First(&resource, resourceID).Error; err != nil {
		return false, 0, ErrResourceNotFound
	}

	// Check if already starred
	currentlyStarred := false
	for _, u := range resource.StarredBy {
		if u.ID == userID {
			currentlyStarred = true
			break
		}
	}

	// Use transaction to prevent race condition
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if currentlyStarred {
			// Unstar
			if err := tx.Model(&resource).Association("StarredBy").Delete(&models.User{ID: userID}); err != nil {
				return err
			}
			return tx.Model(&resource).Update("star_count", gorm.Expr("star_count - ?", 1)).Error
		}
		// Star
		if err := tx.Model(&resource).Association("StarredBy").Append(&models.User{ID: userID}); err != nil {
			return err
		}
		return tx.Model(&resource).Update("star_count", gorm.Expr("star_count + ?", 1)).Error
	})

	if err != nil {
		return false, 0, fmt.Errorf("failed to update star status: %w", err)
	}

	// Get updated count
	var count int64
	s.db.Table("user_stars").Where("nomad_resource_id = ?", resourceID).Count(&count)

	// Return new starred state (opposite of what it was)
	return !currentlyStarred, count, nil
}

// ValidateOwnership checks if a user has ownership or membership for a resource
func (s *ResourceService) ValidateOwnership(resourceID, userID uint) (bool, error) {
	var resource models.NomadResource
	if err := s.db.First(&resource, resourceID).Error; err != nil {
		return false, fmt.Errorf("resource not found")
	}

	if resource.OrganizationID != nil {
		// Check org membership
		var membership models.Membership
		if err := s.db.Where("user_id = ? AND organization_id = ?", userID, *resource.OrganizationID).First(&membership).Error; err == nil {
			return true, nil
		}
		return false, nil
	}

	// Check user ownership
	return resource.UserID == userID, nil
}

// ValidateOrgMembership checks if a user is a member of an organization
func (s *ResourceService) ValidateOrgMembership(userID, orgID uint) (bool, error) {
	var membership models.Membership
	if err := s.db.Where("user_id = ? AND organization_id = ?", userID, orgID).First(&membership).Error; err != nil {
		return false, nil
	}
	return true, nil
}

// AuthorizeResourceAction is the single, canonical authorization check for any
// mutating action on a resource.
//
// Rules:
//   - If the resource belongs to an organization (OrganizationID != nil), the
//     user must have a Membership row for that org. When requireOwner is true the
//     membership role must be RoleOwner; any membership suffices otherwise.
//   - If the resource is personal (OrganizationID == nil), the user must be the
//     owning user (resource.UserID == userID). requireOwner is ignored for
//     personal resources: the owning user always has full control including delete.
//
// Returns ErrResourceNotFound when the resource does not exist, ErrUnauthorized
// when the user is not permitted, nil on success.
func (s *ResourceService) AuthorizeResourceAction(resourceID, userID uint, requireOwner bool) error {
	var resource models.NomadResource
	if err := s.db.First(&resource, resourceID).Error; err != nil {
		return ErrResourceNotFound
	}

	if resource.OrganizationID != nil {
		// Org-owned resource: org branch takes priority regardless of UserID.
		var membership models.Membership
		if err := s.db.Where("user_id = ? AND organization_id = ?", userID, *resource.OrganizationID).First(&membership).Error; err != nil {
			return ErrUnauthorized
		}
		if requireOwner && membership.Role != RoleOwner {
			return ErrUnauthorized
		}
		return nil
	}

	// Personal resource: only the owning user is allowed.
	if resource.UserID != userID {
		return ErrUnauthorized
	}
	return nil
}

// GenerateWebhookSecret generates a cryptographically secure random webhook secret
func (s *ResourceService) GenerateWebhookSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate webhook secret: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// RecordFetchFailed marks a resource version fetch as FAILED with the supplied
// error message. It never stores content alongside the failure: the caller is
// responsible for not writing partial content on error. This helper centralises
// the DB update so that all fetch-failure paths (background job, webhook
// handler, retry) share the same invariant:
//
//	FetchStatus == failed, FetchError set, FetchCompletedAt set.
func (s *ResourceService) RecordFetchFailed(resourceID uint, version, errMsg string) error {
	now := time.Now()
	result := s.db.Model(&models.ResourceVersion{}).
		Where("resource_id = ? AND version = ?", resourceID, version).
		Updates(map[string]any{
			"fetch_status":       models.FetchStatusFailed,
			"fetch_error":        truncateFetchError(errMsg),
			"fetch_completed_at": now,
		})
	if result.Error != nil {
		return fmt.Errorf("failed to record fetch failure: %w", result.Error)
	}
	return nil
}

// ResetWebhookSecret replaces the webhook secret of a resource and returns the
// new value, which is shown to the caller once. Org members (not just owners)
// may reset the secret; personal resources require the owning user. Only the
// webhook_secret column (and updated_at) is written.
func (s *ResourceService) ResetWebhookSecret(resourceID, userID uint) (string, error) {
	if err := s.AuthorizeResourceAction(resourceID, userID, false); err != nil {
		return "", err
	}

	secret, err := s.GenerateWebhookSecret()
	if err != nil {
		return "", fmt.Errorf("could not generate webhook secret: %w", err)
	}

	res := s.db.Model(&models.NomadResource{}).Where("id = ?", resourceID).Update("webhook_secret", secret)
	if res.Error != nil {
		return "", fmt.Errorf("failed to save webhook secret: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return "", ErrResourceNotFound
	}
	return secret, nil
}
