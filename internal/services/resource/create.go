package resource

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"rmbl/internal/models"
	"rmbl/internal/names"
	"rmbl/internal/security"
)

// Sentinel errors returned by CreateResource. Their messages are the
// user-facing text shown by the web UI.
var (
	ErrInvalidName          = errors.New("name must be 1-64 characters: letters, digits, dot, dash or underscore, starting with a letter or digit")
	ErrInvalidType          = errors.New("type must be pack or job")
	ErrInvalidRepositoryURL = errors.New("repository URL must be an https URL on an allowed git host")
	ErrInvalidVersion       = errors.New("version is required, at most 64 characters, and may contain only letters, digits, dots, dashes, underscores and plus signs")
	ErrDuplicateName        = errors.New("a resource with this name already exists in this namespace")
	ErrOrgNotFound          = errors.New("organization not found")
	ErrNotOrgMember         = errors.New("you must be a member of this organization to create resources in it")
)

const (
	maxVersionLen        = 64
	maxLicenseLen        = 25
	unknownLicense       = UnknownLicense
	licenseFileName      = "LICENSE"
	pgUniqueViolationSQL = "23505"
)

// UnknownLicense is the licence of a resource whose licence was not found.
const UnknownLicense = "Unknown"

// FileFetcher downloads fileName from the repository at repoURL. It is
// injected so the service does not depend on the SSRF-protected HTTP client.
type FileFetcher func(repoURL, fileName string) (string, error)

// WithFileFetcher returns a copy of the service that uses f to download
// repository files (for license detection).
func (s *ResourceService) WithFileFetcher(f FileFetcher) *ResourceService {
	cp := *s
	cp.fetchFile = f
	return &cp
}

func validateCreateInput(input CreateInput) error {
	if err := validateNameAndType(input.Name, input.Type); err != nil {
		return err
	}
	if err := security.ValidateRepositoryURL(input.RepositoryURL); err != nil {
		return ErrInvalidRepositoryURL
	}
	return validateVersion(input.Version)
}

// validateNameAndType checks the resource name and type; create and edit
// share it.
func validateNameAndType(name, typ string) error {
	if !names.IsValid(name) {
		return ErrInvalidName
	}
	if t := models.ResourceType(typ); t != models.ResourceTypePack && t != models.ResourceTypeJob {
		return ErrInvalidType
	}
	return nil
}

// validateVersion checks a version string that has already been trimmed.
func validateVersion(v string) error {
	if strings.TrimSpace(v) == "" || len(v) > maxVersionLen || !names.IsValidVersion(v) {
		return ErrInvalidVersion
	}
	return nil
}

// LicenseLookup returns the repository's SPDX licence ID as reported by its
// host (GitHub), or "" when the host reports none.
type LicenseLookup func(repoURL string) (string, error)

// WithLicenseLookup returns a copy of the service that asks the repository
// host for the licence before reading the LICENSE file.
func (s *ResourceService) WithLicenseLookup(f LicenseLookup) *ResourceService {
	cp := *s
	cp.lookupLicense = f
	return &cp
}

// knownLicenses maps phrases near the top of a LICENSE file to SPDX IDs. Every
// phrase of an entry must appear in the first lines, case-insensitively. More
// specific entries come first (LGPL and AGPL before GPL, GPL 2.1 before 2).
var knownLicenses = []struct {
	spdx    string
	phrases []string
}{
	{"MPL-2.0", []string{"mozilla public license", "2.0"}},
	{"Apache-2.0", []string{"apache license", "version 2.0"}},
	{"AGPL-3.0", []string{"gnu affero general public license", "version 3"}},
	{"LGPL-3.0", []string{"gnu lesser general public license", "version 3"}},
	{"LGPL-2.1", []string{"gnu lesser general public license", "version 2.1"}},
	{"GPL-3.0", []string{"gnu general public license", "version 3"}},
	{"GPL-2.0", []string{"gnu general public license", "version 2"}},
	{"MIT", []string{"mit license"}},
	{"ISC", []string{"isc license"}},
	{"Unlicense", []string{"free and unencumbered software released into the public domain"}},
}

// licenseHeadLines is how many lines of a LICENSE file are searched for a
// known licence.
const licenseHeadLines = 5

// DetectLicense derives a licence label from a LICENSE file body: the SPDX ID
// of a recognised licence, else the first line, cut at 25 characters.
func DetectLicense(body string) string {
	lines := strings.SplitN(body, "\n", licenseHeadLines+1)
	head := strings.ToLower(strings.Join(lines[:min(len(lines), licenseHeadLines)], " "))
	for _, l := range knownLicenses {
		matched := true
		for _, p := range l.phrases {
			if !strings.Contains(head, p) {
				matched = false
				break
			}
		}
		if matched {
			return l.spdx
		}
	}
	first, _, _ := strings.Cut(body, "\n")
	license := strings.TrimPrefix(strings.TrimSpace(first), "The ")
	if len(license) > maxLicenseLen {
		license = license[:maxLicenseLen] + "..."
	}
	if license == "" {
		return unknownLicense
	}
	return license
}

// RepositoryLicense is the licence of the repository at repoURL: the host's
// SPDX ID, else one detected from its LICENSE file, else "Unknown".
func (s *ResourceService) RepositoryLicense(repoURL string) string {
	if s.lookupLicense != nil {
		if id, err := s.lookupLicense(repoURL); err == nil && id != "" && id != "NOASSERTION" {
			return id
		}
	}
	if s.fetchFile != nil {
		if body, err := s.fetchFile(repoURL, licenseFileName); err == nil && body != "" {
			return DetectLicense(body)
		}
	}
	return unknownLicense
}

// normaliseTags splits a comma-separated tag string into stored tag names:
// trimmed, lowercased and de-duplicated in first-seen order. Invalid pieces
// are skipped. It wraps ErrInvalidTags when the input is oversized or holds
// more than MaxTags valid tags, before any database work.
func normaliseTags(raw string) ([]string, error) {
	if len(raw) > maxTagsInputLen {
		return nil, fmt.Errorf("%w: tags input is longer than %d characters", ErrInvalidTags, maxTagsInputLen)
	}
	var out []string
	seen := make(map[string]struct{})
	for tn := range strings.SplitSeq(raw, ",") {
		tn = strings.ToLower(strings.TrimSpace(tn))
		if len(tn) < minTagLen || len(tn) > maxTagLen || !tagRegex.MatchString(tn) {
			continue
		}
		if _, dup := seen[tn]; dup {
			continue
		}
		if len(out) == MaxTags {
			return nil, fmt.Errorf("%w: at most %d tags", ErrInvalidTags, MaxTags)
		}
		seen[tn] = struct{}{}
		out = append(out, tn)
	}
	return out, nil
}

// resolveTags returns the stored tags for already normalised names, creating
// missing ones.
func (s *ResourceService) resolveTags(names []string) ([]models.Tag, error) {
	out := make([]models.Tag, 0, len(names))
	for _, name := range names {
		var tag models.Tag
		if err := s.db.Where(models.Tag{Name: name}).FirstOrCreate(&tag).Error; err != nil {
			return nil, fmt.Errorf("could not resolve tag: %w", err)
		}
		out = append(out, tag)
	}
	return out, nil
}

// namespaceNameScope restricts q to resources named name (case-insensitive:
// resource URLs are resolved with LOWER(name) = LOWER(?)) in the namespace of
// the caller: the organization when orgID is set, else the user's personal
// namespace. The duplicate check and the purge both use it.
func namespaceNameScope(q *gorm.DB, name string, userID uint, orgID *uint) *gorm.DB {
	q = q.Where("LOWER(name) = LOWER(?)", name)
	if orgID != nil {
		return q.Where("organization_id = ?", *orgID)
	}
	return q.Where("user_id = ? AND organization_id IS NULL", userID)
}

// purgeDeletedName permanently removes soft-deleted resources that hold name
// in the namespace, with their versions, tag links and stars, so the name can
// be reused. Live resources are never touched.
func purgeDeletedName(tx *gorm.DB, name string, userID uint, orgID *uint) error {
	var ids []uint
	q := namespaceNameScope(tx.Unscoped().Model(&models.NomadResource{}), name, userID, orgID).
		Where("deleted_at IS NOT NULL")
	if err := q.Pluck("id", &ids).Error; err != nil {
		return fmt.Errorf("could not find deleted resources: %w", err)
	}
	return purgeIDs(tx, ids)
}

// PurgeDeletedInOrgs permanently removes the soft-deleted resources of the
// organisations, with their versions, tag links and stars. Live resources are
// never touched.
func PurgeDeletedInOrgs(tx *gorm.DB, orgIDs []uint) error {
	if len(orgIDs) == 0 {
		return nil
	}
	var ids []uint
	if err := tx.Unscoped().Model(&models.NomadResource{}).
		Where("organization_id IN ? AND deleted_at IS NOT NULL", orgIDs).
		Pluck("id", &ids).Error; err != nil {
		return fmt.Errorf("could not find deleted resources: %w", err)
	}
	return purgeIDs(tx, ids)
}

func purgeIDs(tx *gorm.DB, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	if err := tx.Unscoped().Where("resource_id IN ?", ids).Delete(&models.ResourceVersion{}).Error; err != nil {
		return fmt.Errorf("could not purge versions: %w", err)
	}
	for _, table := range []string{"resource_tags", "user_stars"} {
		if err := tx.Exec("DELETE FROM "+table+" WHERE nomad_resource_id IN ?", ids).Error; err != nil {
			return fmt.Errorf("could not purge %s: %w", table, err)
		}
	}
	if err := tx.Unscoped().Where("id IN ?", ids).Delete(&models.NomadResource{}).Error; err != nil {
		return fmt.Errorf("could not purge deleted resources: %w", err)
	}
	return nil
}

// IsInputError reports whether err is a rejection of the caller's input
// (validation or a duplicate name) rather than a server fault.
func IsInputError(err error) bool {
	for _, e := range []error{ErrInvalidName, ErrInvalidType, ErrInvalidRepositoryURL, ErrInvalidVersion, ErrInvalidTags, ErrDuplicateName} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// CreateResource validates input, authorizes the caller for the target
// namespace, detects the license when none is given and persists the
// resource. The returned resource has User and Organization populated.
func (s *ResourceService) CreateResource(input CreateInput, userID uint, orgID *uint) (*models.NomadResource, error) {
	input.Version = strings.TrimSpace(input.Version)
	if err := validateCreateInput(input); err != nil {
		return nil, err
	}
	tagNames, err := normaliseTags(input.Tags)
	if err != nil {
		return nil, err
	}

	var org *models.Organization
	if orgID != nil {
		var o models.Organization
		if err := s.db.Limit(1).Find(&o, *orgID).Error; err != nil {
			return nil, fmt.Errorf("could not load organization: %w", err)
		} else if o.ID == 0 {
			return nil, ErrOrgNotFound
		}
		org = &o

		var members int64
		if err := s.db.Model(&models.Membership{}).Where(
			"user_id = ? AND organization_id = ? AND role IN ('member','owner')",
			userID, *orgID,
		).Count(&members).Error; err != nil {
			return nil, fmt.Errorf("could not check membership: %w", err)
		}
		if members == 0 {
			return nil, ErrNotOrgMember
		}
	}

	license := input.License
	if license == "" {
		license = s.RepositoryLicense(input.RepositoryURL)
	}

	secret, err := s.GenerateWebhookSecret()
	if err != nil {
		return nil, fmt.Errorf("could not generate webhook secret: %w", err)
	}

	resource := models.NomadResource{
		Name:           input.Name,
		Type:           models.ResourceType(input.Type),
		Description:    input.Description,
		License:        license,
		RepositoryURL:  input.RepositoryURL,
		FilePath:       input.FilePath,
		WebhookSecret:  secret,
		UserID:         userID,
		OrganizationID: orgID,
		Versions:       []models.ResourceVersion{{Version: input.Version}},
	}

	// The duplicate check, the purge of soft-deleted holders of the name and
	// the insert share one transaction: a failed insert restores the purged
	// rows. A unique violation is reported as a duplicate. idx_user_res_name
	// only covers part of the namespace rules (NULL organization_id values are
	// distinct), so the live check is the main guard.
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if orgID != nil {
			// Share lock: conflicts with the row lock of DeleteOrg, so the
			// organisation cannot be deleted under this insert.
			var o models.Organization
			if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Limit(1).Find(&o, *orgID).Error; err != nil {
				return fmt.Errorf("could not lock organization: %w", err)
			}
			if o.ID == 0 {
				return ErrOrgNotFound
			}
		}
		var dups int64
		if err := namespaceNameScope(tx.Model(&models.NomadResource{}), input.Name, userID, orgID).Count(&dups).Error; err != nil {
			return fmt.Errorf("could not check for duplicates: %w", err)
		}
		if dups > 0 {
			return ErrDuplicateName
		}
		if err := purgeDeletedName(tx, input.Name, userID, orgID); err != nil {
			return err
		}
		tags, err := (&ResourceService{db: tx}).resolveTags(tagNames)
		if err != nil {
			return err
		}
		resource.Tags = tags
		if err := tx.Create(&resource).Error; err != nil {
			if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == pgUniqueViolationSQL {
				return ErrDuplicateName
			}
			return fmt.Errorf("could not create resource: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	var user models.User
	if err := s.db.First(&user, userID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("could not load user: %w", err)
	}
	resource.User = user
	if org != nil {
		resource.Organization = *org
	}
	return &resource, nil
}
