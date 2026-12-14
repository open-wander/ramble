package logger

import (
	"bytes"
	"context"
	"errors"
	stdlog "log"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	sentry "github.com/getsentry/sentry-go"
)

type captureTransport struct {
	mu     sync.Mutex
	events []*sentry.Event
}

func (c *captureTransport) Flush(time.Duration) bool              { return true }
func (c *captureTransport) FlushWithContext(context.Context) bool { return true }
func (c *captureTransport) Configure(sentry.ClientOptions)        {}
func (c *captureTransport) Close()                                {}
func (c *captureTransport) SendEvent(e *sentry.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, e)
}

func (c *captureTransport) all() []*sentry.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*sentry.Event(nil), c.events...)
}

// fakeClock is advanced by the test.
type fakeClock struct{ t time.Time }

func (f *fakeClock) now() time.Time { return f.t }

func newCapture(t *testing.T) (*slog.Logger, *captureTransport, *fakeClock, *bytes.Buffer) {
	t.Helper()
	tr := &captureTransport{}
	client, err := sentry.NewClient(sentry.ClientOptions{Transport: tr})
	if err != nil {
		t.Fatal(err)
	}
	hub := sentry.NewHub(client, sentry.NewScope())
	clock := &fakeClock{t: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)}
	var buf bytes.Buffer
	h := newSentryHandler(NewJSON(&buf).Handler(), hub, time.Minute, clock.now)
	return slog.New(h), tr, clock, &buf
}

func TestSentryHandlerSendsOnlyErrors(t *testing.T) {
	l, tr, _, buf := newCapture(t)
	l.Debug("a.debug")
	l.Info("http.request", slog.Int("status", 404))
	l.Warn("audit.purge_failed")
	l.Error("http.panic", slog.String("panic", "x"))
	l.Error("job.panic", slog.String("panic", "x"))
	if n := len(tr.all()); n != 0 {
		t.Fatalf("captured %d events, want 0", n)
	}
	// Every record still reaches the log output.
	if got := strings.Count(buf.String(), "\n"); got != 5 {
		t.Errorf("wrote %d log lines, want 5", got)
	}
}

func TestSentryHandlerEvent(t *testing.T) {
	l, tr, _, buf := newCapture(t)
	l = l.With(slog.String("request_id", "rid-1"))
	l.Error("resource.create_failed",
		Err(errors.New("db down")),
		slog.String("client_ip", "203.0.113.9"),
		slog.Group("req", slog.String("path", "/v1/packs")))

	evs := tr.all()
	if len(evs) != 1 {
		t.Fatalf("captured %d events, want 1", len(evs))
	}
	e := evs[0]
	if e.Message != "resource.create_failed: db down" {
		t.Errorf("Message = %q", e.Message)
	}
	if len(e.Fingerprint) != 1 || e.Fingerprint[0] != "resource.create_failed" {
		t.Errorf("Fingerprint = %v", e.Fingerprint)
	}
	if e.Level != sentry.LevelError {
		t.Errorf("Level = %q", e.Level)
	}
	if e.Tags["request_id"] != "rid-1" {
		t.Errorf("Tags = %v", e.Tags)
	}
	ctx := e.Contexts["log"]
	if ctx["error"] != "db down" || ctx["req.path"] != "/v1/packs" || ctx["request_id"] != "rid-1" {
		t.Errorf("log context = %v", ctx)
	}
	if _, ok := ctx["client_ip"]; ok {
		t.Errorf("client_ip sent to Sentry: %v", ctx)
	}
	// The log line itself is unchanged: client_ip stays in the output.
	if !strings.Contains(buf.String(), `"client_ip":"203.0.113.9"`) {
		t.Errorf("log output lost client_ip: %s", buf.String())
	}
}

func TestSentryHandlerGroups(t *testing.T) {
	l, tr, _, _ := newCapture(t)
	l.WithGroup("job").With(slog.String("name", "maintenance")).WithGroup("step").
		Error("x.failed", slog.String("which", "purge"))
	evs := tr.all()
	if len(evs) != 1 {
		t.Fatalf("captured %d events, want 1", len(evs))
	}
	ctx := evs[0].Contexts["log"]
	if ctx["job.name"] != "maintenance" || ctx["job.step.which"] != "purge" {
		t.Errorf("log context = %v", ctx)
	}
}

func TestSentryHandlerRateLimitsPerMessage(t *testing.T) {
	l, tr, clock, buf := newCapture(t)
	for range 3 {
		l.Error("http.request", slog.Int("status", 500))
	}
	l.Error("org.load_failed")
	if n := len(tr.all()); n != 2 {
		t.Fatalf("captured %d events, want 2 (one per msg)", n)
	}
	clock.t = clock.t.Add(59 * time.Second)
	l.Error("http.request")
	if n := len(tr.all()); n != 2 {
		t.Fatalf("captured %d events inside the window, want 2", n)
	}
	clock.t = clock.t.Add(time.Second)
	l.Error("http.request")
	if n := len(tr.all()); n != 3 {
		t.Fatalf("captured %d events after the window, want 3", n)
	}
	// Rate limiting never drops log lines.
	if got := strings.Count(buf.String(), "\n"); got != 6 {
		t.Errorf("wrote %d log lines, want 6", got)
	}
}

func TestEnableSentry(t *testing.T) {
	prev, prevDefault := Log, slog.Default()
	prevOut, prevFlags := stdlog.Writer(), stdlog.Flags()
	t.Cleanup(func() {
		Log = prev
		slog.SetDefault(prevDefault)
		stdlog.SetOutput(prevOut)
		stdlog.SetFlags(prevFlags)
	})
	var buf bytes.Buffer
	initWithWriter(&buf)

	tr := &captureTransport{}
	client, err := sentry.NewClient(sentry.ClientOptions{Transport: tr})
	if err != nil {
		t.Fatal(err)
	}
	EnableSentry(sentry.NewHub(client, sentry.NewScope()), time.Minute)

	Log.Error("a.failed")
	slog.Error("b.failed")
	if n := len(tr.all()); n != 2 {
		t.Errorf("captured %d events, want 2 (Log and slog default)", n)
	}
	// stdlib log output still goes through slog as stdlib.log.
	stdlog.Print("hello")
	if !strings.Contains(buf.String(), `"msg":"stdlib.log"`) {
		t.Errorf("stdlib log not routed through slog: %s", buf.String())
	}
}
