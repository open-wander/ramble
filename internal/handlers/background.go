package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/gofiber/fiber/v2"
	"golang.org/x/sync/errgroup"
	"rmbl/internal/database"
	"rmbl/internal/models"
	"rmbl/internal/services/logger"
	"rmbl/internal/services/resource"
)

// isPermanentError determines if an error should stop retries immediately
func isPermanentError(err error) bool {
	if err == nil {
		return false
	}
	var notFound *fileNotFoundError
	if errors.As(err, &notFound) || errors.Is(err, errUnsupportedHost) {
		return true
	}

	errStr := strings.ToLower(err.Error())

	// HTTP status codes that are permanent
	if strings.Contains(errStr, "404") || strings.Contains(errStr, "not found") {
		return true
	}
	if strings.Contains(errStr, "403") || strings.Contains(errStr, "forbidden") {
		return true
	}
	if strings.Contains(errStr, "401") || strings.Contains(errStr, "unauthorized") {
		return true
	}

	// Security/validation errors that won't be fixed by retrying
	if strings.Contains(errStr, "ssrf") || strings.Contains(errStr, "blocked") {
		return true
	}
	if strings.Contains(errStr, "invalid url") || strings.Contains(errStr, "malformed") {
		return true
	}

	return false
}

// stripURLUserinfo removes any user:password@ or token@ from a URL so it is
// safe to log. Unparseable input yields a placeholder, never the raw string.
func stripURLUserinfo(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return "[unparseable url]"
	}
	u.User = nil
	return u.String()
}

// jobFilePath is the job file to fetch: the resource's file path, or
// <name>.nomad.hcl when it has none.
func jobFilePath(name, filePath string) string {
	if filePath != "" {
		return filePath
	}
	if strings.HasSuffix(name, ".nomad.hcl") {
		return name
	}
	return name + ".nomad.hcl"
}

// failureLevel is WARN for a permanent failure, which comes from the
// repository or the resource's settings (a missing file, an unsupported host),
// and ERROR for one that persisted through the retries.
func failureLevel(err error) slog.Level {
	if isPermanentError(err) {
		return slog.LevelWarn
	}
	return slog.LevelError
}

// downloadFileWithRetry wraps downloadFileAt with exponential backoff retry
// logic. ref is the version tag to try before the default branches; empty
// means the default branches only.
func downloadFileWithRetry(ctx context.Context, repoURL, fileName, ref string) (string, error) {
	log := logger.FromContextOr(ctx, logger.Log).With(
		slog.String("repo_url", stripURLUserinfo(repoURL)),
		slog.String("file_name", fileName),
	)

	// Configure exponential backoff
	expBackoff := backoff.NewExponentialBackOff()
	expBackoff.InitialInterval = 1 * time.Second
	expBackoff.Multiplier = 5.0
	expBackoff.MaxInterval = 15 * time.Second
	expBackoff.MaxElapsedTime = 30 * time.Second
	expBackoff.RandomizationFactor = 0.5

	// Limit to 3 attempts with context cancellation
	b := backoff.WithMaxRetries(expBackoff, 3)
	b = backoff.WithContext(b, ctx)

	var result string
	var lastErr error
	attempt := 0

	operation := func() error {
		attempt++
		log.Debug("download.attempt", slog.Int("attempt", attempt))

		content, err := downloadFileAt(repoURL, fileName, ref)
		if err != nil {
			lastErr = err

			if isPermanentError(err) {
				log.Warn("download.permanent_error", logger.Err(err), slog.Int("attempt", attempt))
				return backoff.Permanent(err)
			}

			log.Warn("download.transient_error", logger.Err(err), slog.Int("attempt", attempt))
			return err
		}

		result = content
		if attempt > 1 {
			log.Info("download.retry_succeeded", slog.Int("total_attempts", attempt))
		}
		return nil
	}

	err := backoff.Retry(operation, b)
	if err != nil {
		log.Log(ctx, failureLevel(lastErr), "download.failed", logger.Err(err), slog.Int("total_attempts", attempt))
		return "", lastErr
	}

	return result, nil
}

// detachedLogCtx returns a context carrying the request's logger (and so its
// request_id) for a goroutine that outlives the request.
// It is rebuilt on context.Background() so request cancellation never reaches
// the goroutine, and it never captures c.
func detachedLogCtx(c *fiber.Ctx) context.Context {
	return logger.WithContext(context.Background(), logger.FromContext(c.UserContext()))
}

// fetchVersionHook, when set by tests, runs inside fetchVersionContent after the
// fetching status is written. Nil in production.
var fetchVersionHook func()

// fetchVersionContent handles the complete lifecycle of fetching resource version content
// This function is spawned as a goroutine and handles all file downloads for a version
// ctx carries the logger of the request that triggered the fetch (see
// detachedLogCtx); with none, the global logger is used.
func fetchVersionContent(ctx context.Context, resID uint, versionStr, repoURL, resType, resName, filePath string) {
	fetchVersion(ctx, resID, versionStr, repoURL, resType, resName, filePath, descriptionFillEmpty)
}

// fetchVersion is fetchVersionContent with the description mode chosen by the
// caller: a webhook's new tag replaces the description, everything else only
// fills an empty one.
func fetchVersion(ctx context.Context, resID uint, versionStr, repoURL, resType, resName, filePath string, descMode descriptionMode) {
	log := logger.FromContextOr(ctx, logger.Log).With(
		slog.String("operation", "version_fetch"),
		slog.Uint64("resource_id", uint64(resID)),
		slog.String("version", versionStr),
	)

	// Catch panics to ensure we always record failures
	defer func() {
		if r := recover(); r != nil {
			log.Error("version_fetch.panic", slog.Any("panic", r))

			// Persist panic as failure
			if err := resource.Service.WithContext(ctx).RecordFetchFailed(resID, versionStr, fmt.Sprintf("panic: %v", r)); err != nil {
				log.Error("version_fetch.panic_record_failed", logger.Err(err))
			}
		}
	}()

	startTime := time.Now()

	// Set status to fetching
	now := time.Now()
	database.DB.WithContext(ctx).Model(&models.ResourceVersion{}).
		Where("resource_id = ? AND version = ?", resID, versionStr).
		Updates(map[string]any{
			"fetch_status":     models.FetchStatusFetching,
			"fetch_started_at": now,
		})

	if fetchVersionHook != nil {
		fetchVersionHook()
	}

	// Use errgroup for parallel file downloads
	g, gctx := errgroup.WithContext(ctx)

	var readme, content, variablesJSON string
	var readmeErr, contentErr, varsErr error

	// Download README (non-fatal if fails)
	g.Go(func() error {
		var err error
		readme, err = downloadFileWithRetry(gctx, repoURL, "README.md", versionStr)
		readmeErr = err
		return nil // Don't fail the group for README
	})

	// Download content file (fatal if fails)
	g.Go(func() error {
		var err error
		if resType == string(models.ResourceTypeJob) {
			content, err = downloadFileWithRetry(gctx, repoURL, jobFilePath(resName, filePath), versionStr)
			contentErr = err
			var notFound *fileNotFoundError
			if filePath == "" && errors.As(err, &notFound) {
				return fmt.Errorf("failed to fetch job file: %w; if the job file has another name, set Job File Path in the job's settings", err)
			}
			if err != nil {
				return fmt.Errorf("failed to fetch job file: %w", err)
			}
		} else if resType == string(models.ResourceTypePack) {
			content, err = downloadFileWithRetry(gctx, repoURL, "metadata.hcl", versionStr)
			contentErr = err
			if err != nil {
				return fmt.Errorf("failed to fetch metadata.hcl: %w", err)
			}
		}
		return nil
	})

	// Download variables for pack type (non-fatal if fails)
	if resType == string(models.ResourceTypePack) {
		g.Go(func() error {
			varsContent, err := downloadFileWithRetry(gctx, repoURL, "variables.hcl", versionStr)
			varsErr = err
			if err == nil && varsContent != "" {
				if vars, err := parsePackVariables(varsContent); err == nil {
					if b, err := json.Marshal(vars); err == nil {
						variablesJSON = string(b)
					}
				}
			}
			return nil // Don't fail the group for variables
		})
	}

	// Wait for all downloads to complete
	waitErr := g.Wait()

	var packMetadata string
	if resType == string(models.ResourceTypePack) {
		packMetadata = content
	}
	syncDescription(ctx, log, resID, resType, packMetadata, repoURL, descMode)

	if err := waitErr; err != nil {
		// Primary content failed
		duration := time.Since(startTime)
		log.Log(ctx, failureLevel(err), "version_fetch.failed",
			logger.Err(err),
			slog.Float64("duration", float64(duration)/float64(time.Millisecond)))

		if recErr := resource.Service.WithContext(ctx).RecordFetchFailed(resID, versionStr, err.Error()); recErr != nil {
			log.Error("version_fetch.failure_record_failed", logger.Err(recErr))
		}
		return
	}

	// Success - update with all fetched content
	duration := time.Since(startTime)
	log.Info("version_fetch.completed",
		slog.Float64("duration", float64(duration)/float64(time.Millisecond)),
		slog.Bool("readme_fetched", readmeErr == nil),
		slog.Bool("content_fetched", contentErr == nil),
		slog.Bool("variables_fetched", varsErr == nil))

	now = time.Now()
	database.DB.WithContext(ctx).Model(&models.ResourceVersion{}).
		Where("resource_id = ? AND version = ?", resID, versionStr).
		Updates(map[string]any{
			"readme":             readme,
			"content":            content,
			"variables":          variablesJSON,
			"fetch_status":       models.FetchStatusCompleted,
			"fetch_error":        "",
			"fetch_completed_at": now,
		})
}
