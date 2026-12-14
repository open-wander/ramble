package server

import (
	"context"
	"log/slog"
	"runtime"

	"github.com/open-wander/updates/updatecheck"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"

	"rmbl/internal/models"
	"rmbl/internal/rambleupdate"
	"rmbl/internal/services/logger"
)

// installationRowID is the fixed primary key of the single installations row.
// A fixed key is what lets concurrent replicas race on the insert safely.
const installationRowID = 1

// serverInstanceID returns the deployment's shared instance ID, creating it on
// first use. It returns "" when the user opted out, without touching the
// database.
//
// The insert ignores conflicts and the row is read back, so replicas starting
// together all end up with the value that won, never their own candidate. A
// stored value that is not a valid ID is reported as "" and left alone: the
// replicas keep agreeing, and an operator can delete the row to reset it.
//
// The queries use a silent session logger. A failure here is expected to be
// invisible; the check reports at most one debug line.
func serverInstanceID(ctx context.Context, db *gorm.DB) (string, error) {
	if rambleupdate.UsageIDDisabled() {
		return "", nil
	}
	id, err := rambleupdate.NewInstanceID()
	if err != nil {
		return "", err
	}
	tx := db.Session(&gorm.Session{Logger: gormlogger.Discard}).WithContext(ctx)
	err = tx.Clauses(clause.OnConflict{DoNothing: true}).
		Create(&models.Installation{ID: installationRowID, InstanceID: id}).Error
	if err != nil {
		return "", err
	}
	var inst models.Installation
	if err := tx.Take(&inst, installationRowID).Error; err != nil {
		return "", err
	}
	if !rambleupdate.ValidInstanceID(inst.InstanceID) {
		return "", nil
	}
	return inst.InstanceID, nil
}

type updateChecker struct {
	client  *updatecheck.Client
	db      *gorm.DB
	version string
	log     *slog.Logger
}

func newUpdateChecker(db *gorm.DB, version string, log *slog.Logger) *updateChecker {
	return &updateChecker{
		client:  rambleupdate.NewClient(version),
		db:      db,
		version: version,
		log:     log,
	}
}

// check asks the update service about this version and logs what it finds. A
// failure of any kind produces one debug line, so an air-gapped deployment
// stays quiet at the default level.
func (u *updateChecker) check(ctx context.Context) error {
	// Without an ID the check still runs; it just is not counted.
	id, _ := serverInstanceID(ctx, u.db)

	body, err := rambleupdate.BuildCheckBody(u.version, runtime.GOOS, runtime.GOARCH, rambleupdate.RoleServer, id)
	if err != nil {
		return u.fail(ctx, err)
	}
	f, err := u.client.CheckProduct(ctx, rambleupdate.Product, body)
	if err != nil {
		return u.fail(ctx, err)
	}
	r, err := updatecheck.Evaluate(f, u.version, rambleupdate.RoleServer)
	if err != nil {
		return u.fail(ctx, err)
	}
	if r.UpdateAvailable {
		_, fields := updatecheck.AvailableMessage(r)
		u.log.LogAttrs(ctx, slog.LevelInfo, "update.available", fieldAttrs(fields)...)
	}
	for _, n := range r.Notices {
		_, fields := updatecheck.SecurityMessage(r.Running, n)
		u.log.LogAttrs(ctx, slog.LevelWarn, "update.security", fieldAttrs(fields)...)
	}
	return nil
}

func (u *updateChecker) fail(ctx context.Context, err error) error {
	u.log.LogAttrs(ctx, slog.LevelDebug, "update.check_failed", logger.Err(err))
	return err
}

func fieldAttrs(fields []updatecheck.Field) []slog.Attr {
	attrs := make([]slog.Attr, 0, len(fields))
	for _, f := range fields {
		attrs = append(attrs, slog.String(f.Key, f.Value))
	}
	return attrs
}

// startUpdateCheck runs the periodic check in the background. The gating is
// done here, before the goroutine, so a disabled or development build makes
// no request and starts nothing. It reports whether the goroutine started.
func startUpdateCheck(ctx context.Context, u *updateChecker, opts updatecheck.Options) bool {
	if updatecheck.Disabled(rambleupdate.Product, nil) || !rambleupdate.ValidVersion(u.version) {
		return false
	}
	go updatecheck.Run(ctx, reportPanics(u.log, "update_check", u.check), opts)
	return true
}
