package handlers

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestPublicBaseURL(t *testing.T) {
	tests := []struct {
		name    string
		base    string
		origins string
		want    string
		wantErr error
	}{
		{name: "explicit base url wins", base: "https://files.example.com", origins: "http://localhost:5173", want: "https://files.example.com"},
		{name: "trailing slash is trimmed", base: "https://files.example.com/", want: "https://files.example.com"},
		{name: "falls back to the first allowed origin", origins: " https://a.example.com , https://b.example.com", want: "https://a.example.com"},
		{name: "nothing configured", wantErr: errPublicBaseURLNotConfigured},
		{name: "blank entries are not an origin", origins: " , ", wantErr: errPublicBaseURLNotConfigured},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("PUBLIC_BASE_URL", tt.base)
			t.Setenv("ALLOWED_ORIGINS", tt.origins)

			got, err := publicBaseURL()
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("publicBaseURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSetupRoutesWithoutAllowedOriginsDoesNotPanic(t *testing.T) {
	t.Setenv("ALLOWED_ORIGINS", "")
	gin.SetMode(gin.TestMode)

	s := &Server{router: gin.New()}
	s.SetupRoutes()
}

const (
	// The sweep runs at most once per window, so the poll waits a little longer
	// than the window between nudges; the timeout is generous for slow machines.
	dropKeysWindow  = 50 * time.Millisecond
	dropKeysPoll    = 60 * time.Millisecond
	dropKeysTimeout = 3 * time.Second
)

func TestSlidingWindowLimiterDropsUnusedKeys(t *testing.T) {
	t.Parallel()

	l := newSlidingWindowLimiter(5, dropKeysWindow)
	for _, key := range []string{"a", "b", "c"} {
		l.allow(key)
	}

	deadline := time.Now().Add(dropKeysTimeout)
	for {
		// A call on an unrelated key triggers the once-per-window sweep.
		time.Sleep(dropKeysPoll)
		l.allow("live")

		l.mu.Lock()
		size := len(l.events)
		l.mu.Unlock()
		if size == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for stale keys to be dropped; %d keys remain", dropKeysTimeout, size)
		}
	}
}

func TestCopyAtMost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		src     string
		limit   int64
		want    int64
		wantErr error
	}{
		{name: "under the limit", src: "abc", limit: 10, want: 3},
		{name: "exactly at the limit", src: "abcde", limit: 5, want: 5},
		{name: "one byte over", src: "abcdef", limit: 5, want: 6, wantErr: errFileTooLarge},
		{name: "empty source", src: "", limit: 5, want: 0},
		{name: "zero limit with data", src: "a", limit: 0, want: 1, wantErr: errFileTooLarge},
		{name: "zero limit empty", src: "", limit: 0, want: 0},
		{name: "negative limit", src: "", limit: -1, want: 0, wantErr: errFileTooLarge},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := copyAtMost(io.Discard, strings.NewReader(tt.src), tt.limit)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("copied %d bytes, want %d", got, tt.want)
			}
		})
	}
}
