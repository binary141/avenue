package handlers

import (
	"strings"
	"sync"
	"time"
)

const (
	loginIPMaxAttempts = 20
	loginIPWindow      = time.Minute

	loginEmailMaxAttempts = 5
	loginEmailWindow      = 15 * time.Minute

	forgotPasswordIPMaxAttempts = 5
	forgotPasswordIPWindow      = 15 * time.Minute

	forgotPasswordEmailMaxAttempts = 3
	forgotPasswordEmailWindow      = time.Hour
)

// slidingWindowLimiter counts recent events per key and rejects once a key
// exceeds max events within window. It's process-local (no shared store),
// which is sufficient for Avenue's single-instance deployment model and
// avoids adding an infra dependency just to slow down login/reset abuse.
type slidingWindowLimiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	events map[string][]time.Time
	// lastSweep is when keys that stopped being used were last dropped.
	lastSweep time.Time
}

func newSlidingWindowLimiter(max int, window time.Duration) *slidingWindowLimiter {
	return &slidingWindowLimiter{
		max:    max,
		window: window,
		events: make(map[string][]time.Time),
	}
}

// allow records an attempt for key and reports whether it's still within
// the limit. Expired timestamps are pruned on access, and once per window
// every key with no live events is dropped, so the map can't grow without
// bound as new keys (e.g. IPs or emails) stop being used.
func (l *slidingWindowLimiter) allow(key string) bool {
	now := time.Now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastSweep) >= l.window {
		l.sweep(cutoff)
		l.lastSweep = now
	}

	kept := l.events[key][:0]
	for _, t := range l.events[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}

	if len(kept) >= l.max {
		if len(kept) == 0 {
			delete(l.events, key)
		} else {
			l.events[key] = kept
		}
		return false
	}

	l.events[key] = append(kept, now)
	return true
}

// sweep drops keys whose newest event is at or before cutoff. Events are
// appended in time order, so the last one is the newest. Callers hold l.mu.
func (l *slidingWindowLimiter) sweep(cutoff time.Time) {
	for key, events := range l.events {
		if len(events) == 0 || !events[len(events)-1].After(cutoff) {
			delete(l.events, key)
		}
	}
}

// reset clears recorded attempts for key, e.g. after a successful login so a
// legitimate user isn't penalized by earlier failed attempts.
func (l *slidingWindowLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.events, key)
}

// Separate IP and per-account limiters: the IP limiter slows down a single
// attacker, while the per-account limiter stops credential-stuffing spread
// across many source IPs from ever locking onto one account.
var (
	loginIPLimiter    = newSlidingWindowLimiter(loginIPMaxAttempts, loginIPWindow)
	loginEmailLimiter = newSlidingWindowLimiter(loginEmailMaxAttempts, loginEmailWindow)

	forgotPasswordIPLimiter    = newSlidingWindowLimiter(forgotPasswordIPMaxAttempts, forgotPasswordIPWindow)
	forgotPasswordEmailLimiter = newSlidingWindowLimiter(forgotPasswordEmailMaxAttempts, forgotPasswordEmailWindow)
)

func normalizeEmailKey(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}
