package handlers

import (
	"errors"
	"net/http"
	"testing"
)

func TestRequireRestructure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		can        func(id, userID string) (bool, error)
		wantOK     bool
		wantStatus int
		wantMsg    string
	}{
		{
			name:       "allowed",
			can:        func(string, string) (bool, error) { return true, nil },
			wantOK:     true,
			wantStatus: http.StatusOK,
		},
		{
			name:       "not allowed is forbidden",
			can:        func(string, string) (bool, error) { return false, nil },
			wantStatus: http.StatusForbidden,
			wantMsg:    "only the owner can move or delete a file that was shared with you directly",
		},
		{
			name:       "lookup failure is a server error",
			can:        func(string, string) (bool, error) { return false, errors.New("db down") },
			wantStatus: http.StatusInternalServerError,
			wantMsg:    "could not check file access",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, w := newFilesTestContext(t, http.MethodGet, "/", "", "1", nil)
			if got := requireRestructure(c, tt.can, "file-id", "1", "file"); got != tt.wantOK {
				t.Fatalf("requireRestructure() = %v, want %v", got, tt.wantOK)
			}
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			if tt.wantMsg != "" {
				if got := decodeFilesMessage(t, w).Message; got != tt.wantMsg {
					t.Errorf("message = %q, want %q", got, tt.wantMsg)
				}
			}
		})
	}
}

func TestRequireRestructurePassesIDsToCheck(t *testing.T) {
	t.Parallel()

	c, _ := newFilesTestContext(t, http.MethodGet, "/", "", "7", nil)
	var gotID, gotUser string
	can := func(id, userID string) (bool, error) {
		gotID, gotUser = id, userID
		return true, nil
	}

	if !requireRestructure(c, can, "folder-uuid", "7", "folder") {
		t.Fatal("requireRestructure() = false, want true")
	}
	if gotID != "folder-uuid" || gotUser != "7" {
		t.Errorf("can called with (%q, %q), want (%q, %q)", gotID, gotUser, "folder-uuid", "7")
	}
}

func TestResetPasswordURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		baseURL string
		token   string
		want    string
	}{
		{name: "token goes in the query string", baseURL: "https://files.example.com", token: "abc123", want: "https://files.example.com/reset-password?token=abc123"},
		{name: "base url with a path prefix", baseURL: "https://example.com/avenue", token: "t", want: "https://example.com/avenue/reset-password?token=t"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := resetPasswordURL(tt.baseURL, tt.token); got != tt.want {
				t.Errorf("resetPasswordURL() = %q, want %q", got, tt.want)
			}
		})
	}
}
