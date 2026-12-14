package logger

import (
	"context"
	"log/slog"
	"sync"
	"time"

	sentry "github.com/getsentry/sentry-go"
)

// sentrySkip are ERROR events reported to Sentry by other means: the panic
// recovery calls the hub directly, with the stack.
var sentrySkip = map[string]bool{"http.panic": true, "job.panic": true}

// sentryDropKeys stay out of events. The address is not needed to fix a fault.
var sentryDropKeys = map[string]bool{"client_ip": true}

// EnableSentry makes Log send every ERROR record to hub as well as writing it
// as before. Events are grouped by the record's msg, and each msg sends at
// most one event per window, so a failure repeated on every request does not
// flood the project. Call it once, after Init and after the hub has a client.
func EnableSentry(hub *sentry.Hub, window time.Duration) {
	Log = slog.New(newSentryHandler(Log.Handler(), hub, window, time.Now))
	slog.SetDefault(Log)
	stdlogToSlog()
}

// sentryLimiter remembers when each msg last sent an event.
type sentryLimiter struct {
	mu     sync.Mutex
	window time.Duration
	now    func() time.Time
	last   map[string]time.Time
}

// allow reports whether msg may send an event now, and records it if so. The
// map stays small: msg values are fixed event names in the code.
func (l *sentryLimiter) allow(msg string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if t, ok := l.last[msg]; ok && now.Sub(t) < l.window {
		return false
	}
	l.last[msg] = now
	return true
}

type sentryHandler struct {
	next   slog.Handler
	hub    *sentry.Hub
	lim    *sentryLimiter
	attrs  []slog.Attr // from WithAttrs, keys already prefixed by their groups
	prefix string      // open groups, joined with "."
}

func newSentryHandler(next slog.Handler, hub *sentry.Hub, window time.Duration, now func() time.Time) *sentryHandler {
	return &sentryHandler{
		next: next,
		hub:  hub,
		lim:  &sentryLimiter{window: window, now: now, last: map[string]time.Time{}},
	}
}

func (h *sentryHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.next.Enabled(ctx, l)
}

func (h *sentryHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelError && !sentrySkip[r.Message] && h.lim.allow(r.Message) {
		h.capture(r)
	}
	return h.next.Handle(ctx, r)
}

func (h *sentryHandler) capture(r slog.Record) {
	extra := map[string]any{}
	add := func(prefix string, a slog.Attr) { flattenAttr(extra, prefix, a) }
	for _, a := range h.attrs {
		add("", a)
	}
	r.Attrs(func(a slog.Attr) bool {
		add(h.prefix, a)
		return true
	})

	e := sentry.NewEvent()
	e.Level = sentry.LevelError
	e.Message = r.Message
	if s, ok := extra["error"].(string); ok && s != "" {
		e.Message = r.Message + ": " + s
	}
	e.Fingerprint = []string{r.Message}
	e.Timestamp = r.Time
	if rid, ok := extra["request_id"].(string); ok && rid != "" {
		e.Tags = map[string]string{"request_id": rid}
	}
	e.Contexts = map[string]sentry.Context{"log": extra}
	h.hub.CaptureEvent(e)
}

// flattenAttr writes a into m as strings, groups as dotted keys.
func flattenAttr(m map[string]any, prefix string, a slog.Attr) {
	v := a.Value.Resolve()
	key := a.Key
	if prefix != "" && key != "" {
		key = prefix + "." + key
	} else if key == "" {
		key = prefix
	}
	if v.Kind() == slog.KindGroup {
		for _, g := range v.Group() {
			flattenAttr(m, key, g)
		}
		return
	}
	if key == "" || sentryDropKeys[a.Key] {
		return
	}
	if err, ok := v.Any().(error); ok && v.Kind() == slog.KindAny {
		m[key] = err.Error()
		return
	}
	m[key] = v.String()
}

func (h *sentryHandler) WithAttrs(as []slog.Attr) slog.Handler {
	c := *h
	c.next = h.next.WithAttrs(as)
	c.attrs = append([]slog.Attr(nil), h.attrs...)
	for _, a := range as {
		if h.prefix != "" {
			a = slog.Group(h.prefix, a)
		}
		c.attrs = append(c.attrs, a)
	}
	return &c
}

func (h *sentryHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.next = h.next.WithGroup(name)
	if h.prefix == "" {
		c.prefix = name
	} else {
		c.prefix = h.prefix + "." + name
	}
	return &c
}
