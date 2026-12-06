package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/open-wander/updates/updatecheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/database"
	"rmbl/internal/models"
	"rmbl/internal/rambleupdate"
	"rmbl/internal/testutil/logtest"
)

func newTestMaintenance(purge func(context.Context, time.Time) (int64, error), buf *bytes.Buffer) *maintenance {
	log := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return &maintenance{
		log: log, now: time.Now, purgeAuditLogs: purge,
		eraseUsers: func(context.Context) (int64, error) { return 0, nil },
	}
}

func TestMaintenanceRunLogging(t *testing.T) {
	tests := []struct {
		name    string
		count   int64
		err     error
		wantMsg string
		wantLvl string
	}{
		{name: "rows deleted", count: 7, wantMsg: "audit.purged", wantLvl: "INFO"},
		{name: "nothing deleted"},
		{name: "failure", err: errors.New("boom"), wantMsg: "audit.purge_failed", wantLvl: "WARN"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			m := newTestMaintenance(func(context.Context, time.Time) (int64, error) {
				return tt.count, tt.err
			}, &buf)
			assert.NotPanics(t, func() { _ = m.run(context.Background()) })

			lines := logtest.Lines(t, &buf)
			if tt.wantMsg == "" {
				assert.Empty(t, lines)
				return
			}
			require.Len(t, lines, 1)
			assert.Equal(t, tt.wantMsg, lines[0]["msg"])
			assert.Equal(t, tt.wantLvl, lines[0]["level"])
			if tt.err != nil {
				assert.Equal(t, "boom", lines[0]["error"])
			} else {
				assert.EqualValues(t, tt.count, lines[0]["count"])
			}
		})
	}
}

func TestStartMaintenanceRunsAndStops(t *testing.T) {
	// Retention is not telemetry: the update check switches must not stop it.
	t.Setenv("CI", "1")
	t.Setenv("RAMBLE_NO_UPDATE_CHECK", "1")
	var buf bytes.Buffer
	called := make(chan struct{}, 4)
	m := newTestMaintenance(func(context.Context, time.Time) (int64, error) {
		called <- struct{}{}
		return 0, nil
	}, &buf)

	ctx := t.Context()
	tick := make(chan time.Time)
	startMaintenance(ctx, m, func(time.Duration) <-chan time.Time { return tick })

	select {
	case tick <- time.Now():
	case <-time.After(5 * time.Second):
		t.Fatal("maintenance did not wait for its first delay")
	}
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("maintenance did not run")
	}
}

func TestStartBackgroundJobs(t *testing.T) {
	tests := []struct {
		name      string
		ci        string
		noCheck   string
		wantCheck bool
	}{
		{"enabled", "", "", true},
		{"CI", "1", "", false},
		{"update check off", "", "1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hermetic(t)
			t.Setenv(rambleupdate.EnvNoUsageID, "1")
			t.Setenv("CI", tt.ci)
			t.Setenv("RAMBLE_NO_UPDATE_CHECK", tt.noCheck)

			var buf bytes.Buffer
			f := newFakeService(productFile("0.5.0"))
			u := newUpdateChecker(nil, "0.5.0", debugLogger(&buf))
			f.attach(t, u)
			purged := make(chan struct{}, 4)
			m := newTestMaintenance(func(context.Context, time.Time) (int64, error) {
				purged <- struct{}{}
				return 0, nil
			}, &buf)

			// Both jobs wait on the same tick channel, and a job that has run
			// waits on it again, so ticks are sent until the test ends.
			ctx := t.Context()
			tick := make(chan time.Time)
			startBackgroundJobs(ctx, u, m, updatecheck.Options{
				Rand:  func(int64) int64 { return 0 },
				After: func(time.Duration) <-chan time.Time { return tick },
			})
			go func() {
				for {
					select {
					case tick <- time.Now():
					case <-ctx.Done():
						return
					}
				}
			}()

			select {
			case <-purged:
			case <-time.After(5 * time.Second):
				t.Fatal("maintenance did not run")
			}
			if tt.wantCheck {
				assert.Eventually(t, func() bool { return f.hits.Load() > 0 }, 5*time.Second, 5*time.Millisecond)
			} else {
				assert.Zero(t, f.hits.Load())
			}
		})
	}
}

func TestMaintenanceRunErasure(t *testing.T) {
	tests := []struct {
		name     string
		purgeErr error
		count    int64
		eraseErr error
		want     []string
	}{
		{name: "erased", count: 3, want: []string{"user.erased"}},
		{name: "nothing erased"},
		{name: "erase fails", eraseErr: errors.New("boom"), want: []string{"user.erase_failed"}},
		{name: "purge fails, erase still runs", purgeErr: errors.New("p"), count: 2, want: []string{"audit.purge_failed", "user.erased"}},
		{name: "both fail", purgeErr: errors.New("p"), eraseErr: errors.New("e"), want: []string{"audit.purge_failed", "user.erase_failed"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			m := newTestMaintenance(func(context.Context, time.Time) (int64, error) { return 0, tt.purgeErr }, &buf)
			ran := false
			m.eraseUsers = func(context.Context) (int64, error) {
				ran = true
				return tt.count, tt.eraseErr
			}
			err := m.run(context.Background())
			assert.True(t, ran)
			if tt.purgeErr != nil || tt.eraseErr != nil {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}

			var msgs []string
			for _, l := range logtest.Lines(t, &buf) {
				msgs = append(msgs, l["msg"].(string))
				if l["msg"] == "user.erased" {
					assert.Equal(t, "INFO", l["level"])
					assert.EqualValues(t, tt.count, l["count"])
				}
				if l["msg"] == "user.erase_failed" {
					assert.Equal(t, "WARN", l["level"])
				}
			}
			assert.Equal(t, tt.want, msgs)
		})
	}
}

func TestNewMaintenanceUsesDatabase(t *testing.T) {
	origDB := database.DB
	t.Cleanup(func() { database.DB = origDB })
	db, cleanup := database.SetupTestDB()
	t.Cleanup(cleanup)

	now := time.Now()
	require.NoError(t, db.Create(&[]models.AuditLog{
		{Action: "old", CreatedAt: now.AddDate(-1, 0, -1)},
		{Action: "recent", CreatedAt: now.AddDate(0, -11, 0)},
	}).Error)
	dead := models.User{Username: "gone", Email: "gone@example.com", PasswordHash: "hash"}
	require.NoError(t, db.Create(&dead).Error)
	require.NoError(t, db.Delete(&dead).Error)

	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	require.NoError(t, newMaintenance(db, log).run(context.Background()))

	var left []string
	require.NoError(t, db.Model(&models.AuditLog{}).Pluck("action", &left).Error)
	assert.Equal(t, []string{"recent"}, left)

	var got models.User
	require.NoError(t, db.Unscoped().First(&got, dead.ID).Error)
	assert.NotContains(t, got.Email, "@")
	assert.Empty(t, got.PasswordHash)
}
