package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	sentry "github.com/getsentry/sentry-go"
	"github.com/open-wander/updates/updatecheck"
	"gorm.io/gorm"

	"rmbl/internal/services/logger"
	"rmbl/internal/services/privacy"
)

// maintenance is the daily housekeeping job. Unlike the update check it is
// never disabled: retention is a promise to users, not telemetry.
type maintenance struct {
	log            *slog.Logger
	now            func() time.Time
	purgeAuditLogs func(ctx context.Context, now time.Time) (int64, error)
	eraseUsers     func(ctx context.Context) (int64, error)
}

func newMaintenance(db *gorm.DB, log *slog.Logger) *maintenance {
	return &maintenance{
		log: log,
		now: time.Now,
		purgeAuditLogs: func(ctx context.Context, now time.Time) (int64, error) {
			return privacy.PurgeAuditLogs(ctx, db, now)
		},
		eraseUsers: func(ctx context.Context) (int64, error) {
			return privacy.EraseDeletedUsers(ctx, db)
		},
	}
}

// run performs one pass. Each step is attempted even when the other failed;
// failures are logged and joined into the returned error, never fatal.
func (m *maintenance) run(ctx context.Context) error {
	var errs []error

	n, err := m.purgeAuditLogs(ctx, m.now())
	if err != nil {
		m.log.LogAttrs(ctx, slog.LevelWarn, "audit.purge_failed", logger.Err(err))
		errs = append(errs, err)
	} else if n > 0 {
		m.log.LogAttrs(ctx, slog.LevelInfo, "audit.purged", slog.Int64("count", n))
	}

	n, err = m.eraseUsers(ctx)
	if err != nil {
		m.log.LogAttrs(ctx, slog.LevelWarn, "user.erase_failed", logger.Err(err))
		errs = append(errs, err)
	}
	if n > 0 {
		m.log.LogAttrs(ctx, slog.LevelInfo, "user.erased", slog.Int64("count", n))
	}
	return errors.Join(errs...)
}

// startMaintenance runs the job in the background: first within seconds of
// start, then about daily. after is injectable for tests; nil uses time.After.
func startMaintenance(ctx context.Context, m *maintenance, after func(time.Duration) <-chan time.Time) {
	go updatecheck.Run(ctx, reportPanics(m.log, "maintenance", m.run), updatecheck.Options{After: after})
}

// startBackgroundJobs starts the update check and the maintenance job. Only
// the update check honours its switches; maintenance always starts.
func startBackgroundJobs(ctx context.Context, u *updateChecker, m *maintenance, opts updatecheck.Options) {
	startUpdateCheck(ctx, u, opts)
	startMaintenance(ctx, m, opts.After)
}

// reportPanics logs and reports a panic in a background job. updatecheck.Run
// recovers panics itself but drops them silently.
func reportPanics(l *slog.Logger, job string, f func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) (err error) {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			l.LogAttrs(ctx, slog.LevelError, "job.panic",
				slog.String("job", job),
				slog.String("panic", fmt.Sprint(r)),
				slog.String("stack", string(debug.Stack())))
			if hub := sentry.CurrentHub(); hub.Client() != nil {
				hub.Recover(r)
			}
			err = fmt.Errorf("%s: panic: %v", job, r)
		}()
		return f(ctx)
	}
}
