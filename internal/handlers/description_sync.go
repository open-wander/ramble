package handlers

import (
	"context"
	"log/slog"
	"strings"

	"rmbl/internal/database"
	"rmbl/internal/models"
	"rmbl/internal/services/logger"
)

// descriptionMode says what a version fetch does with the resource's
// description.
type descriptionMode int

const (
	// descriptionFillEmpty sets the description only when it is empty.
	descriptionFillEmpty descriptionMode = iota
	// descriptionReplace sets it whenever the repository has one. Used for a
	// new tag delivered by a webhook, so a release carries the repository's
	// current description.
	descriptionReplace
)

// maxSyncedDescription caps a description taken from a repository.
const maxSyncedDescription = 1000

// repoDescription returns the repository's description from the GitHub or
// GitLab API. It is a variable so tests can avoid the network.
var repoDescription = func(repoURL string) (string, error) {
	switch {
	case strings.Contains(repoURL, "github.com"):
		repo, err := fetchGitHubMetadata(repoURL, "")
		if err != nil {
			return "", err
		}
		return repo.Description, nil
	case strings.Contains(repoURL, "gitlab.com"):
		repo, err := fetchGitLabMetadata(repoURL, "")
		if err != nil {
			return "", err
		}
		return repo.Description, nil
	}
	return "", errUnsupportedHost
}

// sourceDescription is the description a resource should carry: a pack's
// metadata.hcl description, else the repository's.
func sourceDescription(resType, packMetadata, repoURL string) (string, error) {
	if resType == string(models.ResourceTypePack) && packMetadata != "" {
		if meta, err := parsePackMetadata(packMetadata); err == nil {
			if d := strings.TrimSpace(meta.Pack.Description); d != "" {
				return d, nil
			}
		}
	}
	d, err := repoDescription(repoURL)
	return strings.TrimSpace(d), err
}

// syncDescription updates the resource's description from its source. An
// empty source never clears a description. With descriptionFillEmpty the
// update only applies to an empty description, checked in the UPDATE itself
// so an owner's concurrent edit is not overwritten.
func syncDescription(ctx context.Context, log *slog.Logger, resID uint, resType, packMetadata, repoURL string, mode descriptionMode) {
	if repoURL == "" {
		return
	}
	desc, err := sourceDescription(resType, packMetadata, repoURL)
	if err != nil {
		log.Warn("description.fetch_failed", logger.Err(err))
		return
	}
	if desc == "" {
		return
	}
	if r := []rune(desc); len(r) > maxSyncedDescription {
		desc = string(r[:maxSyncedDescription])
	}

	q := database.DB.WithContext(ctx).Model(&models.NomadResource{}).Where("id = ?", resID)
	if mode == descriptionFillEmpty {
		q = q.Where("description IS NULL OR description = ''")
	} else {
		q = q.Where("description IS DISTINCT FROM ?", desc)
	}
	res := q.Update("description", desc)
	if res.Error != nil {
		log.Error("description.update_failed", logger.Err(res.Error))
		return
	}
	if res.RowsAffected > 0 {
		log.Info("description.updated", slog.Bool("replaced", mode == descriptionReplace))
	}
}
