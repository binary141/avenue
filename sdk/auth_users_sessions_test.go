package sdk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// authStatusServer answers every request with the given error status and a
// JSON error body.
func authStatusServer(t *testing.T, status int) (*Client, func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"nope"}`))
	}))
	return NewClient(srv.URL), srv.Close
}

func TestAuthUsersSessionsRequests(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		call       func(c *Client) error
		wantMethod string
		wantPath   string
		wantBody   string // JSON, compared semantically; empty means no body
	}{
		{
			name:       "ping",
			call:       func(c *Client) error { _, err := c.Ping(http.Header{}); return err },
			wantMethod: http.MethodGet, wantPath: "/ping",
		},
		{
			name:       "login meta",
			call:       func(c *Client) error { _, err := c.LoginMeta(http.Header{}); return err },
			wantMethod: http.MethodGet, wantPath: "/loginMeta",
		},
		{
			name: "login",
			call: func(c *Client) error {
				_, err := c.Login(http.Header{}, LoginRequest{Email: "a@example.com", Password: "password1"})
				return err
			},
			wantMethod: http.MethodPost, wantPath: "/login",
			wantBody: `{"email":"a@example.com","password":"password1"}`,
		},
		{
			name: "login mobile",
			call: func(c *Client) error {
				_, err := c.LoginMobile(http.Header{}, LoginRequest{Email: "a@example.com", Password: "password1"})
				return err
			},
			wantMethod: http.MethodPost, wantPath: "/login-mobile",
			wantBody: `{"email":"a@example.com","password":"password1"}`,
		},
		{
			name:       "logout",
			call:       func(c *Client) error { _, err := c.Logout(http.Header{}); return err },
			wantMethod: http.MethodPost, wantPath: "/v1/logout",
		},
		{
			name: "register",
			call: func(c *Client) error {
				_, err := c.Register(http.Header{}, RegisterRequest{Email: "a@example.com", Password: "password1", FirstName: "A", LastName: "B"})
				return err
			},
			wantMethod: http.MethodPost, wantPath: "/register",
			wantBody: `{"email":"a@example.com","password":"password1","firstName":"A","lastName":"B"}`,
		},
		{
			name:       "forgot password",
			call:       func(c *Client) error { return c.ForgotPassword(http.Header{}, "a@example.com") },
			wantMethod: http.MethodPost, wantPath: "/forgot-password",
			wantBody: `{"email":"a@example.com"}`,
		},
		{
			name:       "reset password",
			call:       func(c *Client) error { return c.ResetPassword(http.Header{}, "tok", "newpassword1") },
			wantMethod: http.MethodPost, wantPath: "/reset-password",
			wantBody: `{"token":"tok","newPassword":"newpassword1"}`,
		},
		{
			name:       "get profile",
			call:       func(c *Client) error { _, err := c.GetProfile(http.Header{}); return err },
			wantMethod: http.MethodGet, wantPath: "/v1/user/profile",
		},
		{
			name:       "get users",
			call:       func(c *Client) error { _, err := c.GetUsers(http.Header{}); return err },
			wantMethod: http.MethodGet, wantPath: "/v1/users",
		},
		{
			name: "create user",
			call: func(c *Client) error {
				pw := "password1"
				_, err := c.CreateUser(http.Header{}, CreateUserRequest{Email: "a@example.com", Password: &pw, FirstName: "A", LastName: "B", IsAdmin: true})
				return err
			},
			wantMethod: http.MethodPost, wantPath: "/v1/user",
			wantBody: `{"email":"a@example.com","password":"password1","firstName":"A","lastName":"B","isAdmin":true,"sendEmail":false}`,
		},
		{
			name: "update profile",
			call: func(c *Client) error {
				name := "Ada"
				_, err := c.UpdateProfile(http.Header{}, UpdateProfileRequest{ID: 7, FirstName: &name})
				return err
			},
			wantMethod: http.MethodPut, wantPath: "/v1/user/profile",
			// Unset pointer fields must be omitted so the server leaves them alone.
			wantBody: `{"id":7,"firstName":"Ada"}`,
		},
		{
			name: "update profile by id",
			call: func(c *Client) error {
				_, err := c.UpdateProfileByID(http.Header{}, "7", UpdateProfileRequest{ID: 7})
				return err
			},
			wantMethod: http.MethodPatch, wantPath: "/v1/user/7",
			wantBody: `{"id":7}`,
		},
		{
			name:       "admin send password reset",
			call:       func(c *Client) error { return c.AdminSendPasswordReset(http.Header{}, "7") },
			wantMethod: http.MethodPost, wantPath: "/v1/user/7/send-reset-email",
		},
		{
			name:       "list sessions",
			call:       func(c *Client) error { _, err := c.ListSessions(http.Header{}); return err },
			wantMethod: http.MethodGet, wantPath: "/v1/user/sessions",
		},
		{
			name:       "revoke session",
			call:       func(c *Client) error { return c.RevokeSession(http.Header{}, 42) },
			wantMethod: http.MethodDelete, wantPath: "/v1/user/sessions/42",
		},
		{
			name:       "revoke other sessions",
			call:       func(c *Client) error { return c.RevokeOtherSessions(http.Header{}) },
			wantMethod: http.MethodDelete, wantPath: "/v1/user/sessions",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotMethod, gotPath string
			var gotBody []byte
			c, done := recordingServer(t, func(r *http.Request, body []byte) {
				gotMethod, gotPath, gotBody = r.Method, r.URL.Path, body
			})
			defer done()

			if err := tt.call(c); err != nil {
				t.Fatalf("call: %v", err)
			}
			if gotMethod != tt.wantMethod || gotPath != tt.wantPath {
				t.Errorf("request = %s %s, want %s %s", gotMethod, gotPath, tt.wantMethod, tt.wantPath)
			}

			if tt.wantBody == "" {
				if len(gotBody) != 0 {
					t.Errorf("body = %q, want none", gotBody)
				}
				return
			}
			var got, want map[string]any
			if err := json.Unmarshal(gotBody, &got); err != nil {
				t.Fatalf("decode sent body %q: %v", gotBody, err)
			}
			if err := json.Unmarshal([]byte(tt.wantBody), &want); err != nil {
				t.Fatalf("decode expected body: %v", err)
			}
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(want)
			if string(gotJSON) != string(wantJSON) {
				t.Errorf("body = %s, want %s", gotJSON, wantJSON)
			}
		})
	}
}

func TestAuthRequestsSendCallerHeaders(t *testing.T) {
	t.Parallel()

	var gotAuth string
	c, done := recordingServer(t, func(r *http.Request, _ []byte) { gotAuth = r.Header.Get("Authorization") })
	defer done()

	h := http.Header{"Authorization": []string{"Token abc"}}
	if _, err := c.GetProfile(h); err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	if gotAuth != "Token abc" {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Token abc")
	}
}

func TestAuthCallsReturnAPIError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		call func(c *Client) error
	}{
		{"login", func(c *Client) error { _, err := c.Login(http.Header{}, LoginRequest{}); return err }},
		{"forgot password", func(c *Client) error { return c.ForgotPassword(http.Header{}, "a@example.com") }},
		{"revoke session", func(c *Client) error { return c.RevokeSession(http.Header{}, 1) }},
		{"get users", func(c *Client) error { _, err := c.GetUsers(http.Header{}); return err }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, done := authStatusServer(t, http.StatusUnauthorized)
			defer done()

			err := tt.call(c)
			apiErr, ok := err.(*APIError)
			if !ok {
				t.Fatalf("err = %v (%T), want *APIError", err, err)
			}
			if apiErr.StatusCode != http.StatusUnauthorized {
				t.Errorf("StatusCode = %d, want %d", apiErr.StatusCode, http.StatusUnauthorized)
			}
		})
	}
}
