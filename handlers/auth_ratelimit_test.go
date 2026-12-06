package handlers

import (
	"testing"
	"time"
)

func TestSlidingWindowLimiterWindowExpiry(t *testing.T) {
	t.Parallel()

	const window = 50 * time.Millisecond
	l := newSlidingWindowLimiter(1, window)

	if !l.allow("a") {
		t.Fatal("first attempt should be allowed")
	}
	if l.allow("a") {
		t.Fatal("second attempt inside the window should be rejected")
	}

	deadline := time.Now().Add(2 * time.Second)
	for !l.allow("a") {
		if time.Now().After(deadline) {
			t.Fatal("timed out after 2s waiting for the window to expire and allow a new attempt")
		}
		time.Sleep(window / 5)
	}
}

func TestSlidingWindowLimiterRejectedAttemptsAreNotRecorded(t *testing.T) {
	t.Parallel()

	const window = 100 * time.Millisecond
	l := newSlidingWindowLimiter(1, window)

	if !l.allow("a") {
		t.Fatal("first attempt should be allowed")
	}
	// Hammering while limited must not extend the lockout: only the first
	// (allowed) attempt counts, so the key frees up one window after it.
	start := time.Now()
	deadline := start.Add(2 * time.Second)
	for !l.allow("a") {
		if time.Now().After(deadline) {
			t.Fatal("timed out after 2s: rejected attempts appear to extend the lockout")
		}
		time.Sleep(window / 10)
	}
	if elapsed := time.Since(start); elapsed > 10*window {
		t.Errorf("lockout lasted %v, want about %v", elapsed, window)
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
