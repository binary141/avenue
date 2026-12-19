package handlers

import (
	"strings"
	"sync"
	"time"

	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/shared"
)

// Default attempts allowed per window; each can be overridden by the env var
// of the same purpose (see limiterMaxAttempts) so a test deployment can raise
// them without a code change.
const (
	loginIPMaxAttempts = 20
	loginIPWindow      = time.Minute

	loginEmailMaxAttempts = 5
	loginEmailWindow      = 15 * time.Minute

	forgotPasswordIPMaxAttempts = 5
	forgotPasswordIPWindow      = 15 * time.Minute

	forgotPasswordEmailMaxAttempts = 3
	forgotPasswordEmailWindow      = time.Hour

	// sharePasswordMaxAttempts is per link, not per client IP: link tokens are
	// 32 random characters, so guessing the token is not a practical route, but
	// a password guessed through the public endpoint is. A correct password
	// clears the link's count, as a successful login does.
	sharePasswordMaxAttempts = 10
	sharePasswordWindow      = 15 * time.Minute

	// Sharing with a user looks them up by email, and "no user with that
	// email" tells the caller which addresses have accounts. Only misses
	// count, so sharing with many real colleagues is never limited, while a
	// typo or two is well within the budget.
	userShareMissUserMaxAttempts = 10
	userShareMissIPMaxAttempts   = 30
	userShareMissWindow          = 15 * time.Minute
)

// Separate IP and per-account limiters: the IP limiter slows down a single
// attacker, while the per-account limiter stops credential-stuffing spread
// across many source IPs from ever locking onto one account.
var (
	loginIPLimiter    = newSlidingWindowLimiter(limiterMaxAttempts("LOGIN_IP_MAX_ATTEMPTS", loginIPMaxAttempts), loginIPWindow)
	loginEmailLimiter = newSlidingWindowLimiter(limiterMaxAttempts("LOGIN_EMAIL_MAX_ATTEMPTS", loginEmailMaxAttempts), loginEmailWindow)

	forgotPasswordIPLimiter    = newSlidingWindowLimiter(limiterMaxAttempts("FORGOT_PASSWORD_IP_MAX_ATTEMPTS", forgotPasswordIPMaxAttempts), forgotPasswordIPWindow)
	forgotPasswordEmailLimiter = newSlidingWindowLimiter(limiterMaxAttempts("FORGOT_PASSWORD_EMAIL_MAX_ATTEMPTS", forgotPasswordEmailMaxAttempts), forgotPasswordEmailWindow)

	sharePasswordLimiter = newSlidingWindowLimiter(sharePasswordMaxAttempts, sharePasswordWindow)

	userShareMissUserLimiter = newSlidingWindowLimiter(userShareMissUserMaxAttempts, userShareMissWindow)
	userShareMissIPLimiter   = newSlidingWindowLimiter(limiterMaxAttempts("USER_SHARE_MISS_IP_MAX_ATTEMPTS", userShareMissIPMaxAttempts), userShareMissWindow)
)

// limiterMaxAttempts reads a limiter's max attempts from the env var key.
// Values below 1 would reject every request, so they fall back to the default.
func limiterMaxAttempts(key string, defaultVal int) int {
	val := int(shared.GetEnvInt64(key, int64(defaultVal)))
	if val < 1 {
		logger.Warnf("%s=%d must be at least 1, using default %d", key, val, defaultVal)
		return defaultVal
	}
	return val
}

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

	l.mu.Lock()
	defer l.mu.Unlock()

	kept := l.live(key, now)
	if len(kept) >= l.max {
		return false
	}

	l.events[key] = append(kept, now)
	return true
}

// exhausted reports whether key has already used up its limit, without
// recording an attempt. Pair it with record when only some outcomes (e.g. a
// failed lookup) should count, but every request must be refused once the
// limit is hit.
func (l *slidingWindowLimiter) exhausted(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	return len(l.live(key, time.Now())) >= l.max
}

// record counts an event for key without checking the limit (see exhausted).
func (l *slidingWindowLimiter) record(key string) {
	now := time.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	l.events[key] = append(l.live(key, now), now)
}

// live prunes key's events older than the window, stores and returns the
// rest, and every window drops keys that stopped being used. Callers hold l.mu.
func (l *slidingWindowLimiter) live(key string, now time.Time) []time.Time {
	cutoff := now.Add(-l.window)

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
	l.events[key] = kept
	return kept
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

func normalizeEmailKey(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}
