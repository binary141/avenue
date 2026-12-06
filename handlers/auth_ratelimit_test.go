package handlers

import (
	"testing"
	"time"
)

const (
	limiterTestWindow  = 100 * time.Millisecond
	limiterTestTimeout = 2 * time.Second
	limiterTestPoll    = 10 * time.Millisecond
	// Generous multiple of the window: slow CI must not flake, but a lockout
	// extended by rejected attempts would be far longer.
	limiterMaxLockoutWindows = 10
)

func TestSlidingWindowLimiterWindowExpiry(t *testing.T) {
	t.Parallel()

	l := newSlidingWindowLimiter(1, limiterTestWindow)

	if !l.allow("a") {
		t.Fatal("first attempt should be allowed")
	}
	if l.allow("a") {
		t.Fatal("second attempt inside the window should be rejected")
	}

	eventually(t, limiterTestTimeout, limiterTestPoll, "the window to expire and allow a new attempt", func() bool { return l.allow("a") })
}

func TestSlidingWindowLimiterRejectedAttemptsAreNotRecorded(t *testing.T) {
	t.Parallel()

	l := newSlidingWindowLimiter(1, limiterTestWindow)

	if !l.allow("a") {
		t.Fatal("first attempt should be allowed")
	}
	// Hammering while limited must not extend the lockout: only the first
	// (allowed) attempt counts, so the key frees up one window after it.
	start := time.Now()
	eventually(t, limiterTestTimeout, limiterTestPoll, "the key to free up (rejected attempts may be extending the lockout)", func() bool { return l.allow("a") })
	if elapsed := time.Since(start); elapsed > limiterMaxLockoutWindows*limiterTestWindow {
		t.Errorf("lockout lasted %v, want about %v", elapsed, limiterTestWindow)
	}
}

func TestSlidingWindowLimiterConcurrentAllow(t *testing.T) {
	t.Parallel()

	const (
		max      = 10
		attempts = 100
	)
	l := newSlidingWindowLimiter(max, time.Hour)

	results := make(chan bool, attempts)
	for range attempts {
		go func() { results <- l.allow("a") }()
	}

	allowed := 0
	for range attempts {
		if <-results {
			allowed++
		}
	}
	if allowed != max {
		t.Errorf("allowed = %d, want exactly %d", allowed, max)
	}
}
