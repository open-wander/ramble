package handlers

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newTestFailLimiter(clock *fakeClock) *authFailLimiter {
	return &authFailLimiter{
		entries: make(map[string]*authFailEntry),
		max:     3,
		window:  time.Minute,
		now:     clock.now,
	}
}

func TestAuthFailLimiter_SweepIsAmortised(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	l := newTestFailLimiter(clock)

	l.fail("1.1.1.1")
	l.fail("2.2.2.2")
	first := l.sweeps
	for range 50 {
		clock.t = clock.t.Add(time.Second / 2)
		l.fail("3.3.3.3")
	}
	assert.Equal(t, first, l.sweeps, "no sweep inside one window")
	assert.Len(t, l.entries, 3)

	// Past the window every older entry is dropped, in one sweep.
	clock.t = clock.t.Add(2 * time.Minute)
	l.fail("4.4.4.4")
	assert.Equal(t, first+1, l.sweeps)
	assert.Len(t, l.entries, 1)
	assert.Contains(t, l.entries, "4.4.4.4")

	l.fail("4.4.4.4")
	assert.Equal(t, first+1, l.sweeps)
}

// Without a sweep on every failure, an expired entry of the caller must reset
// itself, or it would keep counting from its old start.
func TestAuthFailLimiter_ExpiredOwnEntryResets(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	l := newTestFailLimiter(clock)

	l.fail("9.9.9.9") // first sweep, at t0
	clock.t = clock.t.Add(30 * time.Second)
	l.fail("1.1.1.1")
	l.fail("1.1.1.1")
	clock.t = clock.t.Add(30 * time.Second)
	l.fail("8.8.8.8") // sweep at t0+60s: 1.1.1.1 is not expired yet
	clock.t = clock.t.Add(35 * time.Second)
	// 1.1.1.1 started 65s ago, so it is expired, yet no sweep is due.
	sweeps := l.sweeps
	l.fail("1.1.1.1")
	assert.Equal(t, sweeps, l.sweeps)
	assert.Equal(t, 1, l.entries["1.1.1.1"].count)
	assert.Equal(t, clock.t, l.entries["1.1.1.1"].start)
	assert.False(t, l.blocked("1.1.1.1"))

	l.fail("1.1.1.1")
	l.fail("1.1.1.1")
	assert.True(t, l.blocked("1.1.1.1"))
	clock.t = clock.t.Add(time.Minute)
	assert.False(t, l.blocked("1.1.1.1"), "blocking ends with the window")
}
