package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"avenue/backend/shared"

	"github.com/gin-gonic/gin"
)

// handlerCase describes a request to a handler that must be rejected before
// it touches the database, so it can run without one.
type handlerCase struct {
	name       string
	handler    func(s *Server) gin.HandlerFunc
	body       string
	userID     any // value stored under shared.USERCOOKIENAME; nil means unauthenticated
	sessionID  string
	params     gin.Params
	remoteAddr string
	wantStatus int
}

func runHandlerCase(t *testing.T, tt handlerCase) *httptest.ResponseRecorder {
	t.Helper()

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tt.body))
	req.Header.Set("Content-Type", "application/json")
	if tt.remoteAddr != "" {
		req.RemoteAddr = tt.remoteAddr
	}

	ctx := context.Background()
	if tt.userID != nil {
		ctx = context.WithValue(ctx, shared.USERCOOKIENAME, tt.userID)
	}
	if tt.sessionID != "" {
		ctx = context.WithValue(ctx, shared.SESSIONCOOKIENAME, tt.sessionID)
	}
	c.Request = req.WithContext(ctx)
	c.Params = tt.params

	tt.handler(&Server{})(c)
	// gin buffers the status until the writer is flushed.
	c.Writer.WriteHeaderNow()

	return w
}

func TestAuthHandlersRejectBeforeDB(t *testing.T) {
	t.Parallel()

	login := func(s *Server) gin.HandlerFunc { return s.Login }
	loginMobile := func(s *Server) gin.HandlerFunc { return s.LoginMobile }
	validLogin := `{"email":"someone@example.com","password":"longenoughpw"}`

	// Exhaust per-account / per-IP limiters for keys unique to this test so the
	// handler answers 429 without a DB lookup.
	const limitedEmail = "limited-login@example.com"
	for range 5 {
		loginEmailLimiter.allow(normalizeEmailKey(limitedEmail))
	}
	const limitedIP = "198.51.100.7"
	for range 20 {
		loginIPLimiter.allow(limitedIP)
	}

	tests := []handlerCase{
		{name: "login with malformed JSON", handler: login, body: `{`, wantStatus: http.StatusBadRequest},
		{name: "login with empty body", handler: login, body: ``, wantStatus: http.StatusBadRequest},
		{name: "login without password", handler: login, body: `{"email":"someone@example.com"}`, wantStatus: http.StatusBadRequest},
		{name: "login with too short password", handler: login, body: `{"email":"someone@example.com","password":"short"}`, wantStatus: http.StatusBadRequest},
		{name: "login with too long password", handler: login, body: fmt.Sprintf(`{"email":"someone@example.com","password":%q}`, strings.Repeat("a", 129)), wantStatus: http.StatusBadRequest},
		{name: "login with too short email", handler: login, body: `{"email":"abc","password":"longenoughpw"}`, wantStatus: http.StatusBadRequest},
		{
			name: "login rate limited per account", handler: login,
			body:       fmt.Sprintf(`{"email":%q,"password":"longenoughpw"}`, "  "+strings.ToUpper(limitedEmail)+" "),
			remoteAddr: "198.51.100.1:1000",
			wantStatus: http.StatusTooManyRequests,
		},
		{
			name: "login rate limited per IP", handler: login, body: validLogin,
			remoteAddr: limitedIP + ":1000", wantStatus: http.StatusTooManyRequests,
		},
		{name: "mobile login with malformed JSON", handler: loginMobile, body: `{`, wantStatus: http.StatusBadRequest},
		{
			name: "mobile login rate limited per account", handler: loginMobile,
			body:       fmt.Sprintf(`{"email":%q,"password":"longenoughpw"}`, limitedEmail),
			remoteAddr: "198.51.100.2:1000", wantStatus: http.StatusTooManyRequests,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if w := runHandlerCase(t, tt); w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d (body %q)", w.Code, tt.wantStatus, w.Body.String())
			}
		})
	}
}

func TestUserHandlersRejectBeforeDB(t *testing.T) {
	t.Parallel()

	getProfile := func(s *Server) gin.HandlerFunc { return s.GetProfile }
	updateProfile := func(s *Server) gin.HandlerFunc { return s.UpdateProfile }
	updatePassword := func(s *Server) gin.HandlerFunc { return s.UpdatePassword }
	getUsers := func(s *Server) gin.HandlerFunc { return s.GetUsers }
	createUser := func(s *Server) gin.HandlerFunc { return s.CreateUser }
	adminReset := func(s *Server) gin.HandlerFunc { return s.AdminSendPasswordReset }

	tests := []handlerCase{
		{name: "get profile without a user in context", handler: getProfile, wantStatus: http.StatusBadRequest},
		{name: "update profile without a user in context", handler: updateProfile, body: `{"id":1}`, wantStatus: http.StatusBadRequest},
		{name: "update profile with malformed JSON", handler: updateProfile, userID: int64(1), body: `{`, wantStatus: http.StatusBadRequest},
		{name: "update profile without target id", handler: updateProfile, userID: int64(1), body: `{"firstName":"Ada","lastName":"B"}`, wantStatus: http.StatusBadRequest},
		{name: "update profile with invalid email", handler: updateProfile, userID: int64(1), body: `{"id":1,"firstName":"A","lastName":"B","email":"not-an-email"}`, wantStatus: http.StatusBadRequest},
		{name: "update profile with too short password", handler: updateProfile, userID: int64(1), body: `{"id":1,"firstName":"A","lastName":"B","password":"short"}`, wantStatus: http.StatusBadRequest},
		{name: "update profile with negative quota", handler: updateProfile, userID: int64(1), body: `{"id":1,"firstName":"A","lastName":"B","quota":-1}`, wantStatus: http.StatusBadRequest},
		{name: "update profile with too long first name", handler: updateProfile, userID: int64(1), body: fmt.Sprintf(`{"id":1,"firstName":%q,"lastName":"B"}`, strings.Repeat("a", 65)), wantStatus: http.StatusBadRequest},
		{name: "update password without a user in context", handler: updatePassword, body: `{"password":"newpassword1","currentPassword":"old"}`, wantStatus: http.StatusBadRequest},
		{name: "update password with malformed JSON", handler: updatePassword, userID: int64(1), body: `{`, wantStatus: http.StatusBadRequest},
		{name: "update password without current password", handler: updatePassword, userID: int64(1), body: `{"password":"newpassword1"}`, wantStatus: http.StatusBadRequest},
		{name: "update password with too short new password", handler: updatePassword, userID: int64(1), body: `{"password":"short","currentPassword":"old"}`, wantStatus: http.StatusBadRequest},
		{name: "list users without a user in context", handler: getUsers, wantStatus: http.StatusForbidden},
		{name: "create user without a user in context", handler: createUser, body: `{"email":"a@example.com"}`, wantStatus: http.StatusForbidden},
		{name: "admin password reset without a user in context", handler: adminReset, params: gin.Params{{Key: "userID", Value: "2"}}, wantStatus: http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if w := runHandlerCase(t, tt); w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d (body %q)", w.Code, tt.wantStatus, w.Body.String())
			}
		})
	}
}

func TestSessionHandlersRejectBeforeDB(t *testing.T) {
	t.Parallel()

	list := func(s *Server) gin.HandlerFunc { return s.ListSessions }
	revoke := func(s *Server) gin.HandlerFunc { return s.RevokeSession }
	revokeOthers := func(s *Server) gin.HandlerFunc { return s.RevokeOtherSessions }

	tests := []handlerCase{
		{name: "list without a user in context", handler: list, wantStatus: http.StatusBadRequest},
		{name: "list with a non numeric user id", handler: list, userID: "abc", wantStatus: http.StatusInternalServerError},
		{name: "revoke without a user in context", handler: revoke, params: gin.Params{{Key: "sessionID", Value: "1"}}, wantStatus: http.StatusBadRequest},
		{name: "revoke with a non numeric user id", handler: revoke, userID: "abc", params: gin.Params{{Key: "sessionID", Value: "1"}}, wantStatus: http.StatusInternalServerError},
		{name: "revoke with a non numeric session id", handler: revoke, userID: int64(1), params: gin.Params{{Key: "sessionID", Value: "abc"}}, wantStatus: http.StatusBadRequest},
		{name: "revoke with an empty session id", handler: revoke, userID: int64(1), params: gin.Params{{Key: "sessionID", Value: ""}}, wantStatus: http.StatusBadRequest},
		{name: "revoke with an overflowing session id", handler: revoke, userID: int64(1), params: gin.Params{{Key: "sessionID", Value: "99999999999999999999"}}, wantStatus: http.StatusBadRequest},
		{name: "revoke others without a user in context", handler: revokeOthers, sessionID: "tok", wantStatus: http.StatusBadRequest},
		{name: "revoke others with a non numeric user id", handler: revokeOthers, userID: "abc", sessionID: "tok", wantStatus: http.StatusInternalServerError},
		{name: "revoke others without a current session", handler: revokeOthers, userID: int64(1), wantStatus: http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if w := runHandlerCase(t, tt); w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d (body %q)", w.Code, tt.wantStatus, w.Body.String())
			}
		})
	}
}

func TestPasswordResetHandlersRejectBeforeDB(t *testing.T) {
	t.Parallel()

	forgot := func(s *Server) gin.HandlerFunc { return s.ForgotPassword }
	reset := func(s *Server) gin.HandlerFunc { return s.ResetPassword }

	// Exhaust the limiters for keys unique to this test so ForgotPassword
	// answers without a DB lookup.
	const limitedEmail = "limited-forgot@example.com"
	for range 3 {
		forgotPasswordEmailLimiter.allow(normalizeEmailKey(limitedEmail))
	}
	const limitedIP = "198.51.100.8"
	for range 5 {
		forgotPasswordIPLimiter.allow(limitedIP)
	}

	tests := []handlerCase{
		{name: "forgot with malformed JSON", handler: forgot, body: `{`, wantStatus: http.StatusBadRequest},
		{name: "forgot without email", handler: forgot, body: `{}`, wantStatus: http.StatusBadRequest},
		{
			// Same 204 a registered email gets, so the limit can't be used to
			// enumerate accounts.
			name: "forgot rate limited per account looks like success", handler: forgot,
			body: fmt.Sprintf(`{"email":%q}`, " "+strings.ToUpper(limitedEmail)), remoteAddr: "198.51.100.3:1000",
			wantStatus: http.StatusNoContent,
		},
		{
			name: "forgot rate limited per IP looks like success", handler: forgot,
			body: `{"email":"anyone@example.com"}`, remoteAddr: limitedIP + ":1000",
			wantStatus: http.StatusNoContent,
		},
		{name: "reset with malformed JSON", handler: reset, body: `{`, wantStatus: http.StatusBadRequest},
		{name: "reset without token", handler: reset, body: `{"newPassword":"newpassword1"}`, wantStatus: http.StatusBadRequest},
		{name: "reset without new password", handler: reset, body: `{"token":"abc"}`, wantStatus: http.StatusBadRequest},
		{name: "reset with too short new password", handler: reset, body: `{"token":"abc","newPassword":"short"}`, wantStatus: http.StatusBadRequest},
		{name: "reset with too long new password", handler: reset, body: fmt.Sprintf(`{"token":"abc","newPassword":%q}`, strings.Repeat("a", 129)), wantStatus: http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if w := runHandlerCase(t, tt); w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d (body %q)", w.Code, tt.wantStatus, w.Body.String())
			}
		})
	}
}

func TestLogoutWithoutSessionClearsCookies(t *testing.T) {
	t.Parallel()

	w := runHandlerCase(t, handlerCase{handler: func(s *Server) gin.HandlerFunc { return s.Logout }})
	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}

	cleared := map[string]bool{}
	for _, ck := range w.Result().Cookies() {
		if ck.Value == "" && ck.MaxAge < 0 {
			cleared[ck.Name] = true
		}
	}
	for _, name := range []string{string(shared.USERCOOKIENAME), string(shared.SESSIONCOOKIENAME)} {
		if !cleared[name] {
			t.Errorf("cookie %q was not cleared", name)
		}
	}
}

// These mutate process environment (t.Setenv), so they can't run in parallel.
func TestLoginMetaReportsRegistrationSetting(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want string
	}{
		{name: "enabled", env: "true", want: `"true"`},
		{name: "disabled", env: "false", want: `"false"`},
		{name: "unset defaults to disabled", env: "", want: `"false"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("REGISTRATION_ENABLED", tt.env)
			w := runHandlerCase(t, handlerCase{handler: func(s *Server) gin.HandlerFunc { return s.LoginMeta }})
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
			}
			if !strings.Contains(w.Body.String(), tt.want) {
				t.Errorf("body = %q, want it to contain %s", w.Body.String(), tt.want)
			}
		})
	}
}

func TestRegisterRejectsBeforeDB(t *testing.T) {
	tests := []struct {
		name    string
		enabled string
		body    string
	}{
		{name: "registration disabled", enabled: "false", body: `{"email":"a@example.com","password":"longenoughpw"}`},
		{name: "registration disabled is case insensitive", enabled: "FALSE", body: `{"email":"a@example.com","password":"longenoughpw"}`},
		{name: "registration unset defaults to disabled", enabled: "", body: `{"email":"a@example.com","password":"longenoughpw"}`},
		{name: "malformed JSON", enabled: "true", body: `{`},
		{name: "missing email", enabled: "true", body: `{"password":"longenoughpw"}`},
		{name: "missing password", enabled: "true", body: `{"email":"a@example.com"}`},
		{name: "too short password", enabled: "true", body: `{"email":"a@example.com","password":"short"}`},
		{name: "too long first name", enabled: "true", body: fmt.Sprintf(`{"email":"a@example.com","password":"longenoughpw","firstName":%q}`, strings.Repeat("a", 65))},
		{name: "email that is not an address", enabled: "true", body: `{"email":"not-an-email","password":"longenoughpw"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("REGISTRATION_ENABLED", tt.enabled)
			w := runHandlerCase(t, handlerCase{handler: func(s *Server) gin.HandlerFunc { return s.Register }, body: tt.body})
			if w.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want %d (body %q)", w.Code, http.StatusBadRequest, w.Body.String())
			}
		})
	}
}
