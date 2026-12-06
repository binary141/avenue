package handlers

import (
	"testing"
	"time"
)

func TestNormalizeEmailKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		email string
		want  string
	}{
		{name: "already normalized", email: "a@example.com", want: "a@example.com"},
		{name: "upper case is lowered", email: "A@Example.COM", want: "a@example.com"},
		{name: "surrounding whitespace is trimmed", email: "  a@example.com\t\n", want: "a@example.com"},
		{name: "empty stays empty", email: "", want: ""},
		{name: "whitespace only becomes empty", email: "   ", want: ""},
		{name: "inner whitespace is kept", email: "a b@example.com", want: "a b@example.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := normalizeEmailKey(tt.email); got != tt.want {
				t.Errorf("normalizeEmailKey(%q) = %q, want %q", tt.email, got, tt.want)
			}
		})
	}
}

func TestSlidingWindowLimiterAllow(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		max  int
		// keys is the sequence of keys attempted; wants the expected result of each.
		keys  []string
		wants []bool
	}{
		{
			name:  "allows up to max then rejects",
			max:   2,
			keys:  []string{"a", "a", "a", "a"},
			wants: []bool{true, true, false, false},
		},
		{
			name:  "keys are limited independently",
			max:   1,
			keys:  []string{"a", "b", "a", "b"},
			wants: []bool{true, true, false, false},
		},
		{
			name:  "max of one allows a single attempt",
			max:   1,
			keys:  []string{"a", "a"},
			wants: []bool{true, false},
		},
		{
			name:  "max of zero rejects everything",
			max:   0,
			keys:  []string{"a"},
			wants: []bool{false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			l := newSlidingWindowLimiter(tt.max, time.Hour)
			for i, key := range tt.keys {
				if got := l.allow(key); got != tt.wants[i] {
					t.Errorf("attempt %d for %q: allow = %v, want %v", i, key, got, tt.wants[i])
				}
			}
		})
	}
}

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

func TestSlidingWindowLimiterReset(t *testing.T) {
	t.Parallel()

	l := newSlidingWindowLimiter(1, time.Hour)
	l.allow("a")
	l.allow("b")

	if l.allow("a") {
		t.Fatal("a should be limited before reset")
	}

	l.reset("a")

	if !l.allow("a") {
		t.Error("a should be allowed again after reset")
	}
	if l.allow("b") {
		t.Error("resetting a must not clear b")
	}

	// Resetting an unknown key is a no-op and must not panic.
	l.reset("never-seen")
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
