package handlers

import (
	"testing"
	"time"
)

// Long enough that nothing expires mid-test on a slow machine.
const testLimiterWindow = time.Hour

const (
	// A short window so the expiry test finishes quickly; it polls rather than
	// sleeping a fixed time so a slow machine can't flake.
	expiryWindow  = 20 * time.Millisecond
	expiryPoll    = 5 * time.Millisecond
	expiryTimeout = 5 * time.Second
)

func TestSlidingWindowLimiterAllow(t *testing.T) {
	t.Parallel()

	t.Run("allows up to max then rejects", func(t *testing.T) {
		t.Parallel()
		l := newSlidingWindowLimiter(3, testLimiterWindow)
		for i := range 3 {
			if !l.allow("k") {
				t.Fatalf("attempt %d rejected, want allowed", i+1)
			}
		}
		if l.allow("k") {
			t.Error("attempt beyond max allowed, want rejected")
		}
	})

	t.Run("keys are independent", func(t *testing.T) {
		t.Parallel()
		l := newSlidingWindowLimiter(1, testLimiterWindow)
		if !l.allow("a") {
			t.Fatal("first attempt for a rejected")
		}
		if !l.allow("b") {
			t.Error("first attempt for b rejected because of a")
		}
		if l.allow("a") {
			t.Error("second attempt for a allowed, want rejected")
		}
	})

	t.Run("rejected attempts are not recorded", func(t *testing.T) {
		t.Parallel()
		l := newSlidingWindowLimiter(1, testLimiterWindow)
		for range 6 {
			l.allow("k")
		}
		if got := len(l.events["k"]); got != 1 {
			t.Errorf("recorded events = %d, want 1", got)
		}
	})

	t.Run("max of zero rejects everything", func(t *testing.T) {
		t.Parallel()
		l := newSlidingWindowLimiter(0, testLimiterWindow)
		if l.allow("k") {
			t.Error("allowed with max 0, want rejected")
		}
	})

	t.Run("attempts expire after the window", func(t *testing.T) {
		t.Parallel()
		l := newSlidingWindowLimiter(1, expiryWindow)
		if !l.allow("k") {
			t.Fatal("first attempt rejected")
		}

		eventually(t, expiryTimeout, expiryPoll, "the rate limit window to expire", func() bool { return l.allow("k") })
	})
}

func TestSlidingWindowLimiterReset(t *testing.T) {
	t.Parallel()

	l := newSlidingWindowLimiter(1, testLimiterWindow)
	l.allow("a")
	l.allow("b")
	if l.allow("a") {
		t.Fatal("a not limited before reset")
	}

	l.reset("a")

	if !l.allow("a") {
		t.Error("a still limited after reset")
	}
	if l.allow("b") {
		t.Error("reset of a cleared b")
	}
}

func TestSlidingWindowLimiterRecordAndExhausted(t *testing.T) {
	t.Parallel()

	t.Run("exhausted does not record", func(t *testing.T) {
		t.Parallel()
		l := newSlidingWindowLimiter(1, testLimiterWindow)
		for range 3 {
			if l.exhausted("k") {
				t.Fatal("exhausted before anything was recorded")
			}
		}
		if !l.allow("k") {
			t.Error("checking exhausted used up the limit")
		}
	})

	t.Run("record counts toward the limit", func(t *testing.T) {
		t.Parallel()
		l := newSlidingWindowLimiter(2, testLimiterWindow)
		l.record("k")
		if l.exhausted("k") {
			t.Fatal("exhausted after 1 of 2 events")
		}
		l.record("k")
		if !l.exhausted("k") {
			t.Error("not exhausted after 2 of 2 events")
		}
		if l.exhausted("other") {
			t.Error("another key is exhausted")
		}
	})

	t.Run("recorded events expire after the window", func(t *testing.T) {
		t.Parallel()
		l := newSlidingWindowLimiter(1, expiryWindow)
		l.record("k")
		if !l.exhausted("k") {
			t.Fatal("not exhausted right after recording")
		}

		eventually(t, expiryTimeout, expiryPoll, "the recorded event to expire", func() bool { return !l.exhausted("k") })
	})
}

func TestNormalizeEmailKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		email string
		want  string
	}{
		{name: "already normalized", email: "a@example.com", want: "a@example.com"},
		{name: "mixed case", email: "A@Example.COM", want: "a@example.com"},
		{name: "surrounding whitespace", email: "  a@example.com\t\n", want: "a@example.com"},
		{name: "empty", email: "", want: ""},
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
