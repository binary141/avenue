package apitests

import (
	"net/http"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/binary141/avenue/sdk"
)

const (
	// Slack for comparing server-computed session expiry against the clock
	// here; far larger than any realistic request latency.
	uaExpirySlack = 2 * time.Minute

	// Session windows the server grants (handlers.SessionRollingWindow and
	// handlers.MobileSessionRollingWindow). api-tests only use the SDK, so
	// they're restated here.
	// Fallback for servers running the default per-IP login limit of 20 a
	// minute; set LOGIN_IP_MAX_ATTEMPTS on the server (as CI does) to avoid
	// ever waiting.
	uaRateLimitWait = 75 * time.Second
	uaRateLimitPoll = 2 * time.Second

	uaWebWindow    = 15 * time.Minute
	uaMobileWindow = 90 * 24 * time.Hour
)

// uaRegister registers a throwaway account and skips the test when the
// server doesn't allow self registration.
func uaRegister(t *testing.T, client *sdk.Client) string {
	t.Helper()

	meta, err := client.LoginMeta(http.Header{})
	if err != nil {
		t.Fatalf("LoginMeta: %v", err)
	}
	if meta.RegistrationEnabled != "true" {
		t.Skip("skipping: registration disabled, can't create a throwaway account")
	}

	return registerUser(t, client)
}

// uaTryLogin logs in, waiting out the server's per-IP login rate limit (429)
// rather than failing: this suite logs in more often than one window allows,
// and other test files share the same limit.
func uaTryLogin(t *testing.T, client *sdk.Client, req sdk.LoginRequest, mobile bool) (sdk.V1LoginResponse, error) {
	t.Helper()

	if mobile {
		req.ClientType = sdk.LoginClientTypeMobile
	}

	var resp sdk.V1LoginResponse
	var err error
	waitUntil(t, uaRateLimitWait, uaRateLimitPoll, "the login rate limit to clear", func() bool {
		resp, err = client.Login(http.Header{}, req)
		return !isStatus(err, http.StatusTooManyRequests)
	})
	return resp, err
}

func uaLogin(t *testing.T, client *sdk.Client, email, password string, mobile bool) (sdk.V1LoginResponse, http.Header) {
	t.Helper()

	resp, err := uaTryLogin(t, client, sdk.LoginRequest{Email: email, Password: password}, mobile)
	if err != nil {
		t.Fatalf("login as %s (mobile=%v): %v", email, mobile, err)
	}
	return resp, authHeader(resp.SessionID)
}

func uaFindSession(sessions []sdk.SessionInfo, id int64) (sdk.SessionInfo, bool) {
	for _, s := range sessions {
		if s.ID == id {
			return s, true
		}
	}
	return sdk.SessionInfo{}, false
}

func TestRegisterValidation(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	email := uaRegister(t, client)

	tests := []struct {
		name   string
		req    sdk.RegisterRequest
		status int
	}{
		{name: "duplicate email", req: sdk.RegisterRequest{Email: email, Password: uaPassword}, status: http.StatusConflict},
		{name: "email that is not an address", req: sdk.RegisterRequest{Email: "not-an-email", Password: uaPassword}, status: http.StatusBadRequest},
		{name: "too short password", req: sdk.RegisterRequest{Email: uniqueName("short") + "@example.com", Password: "short"}, status: http.StatusBadRequest},
		{name: "missing email", req: sdk.RegisterRequest{Password: uaPassword}, status: http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := client.Register(http.Header{}, tt.req)
			wantStatus(t, "Register", err, tt.status)
		})
	}
}

func TestRegisteredUserProfile(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	email := uaRegister(t, client)
	login, h := uaLogin(t, client, email, uaPassword, false)
	logoutOnCleanup(t, client, h)

	profile, err := client.GetProfile(h)
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	if profile.ID != login.UserID || profile.Email != email {
		t.Errorf("profile = {ID:%d Email:%q}, want {ID:%d Email:%q}", profile.ID, profile.Email, login.UserID, email)
	}
	if profile.IsAdmin {
		t.Error("self registered user must not be an admin")
	}
	if !profile.CanLogin {
		t.Error("self registered user should be able to log in")
	}
	if profile.Password != "" || login.UserData.Password != "" {
		t.Error("password hash must never be sent to clients")
	}
}

func TestLoginFailures(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	email := uaRegister(t, client)

	tests := []struct {
		name   string
		mobile bool
		req    sdk.LoginRequest
		status int
	}{
		{name: "unknown user", req: sdk.LoginRequest{Email: uniqueName("nobody") + "@example.com", Password: uaPassword}, status: http.StatusUnauthorized},
		{name: "wrong password", req: sdk.LoginRequest{Email: email, Password: "WrongPassw0rd!"}, status: http.StatusUnauthorized},
		{name: "mobile wrong password", mobile: true, req: sdk.LoginRequest{Email: email, Password: "WrongPassw0rd!"}, status: http.StatusUnauthorized},
		{name: "too short password is rejected as malformed", req: sdk.LoginRequest{Email: email, Password: "short"}, status: http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := uaTryLogin(t, client, tt.req, tt.mobile)
			wantStatus(t, "login", err, tt.status)
		})
	}
}

func TestSecuredRoutesRequireSession(t *testing.T) {
	t.Parallel()
	client := testClient(t)

	bad := authHeader("not-a-real-session")
	tests := []struct {
		name string
		call func(h http.Header) error
	}{
		{"get profile", func(h http.Header) error { _, err := client.GetProfile(h); return err }},
		{"list sessions", func(h http.Header) error { _, err := client.ListSessions(h); return err }},
		{"revoke other sessions", func(h http.Header) error { return client.RevokeOtherSessions(h) }},
		{"update password", func(h http.Header) error { _, err := client.UpdatePassword(h, "x", uaPassword); return err }},
		{"list users", func(h http.Header) error { _, err := client.GetUsers(h); return err }},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/no header", func(t *testing.T) {
			t.Parallel()
			wantStatus(t, tt.name, tt.call(http.Header{}), http.StatusUnauthorized)
		})
		t.Run(tt.name+"/unknown session", func(t *testing.T) {
			t.Parallel()
			wantStatus(t, tt.name, tt.call(bad), http.StatusUnauthorized)
		})
	}
}

func TestLogoutEndsSession(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	email := uaRegister(t, client)
	_, h := uaLogin(t, client, email, uaPassword, false)

	if _, err := client.GetProfile(h); err != nil {
		t.Fatalf("GetProfile before logout: %v", err)
	}
	if _, err := client.Logout(h); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	_, err := client.GetProfile(h)
	wantStatus(t, "GetProfile after logout", err, http.StatusUnauthorized)
}

func TestSessionLifecycle(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	email := uaRegister(t, client)

	_, webH := uaLogin(t, client, email, uaPassword, false)
	_, mobileH := uaLogin(t, client, email, uaPassword, true)
	_, web2H := uaLogin(t, client, email, uaPassword, false)
	logoutOnCleanup(t, client, webH, mobileH, web2H)

	sessions, err := client.ListSessions(webH)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 3 {
		t.Fatalf("len(sessions) = %d, want 3", len(sessions))
	}

	var current, mobile sdk.SessionInfo
	currentCount, mobileCount := 0, 0
	now := time.Now()
	for _, s := range sessions {
		if s.IsCurrent {
			currentCount++
			current = s
		}
		if s.ClientType == "mobile" {
			mobileCount++
			mobile = s
			if want := now.Add(uaMobileWindow); s.ExpiresAt.Before(want.Add(-uaExpirySlack)) || s.ExpiresAt.After(want.Add(uaExpirySlack)) {
				t.Errorf("mobile session expires at %v, want about %v", s.ExpiresAt, want)
			}
			continue
		}
		if s.ClientType != "web" {
			t.Errorf("session %d client type = %q, want web or mobile", s.ID, s.ClientType)
		}
		if limit := now.Add(uaWebWindow + uaExpirySlack); s.ExpiresAt.After(limit) {
			t.Errorf("web session %d expires at %v, want within %v of now", s.ID, s.ExpiresAt, uaWebWindow)
		}
	}
	if currentCount != 1 || current.ClientType != "web" {
		t.Errorf("current sessions = %d (client type %q), want exactly 1 web session", currentCount, current.ClientType)
	}
	if mobileCount != 1 {
		t.Fatalf("mobile sessions = %d, want 1", mobileCount)
	}

	// These subtests run in order, not in parallel: each one changes the
	// account's session list that the next one asserts on.
	t.Run("current session cannot be revoked", func(t *testing.T) {
		wantStatus(t, "RevokeSession(current)", client.RevokeSession(webH, current.ID), http.StatusBadRequest)
		if _, err := client.GetProfile(webH); err != nil {
			t.Errorf("current session stopped working after a rejected revoke: %v", err)
		}
	})

	t.Run("revoking another session ends only that session", func(t *testing.T) {
		if err := client.RevokeSession(webH, mobile.ID); err != nil {
			t.Fatalf("RevokeSession(mobile): %v", err)
		}
		_, err := client.GetProfile(mobileH)
		wantStatus(t, "GetProfile with revoked session", err, http.StatusUnauthorized)

		after, err := client.ListSessions(webH)
		if err != nil {
			t.Fatalf("ListSessions: %v", err)
		}
		if len(after) != 2 {
			t.Errorf("len(sessions) after revoke = %d, want 2", len(after))
		}
		if _, found := uaFindSession(after, mobile.ID); found {
			t.Error("revoked session is still listed")
		}
	})

	t.Run("revoke others keeps the current session", func(t *testing.T) {
		if err := client.RevokeOtherSessions(webH); err != nil {
			t.Fatalf("RevokeOtherSessions: %v", err)
		}
		_, err := client.GetProfile(web2H)
		wantStatus(t, "GetProfile with revoked session", err, http.StatusUnauthorized)

		after, err := client.ListSessions(webH)
		if err != nil {
			t.Fatalf("ListSessions: %v", err)
		}
		if len(after) != 1 || !after[0].IsCurrent || after[0].ID != current.ID {
			t.Errorf("sessions after revoke others = %+v, want only the current session %d", after, current.ID)
		}
	})
}

func TestRevokeSessionIsScopedToOwner(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	aliceMail := uaRegister(t, client)
	bobMail := uaRegister(t, client)

	_, aliceH := uaLogin(t, client, aliceMail, uaPassword, false)
	_, bobH := uaLogin(t, client, bobMail, uaPassword, false)
	logoutOnCleanup(t, client, aliceH, bobH)

	aliceSessions, err := client.ListSessions(aliceH)
	if err != nil || len(aliceSessions) != 1 {
		t.Fatalf("alice ListSessions = %v, %v; want exactly 1 session", aliceSessions, err)
	}
	bobSessions, err := client.ListSessions(bobH)
	if err != nil || len(bobSessions) != 1 {
		t.Fatalf("bob ListSessions = %v, %v; want exactly 1 session", bobSessions, err)
	}
	if _, found := uaFindSession(bobSessions, aliceSessions[0].ID); found {
		t.Fatal("bob can see alice's session")
	}

	// The delete is scoped by user, so it is accepted but must not match
	// alice's row.
	if err := client.RevokeSession(bobH, aliceSessions[0].ID); err != nil {
		t.Fatalf("RevokeSession(alice's session as bob): %v", err)
	}
	if _, err := client.GetProfile(aliceH); err != nil {
		t.Errorf("alice's session was revoked by bob: %v", err)
	}

	// Revoking others only touches the caller's own sessions.
	if err := client.RevokeOtherSessions(bobH); err != nil {
		t.Fatalf("RevokeOtherSessions: %v", err)
	}
	if _, err := client.GetProfile(aliceH); err != nil {
		t.Errorf("alice's session was revoked by bob's RevokeOtherSessions: %v", err)
	}
}

func TestUpdatePassword(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	email := uaRegister(t, client)

	_, h := uaLogin(t, client, email, uaPassword, false)
	_, otherH := uaLogin(t, client, email, uaPassword, false)
	logoutOnCleanup(t, client, h, otherH)

	const newPassword = "An0therSecretPassw0rd!"

	// Sequential subtests: the last one changes the password and revokes
	// sessions, which the earlier ones rely on being untouched.
	t.Run("wrong current password is rejected", func(t *testing.T) {
		_, err := client.UpdatePassword(h, "WrongPassw0rd!", newPassword)
		wantStatus(t, "UpdatePassword", err, http.StatusUnauthorized)
	})

	t.Run("too short new password is rejected", func(t *testing.T) {
		_, err := client.UpdatePassword(h, uaPassword, "short")
		wantStatus(t, "UpdatePassword", err, http.StatusBadRequest)
	})

	t.Run("change keeps current session, revokes others, swaps the password", func(t *testing.T) {
		if _, err := client.UpdatePassword(h, uaPassword, newPassword); err != nil {
			t.Fatalf("UpdatePassword: %v", err)
		}
		if _, err := client.GetProfile(h); err != nil {
			t.Errorf("current session was revoked by its own password change: %v", err)
		}
		_, err := client.GetProfile(otherH)
		wantStatus(t, "GetProfile on other session", err, http.StatusUnauthorized)

		_, err = uaTryLogin(t, client, sdk.LoginRequest{Email: email, Password: uaPassword}, false)
		wantStatus(t, "Login with old password", err, http.StatusUnauthorized)

		_, newH := uaLogin(t, client, email, newPassword, false)
		logout(t, client, newH)
	})
}

func TestUpdateProfile(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	email := uaRegister(t, client)
	otherEmail := uaRegister(t, client)
	login, h := uaLogin(t, client, email, uaPassword, false)
	logoutOnCleanup(t, client, h)

	// Sequential subtests: they build on one another's changes to the same
	// profile (names, then email).
	t.Run("update own names", func(t *testing.T) {
		updated, err := client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, FirstName: ptr("Ada"), LastName: ptr("Lovelace")})
		if err != nil {
			t.Fatalf("UpdateProfile: %v", err)
		}
		if updated.FirstName != "Ada" || updated.LastName != "Lovelace" || updated.Email != email {
			t.Errorf("updated = %+v, want names changed and email untouched", updated)
		}
		profile, err := client.GetProfile(h)
		if err != nil {
			t.Fatalf("GetProfile: %v", err)
		}
		if profile.FirstName != "Ada" || profile.LastName != "Lovelace" {
			t.Errorf("profile names = %q %q, want them persisted", profile.FirstName, profile.LastName)
		}
	})

	t.Run("partial update leaves omitted names untouched", func(t *testing.T) {
		updated, err := client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, FirstName: ptr("Grace")})
		if err != nil {
			t.Fatalf("UpdateProfile with only a first name: %v", err)
		}
		if updated.FirstName != "Grace" || updated.LastName != "Lovelace" {
			t.Errorf("names = %q %q, want Grace Lovelace", updated.FirstName, updated.LastName)
		}
	})

	t.Run("email already used by another account", func(t *testing.T) {
		_, err := client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, Email: ptr(otherEmail)})
		wantStatus(t, "UpdateProfile", err, http.StatusConflict)
	})

	t.Run("setting your own email to its current value is not a conflict", func(t *testing.T) {
		if _, err := client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, Email: ptr(email)}); err != nil {
			t.Errorf("UpdateProfile: %v", err)
		}
	})

	// A stolen session must not be enough to move the account to an address
	// the thief controls (and then reset its password).
	t.Run("changing your own email needs your current password", func(t *testing.T) {
		newEmail := uniqueName("renamed") + "@example.com"

		_, err := client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, Email: ptr(newEmail)})
		wantStatus(t, "UpdateProfile email without current password", err, http.StatusBadRequest)

		_, err = client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, Email: ptr(newEmail), CurrentPassword: ptr("WrongPassw0rd!")})
		wantStatus(t, "UpdateProfile email with a wrong current password", err, http.StatusUnauthorized)

		profile, err := client.GetProfile(h)
		if err != nil {
			t.Fatalf("GetProfile: %v", err)
		}
		if profile.Email != email {
			t.Errorf("email = %q after refused changes, want it unchanged (%q)", profile.Email, email)
		}
	})

	t.Run("change email to a free address", func(t *testing.T) {
		newEmail := uniqueName("renamed") + "@example.com"
		updated, err := client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, Email: ptr(newEmail), CurrentPassword: ptr(uaPassword)})
		if err != nil {
			t.Fatalf("UpdateProfile: %v", err)
		}
		if updated.Email != newEmail {
			t.Errorf("email = %q, want %q", updated.Email, newEmail)
		}
	})

	t.Run("an admin changes another user's email without their password", func(t *testing.T) {
		adminH := uaAdmin(t, client)
		newEmail := uniqueName("admin-renamed") + "@example.com"
		updated, err := client.UpdateProfileByID(adminH, strconv.FormatInt(login.UserID, 10), sdk.UpdateProfileRequest{ID: login.UserID, Email: ptr(newEmail)})
		if err != nil {
			t.Fatalf("admin UpdateProfileByID: %v", err)
		}
		if updated.Email != newEmail {
			t.Errorf("email = %q, want %q", updated.Email, newEmail)
		}
	})

	t.Run("invalid email", func(t *testing.T) {
		_, err := client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, Email: ptr("not-an-email")})
		wantStatus(t, "UpdateProfile", err, http.StatusBadRequest)
	})
}

func TestUpdateProfileCannotEscalateOrTargetOthers(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	login, h := uaLogin(t, client, uaRegister(t, client), uaPassword, false)
	other, otherH := uaLogin(t, client, uaRegister(t, client), uaPassword, false)
	logoutOnCleanup(t, client, h, otherH)

	t.Run("non-admin cannot edit another user", func(t *testing.T) {
		t.Parallel()
		_, err := client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: other.UserID, FirstName: ptr("Mallory")})
		wantStatus(t, "UpdateProfile(other user)", err, http.StatusForbidden)

		profile, err := client.GetProfile(otherH)
		if err != nil {
			t.Fatalf("GetProfile: %v", err)
		}
		if profile.FirstName == "Mallory" {
			t.Error("other user's profile was changed by a non-admin")
		}
	})

	t.Run("non-admin cannot grant themselves admin or quota", func(t *testing.T) {
		t.Parallel()
		isAdmin, quota := true, int64(1)
		updated, err := client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, IsAdmin: &isAdmin, Quota: &quota})
		if err != nil {
			t.Fatalf("UpdateProfile: %v", err)
		}
		if updated.IsAdmin {
			t.Error("non-admin promoted themselves to admin")
		}
		if updated.Quota == quota {
			t.Errorf("non-admin changed their own quota to %d", quota)
		}
	})
}

func TestUpdateProfilePassword(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	email := uaRegister(t, client)
	login, h := uaLogin(t, client, email, uaPassword, false)
	logoutOnCleanup(t, client, h)

	const newPassword = "An0therSecretPassw0rd!"

	// Sequential subtests: the last one changes the password and revokes
	// other sessions, which the earlier ones rely on being untouched.
	t.Run("requires the current password", func(t *testing.T) {
		_, err := client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, Password: ptr(newPassword)})
		wantStatus(t, "UpdateProfile without current password", err, http.StatusBadRequest)

		_, err = client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, Password: ptr(newPassword), CurrentPassword: ptr("WrongPassw0rd!")})
		wantStatus(t, "UpdateProfile with wrong current password", err, http.StatusUnauthorized)
	})

	t.Run("works with the current password", func(t *testing.T) {
		_, staleH := uaLogin(t, client, email, uaPassword, false)
		if _, err := client.UpdateProfile(h, sdk.UpdateProfileRequest{ID: login.UserID, Password: ptr(newPassword), CurrentPassword: ptr(uaPassword)}); err != nil {
			t.Fatalf("UpdateProfile: %v", err)
		}
		if _, err := client.GetProfile(h); err != nil {
			t.Errorf("current session was revoked by its own password change: %v", err)
		}
		_, err := client.GetProfile(staleH)
		wantStatus(t, "GetProfile on a session opened before the password change", err, http.StatusUnauthorized)
		_, newH := uaLogin(t, client, email, newPassword, false)
		logout(t, client, newH)
	})
}

func TestForgotAndResetPassword(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	email := uaRegister(t, client)

	t.Run("forgot password never reveals whether the account exists", func(t *testing.T) {
		t.Parallel()
		if err := client.ForgotPassword(http.Header{}, uniqueName("ghost")+"@example.com"); err != nil {
			t.Errorf("ForgotPassword for an unknown email: %v", err)
		}
		if err := client.ForgotPassword(http.Header{}, email); err != nil {
			t.Errorf("ForgotPassword for a known email: %v", err)
		}
	})

	t.Run("reset with an unknown token is rejected", func(t *testing.T) {
		t.Parallel()
		err := client.ResetPassword(http.Header{}, "00000000-0000-0000-0000-000000000000", "An0therSecretPassw0rd!")
		wantStatus(t, "ResetPassword", err, http.StatusBadRequest)
	})

	t.Run("reset with a malformed token is rejected", func(t *testing.T) {
		t.Parallel()
		err := client.ResetPassword(http.Header{}, "not-a-uuid", "An0therSecretPassw0rd!")
		wantStatus(t, "ResetPassword", err, http.StatusBadRequest)
	})

	t.Run("password is unchanged after a failed reset", func(t *testing.T) {
		t.Parallel()
		_, h := uaLogin(t, client, email, uaPassword, false)
		logout(t, client, h)
	})
}

// uaAdmin logs in as an admin, skipping the test when no admin credentials
// work (registration-only servers have just the seeded root user).
func uaAdmin(t *testing.T, client *sdk.Client) http.Header {
	t.Helper()

	email := getenv("AVENUE_TEST_ADMIN_EMAIL", "root@gmail.com")
	password := getenv("AVENUE_TEST_ADMIN_PASSWORD", "password")
	if v := os.Getenv("AVENUE_TEST_EMAIL"); v != "" && os.Getenv("AVENUE_TEST_ADMIN_EMAIL") == "" {
		email, password = v, os.Getenv("AVENUE_TEST_PASSWORD")
	}

	resp, err := uaTryLogin(t, client, sdk.LoginRequest{Email: email, Password: password}, false)
	if err != nil {
		t.Skipf("skipping: could not log in as admin %s (set AVENUE_TEST_ADMIN_EMAIL/AVENUE_TEST_ADMIN_PASSWORD): %v", email, err)
	}
	h := authHeader(resp.SessionID)
	logoutOnCleanup(t, client, h)

	if !resp.UserData.IsAdmin {
		t.Skipf("skipping: %s is not an admin", email)
	}
	return h
}

func TestAdminOnlyRoutesRejectNonAdmins(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	email := uaRegister(t, client)
	login, h := uaLogin(t, client, email, uaPassword, false)
	logoutOnCleanup(t, client, h)

	password := uaPassword
	tests := []struct {
		name string
		call func() error
	}{
		{"list users", func() error { _, err := client.GetUsers(h); return err }},
		{"create user", func() error {
			_, err := client.CreateUser(h, sdk.CreateUserRequest{Email: uniqueName("nope") + "@example.com", Password: &password, FirstName: "No", LastName: "Pe"})
			return err
		}},
		{"send password reset", func() error { return client.AdminSendPasswordReset(h, "1") }},
		{"send password reset to self", func() error { return client.AdminSendPasswordReset(h, strconv.FormatInt(login.UserID, 10)) }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			wantStatus(t, tt.name, tt.call(), http.StatusForbidden)
		})
	}
}

// adminCreateUser has the admin create a throwaway user and returns the
// request used, so a test can repeat it, along with the created account.
func adminCreateUser(t *testing.T, client *sdk.Client, adminH http.Header) (sdk.CreateUserRequest, sdk.User) {
	t.Helper()

	password := uaPassword
	req := sdk.CreateUserRequest{Email: uniqueName("created") + "@example.com", Password: &password, FirstName: "Made", LastName: "ByAdmin"}

	users, err := client.CreateUser(adminH, req)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	for _, u := range users {
		if u.Email == req.Email {
			return req, u
		}
	}
	t.Fatalf("created user %s is missing from the returned list of %d users", req.Email, len(users))
	return req, sdk.User{}
}

func TestAdminCreateUser(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	adminH := uaAdmin(t, client)
	createReq, created := adminCreateUser(t, client, adminH)

	if created.IsAdmin || !created.CanLogin {
		t.Errorf("created user = %+v, want a non-admin who can log in", created)
	}

	t.Run("created user can log in", func(t *testing.T) {
		t.Parallel()
		_, h := uaLogin(t, client, createReq.Email, uaPassword, false)
		logout(t, client, h)
	})

	t.Run("duplicate email is a conflict", func(t *testing.T) {
		t.Parallel()
		_, err := client.CreateUser(adminH, createReq)
		wantStatus(t, "CreateUser", err, http.StatusConflict)
	})

	t.Run("a password is required when no invite email is sent", func(t *testing.T) {
		t.Parallel()
		_, err := client.CreateUser(adminH, sdk.CreateUserRequest{Email: uniqueName("nopw") + "@example.com", FirstName: "No", LastName: "Pw"})
		wantStatus(t, "CreateUser", err, http.StatusBadRequest)
	})

	t.Run("invite without a password creates a user", func(t *testing.T) {
		t.Parallel()
		inviteEmail := uniqueName("invited") + "@example.com"
		users, err := client.CreateUser(adminH, sdk.CreateUserRequest{Email: inviteEmail, FirstName: "In", LastName: "Vited", SendEmail: true})
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		if !slices.ContainsFunc(users, func(u sdk.User) bool { return u.Email == inviteEmail }) {
			t.Errorf("invited user %s is missing from the returned list", inviteEmail)
		}
	})

	t.Run("list users includes the created user and no password hashes", func(t *testing.T) {
		t.Parallel()
		all, err := client.GetUsers(adminH)
		if err != nil {
			t.Fatalf("GetUsers: %v", err)
		}
		for _, u := range all {
			if u.Password != "" {
				t.Errorf("user %d listed with a password hash", u.ID)
			}
		}
		if !slices.ContainsFunc(all, func(u sdk.User) bool { return u.ID == created.ID }) {
			t.Errorf("user %d missing from GetUsers (%d users)", created.ID, len(all))
		}
	})
}

func TestAdminUpdateUser(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	adminH := uaAdmin(t, client)
	createReq, created := adminCreateUser(t, client, adminH)

	t.Run("admin sets quota and resets password without the current password", func(t *testing.T) {
		const newPassword = "An0therSecretPassw0rd!"
		quota := int64(12345)
		updated, err := client.UpdateProfile(adminH, sdk.UpdateProfileRequest{ID: created.ID, Quota: &quota, Password: ptr(newPassword)})
		if err != nil {
			t.Fatalf("UpdateProfile: %v", err)
		}
		if updated.Quota != quota {
			t.Errorf("quota = %d, want %d", updated.Quota, quota)
		}
		_, err = uaTryLogin(t, client, sdk.LoginRequest{Email: createReq.Email, Password: uaPassword}, false)
		wantStatus(t, "Login with the old password", err, http.StatusUnauthorized)
		_, h := uaLogin(t, client, createReq.Email, newPassword, false)
		logout(t, client, h)
	})

	t.Run("admin can promote and demote another user", func(t *testing.T) {
		yes, no := true, false
		promoted, err := client.UpdateProfile(adminH, sdk.UpdateProfileRequest{ID: created.ID, IsAdmin: &yes})
		if err != nil || !promoted.IsAdmin {
			t.Fatalf("promote: user = %+v, err = %v", promoted, err)
		}
		demoted, err := client.UpdateProfile(adminH, sdk.UpdateProfileRequest{ID: created.ID, IsAdmin: &no})
		if err != nil || demoted.IsAdmin {
			t.Fatalf("demote: user = %+v, err = %v", demoted, err)
		}
	})
}

func TestAdminSendPasswordReset(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	adminH := uaAdmin(t, client)
	_, created := adminCreateUser(t, client, adminH)

	tests := []struct {
		name   string
		userID string
		status int
	}{
		{name: "unknown user is not found", userID: "999999999", status: http.StatusNotFound},
		{name: "non numeric user id is a bad request", userID: "abc", status: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			wantStatus(t, "AdminSendPasswordReset", client.AdminSendPasswordReset(adminH, tt.userID), tt.status)
		})
	}

	t.Run("unconfigured email is reported as unavailable", func(t *testing.T) {
		t.Parallel()
		err := client.AdminSendPasswordReset(adminH, strconv.FormatInt(created.ID, 10))
		if err == nil {
			return // email is configured on this server
		}
		wantStatus(t, "AdminSendPasswordReset", err, http.StatusServiceUnavailable)
	})
}
