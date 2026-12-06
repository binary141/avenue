package handlers

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"avenue/backend/sdk"

	"github.com/gin-gonic/gin"
)

func TestSanitizeZipComponent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain name is untouched", in: "report.pdf", want: "report.pdf"},
		{name: "dotfile is untouched", in: ".env", want: ".env"},
		{name: "double dot is neutralized", in: "..", want: "_"},
		{name: "single dot is neutralized", in: ".", want: "_"},
		{name: "empty becomes a placeholder", in: "", want: "_"},
		{name: "slashes are replaced", in: "../../etc/passwd", want: ".._.._etc_passwd"},
		{name: "backslashes are replaced", in: `..\..\evil`, want: ".._.._evil"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := sanitizeZipComponent(tt.in); got != tt.want {
				t.Errorf("sanitizeZipComponent(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestSanitizeZipPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "nested folders are kept", in: "root/sub/deeper", want: "root/sub/deeper"},
		{name: "parent traversal is neutralized", in: "root/../../x", want: "root/_/_/x"},
		{name: "backslashes cannot smuggle separators", in: `root\..\x`, want: "root_.._x"},
		{name: "empty elements are filled", in: "root//x", want: "root/_/x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := sanitizeZipPath(tt.in)
			if got != tt.want {
				t.Errorf("sanitizeZipPath(%q) = %q, want %q", tt.in, got, tt.want)
			}
			for _, part := range strings.Split(got, "/") {
				if part == ".." || part == "." || part == "" {
					t.Errorf("sanitizeZipPath(%q) = %q still has an unsafe element %q", tt.in, got, part)
				}
			}
		})
	}
}

func TestTrustedProxies(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want []string
	}{
		{name: "unset trusts nothing", env: "", want: []string{}},
		{name: "blank entries are dropped", env: " , ,", want: []string{}},
		{name: "entries are trimmed", env: "10.0.0.1, 192.168.0.0/16", want: []string{"10.0.0.1", "192.168.0.0/16"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXIES", tt.env)
			got := trustedProxies()
			if got == nil {
				t.Fatal("trustedProxies() = nil, which gin treats as trust-everything")
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("trustedProxies() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGoSafeRecoversPanics(t *testing.T) {
	t.Parallel()

	done := make(chan struct{})
	goSafe("test panic", func() {
		defer close(done)
		panic("boom")
	})

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out after 2s waiting for the background task to run")
	}
	// Reaching here means the panic did not take the test process down.
}

func TestForgotPasswordAlwaysAnswers204(t *testing.T) {
	t.Parallel()

	// There is no database in this test, so the background lookup fails (and
	// panics, which goSafe must contain). The response must not depend on it.
	w := runHandlerCase(t, handlerCase{
		name:       "known-looking email",
		handler:    func(s *Server) gin.HandlerFunc { return s.ForgotPassword },
		body:       `{"email":"forgot-always-204@example.com"}`,
		wantStatus: http.StatusNoContent,
	})
	if w.Code != http.StatusNoContent {
		t.Errorf("status = %d, want %d", w.Code, http.StatusNoContent)
	}
}

func TestValidateProfileUpdateSentinels(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		callerID      string
		callerIsAdmin bool
		req           sdk.UpdateProfileRequest
		emailConflict bool
		hasOtherAdmin bool
		want          error
	}{
		{
			name:     "non-admin editing someone else is forbidden",
			callerID: "1",
			req:      sdk.UpdateProfileRequest{ID: 2, FirstName: ptr("Ada")},
			want:     errEditOtherUserForbidden,
		},
		{
			name:          "email conflict",
			callerID:      "1",
			req:           sdk.UpdateProfileRequest{ID: 1, Email: ptr("taken@example.com")},
			emailConflict: true,
			want:          errEmailExists,
		},
		{
			name:          "demoting the last admin",
			callerID:      "1",
			callerIsAdmin: true,
			req:           sdk.UpdateProfileRequest{ID: 1, IsAdmin: ptr(false)},
			want:          errLastAdmin,
		},
		{
			name:          "demoting an admin when another exists is fine",
			callerID:      "1",
			callerIsAdmin: true,
			hasOtherAdmin: true,
			req:           sdk.UpdateProfileRequest{ID: 1, IsAdmin: ptr(false)},
			want:          nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := validateProfileUpdate(tt.callerID, tt.callerIsAdmin, tt.req, tt.emailConflict, tt.hasOtherAdmin)
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}
