package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-wander/updates/updatecheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	postgresDriver "gorm.io/driver/postgres"
	"gorm.io/gorm"

	"rmbl/internal/database"
	"rmbl/internal/models"
	"rmbl/internal/rambleupdate"
	"rmbl/internal/services/logger"
	"rmbl/internal/testutil/logtest"
)

const (
	advServer = `{"id":"GHSA-4gq7-wp5h-hv75","introduced":"0.1.0","fixed":"0.9.0","severity":"high","components":["server"],"url":"https://github.com/open-wander/ramble/security/advisories/GHSA-4gq7-wp5h-hv75"}`
	advNoFix  = `{"id":"GHSA-2wcj-fvx5-m238","introduced":"0.1.0","severity":"low","components":["server","cli"],"url":"https://github.com/open-wander/ramble/security/advisories/GHSA-2wcj-fvx5-m238"}`
	advCLI    = `{"id":"GHSA-pq9v-vf2c-25hw","introduced":"0.1.0","fixed":"0.9.0","severity":"high","components":["cli"],"url":"https://github.com/open-wander/ramble/security/advisories/GHSA-pq9v-vf2c-25hw"}`
)

func productFile(latest string, advisories ...string) string {
	return `{"product":"ramble","latest":"` + latest + `","release_notes_url":"https://github.com/open-wander/ramble/releases/tag/v0.6.0","advisories":[` + strings.Join(advisories, ",") + `]}`
}

// fakeService is a TLS update service that records requests.
type fakeService struct {
	hits   atomic.Int32
	mu     sync.Mutex
	bodies []string
	status int
	ctype  string
	reply  string
}

func newFakeService(reply string) *fakeService {
	return &fakeService{status: http.StatusOK, ctype: "application/json", reply: reply}
}

func (f *fakeService) attach(t *testing.T, u *updateChecker) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.bodies = append(f.bodies, string(b))
		f.mu.Unlock()
		w.Header().Set("Content-Type", f.ctype)
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, f.reply)
	}))
	t.Cleanup(srv.Close)
	u.client.BaseURL = srv.URL
	u.client.HTTPClient = srv.Client()
}

func (f *fakeService) lastBody(t *testing.T) map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(t, f.bodies)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(f.bodies[len(f.bodies)-1]), &m))
	return m
}

// debugLogger captures every level so tests can assert on debug lines too.
func debugLogger(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func newTestChecker(t *testing.T, db *gorm.DB, f *fakeService, buf *bytes.Buffer) *updateChecker {
	t.Helper()
	u := newUpdateChecker(db, "0.5.0", debugLogger(buf))
	f.attach(t, u)
	return u
}

// hermetic clears the variables that would switch the check off, so tests that
// expect a request pass in CI, where CI is set.
func hermetic(t *testing.T) {
	t.Helper()
	t.Setenv("CI", "")
	t.Setenv("RAMBLE_NO_UPDATE_CHECK", "")
	t.Setenv(rambleupdate.EnvNoUsageID, "")
}

func TestUpdateCheckOutcomes(t *testing.T) {
	hermetic(t)
	t.Setenv(rambleupdate.EnvNoUsageID, "1") // no database needed

	tests := []struct {
		name     string
		reply    string
		status   int
		ctype    string
		wantMsgs []string
		wantLvls []string
	}{
		{"newer latest", productFile("0.6.0"), 0, "", []string{"update.available"}, []string{"INFO"}},
		{"current version", productFile("0.5.0"), 0, "", nil, nil},
		{"cli advisory only", productFile("0.5.0", advCLI), 0, "", nil, nil},
		{"two advisories", productFile("0.5.0", advServer, advNoFix), 0, "", []string{"update.security", "update.security"}, []string{"WARN", "WARN"}},
		{"server error", "", 500, "", []string{"update.check_failed"}, []string{"DEBUG"}},
		{"invalid json", "{", 0, "", []string{"update.check_failed"}, []string{"DEBUG"}},
		{"wrong content type", productFile("0.6.0"), 0, "text/plain", []string{"update.check_failed"}, []string{"DEBUG"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			f := newFakeService(tt.reply)
			if tt.status != 0 {
				f.status = tt.status
			}
			if tt.ctype != "" {
				f.ctype = tt.ctype
			}
			u := newTestChecker(t, nil, f, &buf)
			_ = u.check(context.Background())

			var msgs, lvls []string
			for _, l := range logtest.Lines(t, &buf) {
				msgs = append(msgs, l["msg"].(string))
				lvls = append(lvls, l["level"].(string))
			}
			assert.Equal(t, tt.wantMsgs, msgs)
			assert.Equal(t, tt.wantLvls, lvls)
			assert.Equal(t, "server", f.lastBody(t)["role"])
			assert.NotContains(t, f.lastBody(t), "instance_id")
		})
	}
}

func TestUpdateCheckFields(t *testing.T) {
	hermetic(t)
	t.Setenv(rambleupdate.EnvNoUsageID, "1")

	t.Run("available", func(t *testing.T) {
		var buf bytes.Buffer
		u := newTestChecker(t, nil, newFakeService(productFile("0.6.0")), &buf)
		require.NoError(t, u.check(context.Background()))
		line := logtest.Find(t, &buf, "update.available")
		require.NotNil(t, line)
		assert.Equal(t, map[string]any{
			"time": line["time"], "level": "INFO", "msg": "update.available",
			"running": "0.5.0", "latest": "0.6.0", "release_notes_url": "https://github.com/open-wander/ramble/releases/tag/v0.6.0",
		}, line)
	})

	t.Run("security in file order", func(t *testing.T) {
		var buf bytes.Buffer
		u := newTestChecker(t, nil, newFakeService(productFile("0.5.0", advServer, advNoFix)), &buf)
		require.NoError(t, u.check(context.Background()))
		lines := logtest.Lines(t, &buf)
		require.Len(t, lines, 2)
		for i, want := range []map[string]any{
			{"running": "0.5.0", "id": "GHSA-4gq7-wp5h-hv75", "severity": "high", "fixed": "0.9.0", "url": "https://github.com/open-wander/ramble/security/advisories/GHSA-4gq7-wp5h-hv75"},
			{"running": "0.5.0", "id": "GHSA-2wcj-fvx5-m238", "severity": "low", "fixed": "none", "url": "https://github.com/open-wander/ramble/security/advisories/GHSA-2wcj-fvx5-m238"},
		} {
			want["time"], want["level"], want["msg"] = lines[i]["time"], "WARN", "update.security"
			assert.Equal(t, want, lines[i])
		}
	})
}

func TestFieldAttrsKeepOrder(t *testing.T) {
	attrs := fieldAttrs([]updatecheck.Field{{Key: "b", Value: "1"}, {Key: "a", Value: "2"}})
	require.Len(t, attrs, 2)
	assert.Equal(t, "b", attrs[0].Key)
	assert.Equal(t, "a", attrs[1].Key)
}

func TestStartUpdateCheck(t *testing.T) {
	tests := []struct {
		name    string
		ci      string
		noCheck string
		version string
		want    bool
	}{
		{"enabled", "", "", "0.5.0", true},
		{"CI", "1", "", "0.5.0", false},
		{"opt-out", "", "1", "0.5.0", false},
		{"dev build", "", "", "dev", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hermetic(t)
			t.Setenv(rambleupdate.EnvNoUsageID, "1")
			t.Setenv("CI", tt.ci)
			t.Setenv("RAMBLE_NO_UPDATE_CHECK", tt.noCheck)

			var buf bytes.Buffer
			f := newFakeService(productFile("0.5.0"))
			u := newUpdateChecker(nil, tt.version, debugLogger(&buf))
			f.attach(t, u)

			tick := make(chan time.Time)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			opts := updatecheck.Options{
				Rand:  func(int64) int64 { return 0 },
				After: func(time.Duration) <-chan time.Time { return tick },
			}
			require.Equal(t, tt.want, startUpdateCheck(ctx, u, opts))
			if !tt.want {
				assert.Zero(t, f.hits.Load())
				return
			}
			tick <- time.Now() // one tick, one request
			assert.Eventually(t, func() bool { return f.hits.Load() == 1 }, 5*time.Second, 5*time.Millisecond)
		})
	}
}

func TestUpdateCheckInstanceID(t *testing.T) {
	hermetic(t)
	origDB := database.DB
	t.Cleanup(func() { database.DB = origDB })
	db, cleanup := database.SetupTestDB()
	t.Cleanup(cleanup)
	ctx := context.Background()

	reset := func(t *testing.T) {
		t.Helper()
		require.NoError(t, db.Exec(`DELETE FROM installations`).Error)
	}
	count := func(t *testing.T) int64 {
		t.Helper()
		var n int64
		require.NoError(t, db.Model(&models.Installation{}).Count(&n).Error)
		return n
	}

	t.Run("first call inserts and later calls agree", func(t *testing.T) {
		reset(t)
		a, err := serverInstanceID(ctx, db)
		require.NoError(t, err)
		assert.True(t, rambleupdate.ValidInstanceID(a))
		b, err := serverInstanceID(ctx, db)
		require.NoError(t, err)
		assert.Equal(t, a, b)
		assert.EqualValues(t, 1, count(t))
	})

	t.Run("another connection reads the same value", func(t *testing.T) {
		reset(t)
		a, err := serverInstanceID(ctx, db)
		require.NoError(t, err)
		db2, err := gorm.Open(postgresDriver.Open(db.Dialector.(*postgresDriver.Dialector).DSN))
		require.NoError(t, err)
		sqlDB, err := db2.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlDB.Close() })
		b, err := serverInstanceID(ctx, db2)
		require.NoError(t, err)
		assert.Equal(t, a, b)
	})

	t.Run("concurrent first calls agree", func(t *testing.T) {
		reset(t)
		const n = 8
		ids := make([]string, n)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				<-start
				ids[i], _ = serverInstanceID(ctx, db)
			})
		}
		close(start)
		wg.Wait()
		assert.True(t, rambleupdate.ValidInstanceID(ids[0]))
		for _, id := range ids {
			assert.Equal(t, ids[0], id)
		}
		assert.EqualValues(t, 1, count(t))
	})

	t.Run("opt-out inserts nothing", func(t *testing.T) {
		reset(t)
		t.Setenv(rambleupdate.EnvNoUsageID, "1")
		id, err := serverInstanceID(ctx, db)
		require.NoError(t, err)
		assert.Empty(t, id)
		assert.Zero(t, count(t))
	})

	t.Run("opt-out leaves an existing row alone", func(t *testing.T) {
		reset(t)
		const stored = "0123456789abcdef0123456789abcdef"
		require.NoError(t, db.Create(&models.Installation{ID: 1, InstanceID: stored}).Error)
		t.Setenv(rambleupdate.EnvNoUsageID, "1")
		id, err := serverInstanceID(ctx, db)
		require.NoError(t, err)
		assert.Empty(t, id)
		var inst models.Installation
		require.NoError(t, db.Take(&inst, 1).Error)
		assert.Equal(t, stored, inst.InstanceID)
	})

	t.Run("invalid stored value is reported empty and kept", func(t *testing.T) {
		reset(t)
		require.NoError(t, db.Create(&models.Installation{ID: 1, InstanceID: "not-an-id"}).Error)
		id, err := serverInstanceID(ctx, db)
		require.NoError(t, err)
		assert.Empty(t, id)
		var inst models.Installation
		require.NoError(t, db.Take(&inst, 1).Error)
		assert.Equal(t, "not-an-id", strings.TrimSpace(inst.InstanceID))
	})

	t.Run("check sends the stored ID", func(t *testing.T) {
		reset(t)
		var buf bytes.Buffer
		f := newFakeService(productFile("0.5.0"))
		u := newTestChecker(t, db, f, &buf)
		require.NoError(t, u.check(ctx))
		var inst models.Installation
		require.NoError(t, db.Take(&inst, 1).Error)
		body := f.lastBody(t)
		assert.Equal(t, inst.InstanceID, body["instance_id"])
		assert.Equal(t, "server", body["role"])
		assert.Empty(t, logtest.Lines(t, &buf))
	})

	t.Run("database failure is silent and the check still runs", func(t *testing.T) {
		var buf, global bytes.Buffer
		old := logger.Log
		logger.Log = logger.NewJSON(&global)
		t.Cleanup(func() { logger.Log = old })
		// A search path with no installations table makes the INSERT itself
		// fail, so the project's GORM logger would log db.query_error unless
		// the queries run with a silent session.
		dsn := db.Dialector.(*postgresDriver.Dialector).DSN
		switch {
		case strings.Contains(dsn, "://") && strings.Contains(dsn, "?"):
			dsn += "&search_path=no_such_schema"
		case strings.Contains(dsn, "://"):
			dsn += "?search_path=no_such_schema"
		default:
			dsn += " search_path=no_such_schema"
		}
		broken, err := gorm.Open(postgresDriver.Open(dsn),
			&gorm.Config{Logger: database.NewGormLogger(logger.Log, database.SlowQueryThreshold)})
		require.NoError(t, err)
		brokenSQL, err := broken.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = brokenSQL.Close() })
		f := newFakeService(productFile("0.6.0"))
		u := newTestChecker(t, broken, f, &buf)
		require.NoError(t, u.check(ctx))
		assert.NotContains(t, f.lastBody(t), "instance_id")
		assert.Len(t, logtest.Lines(t, &buf), 1)
		assert.Empty(t, global.String())
	})
}
