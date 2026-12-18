package apitests

import (
	"net/http"
	"testing"

	"github.com/binary141/avenue/sdk"
)

// The admin-only canLogin flag on PATCH /v1/user/:userID. Each subtest builds
// on the previous one: the account is disabled, then re-enabled, and the admin
// is left as it was.
func TestAdminDisablesSignIn(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	adminH := uaAdmin(t, client)
	admin, err := client.GetProfile(adminH)
	if err != nil {
		t.Fatalf("GetProfile(admin): %v", err)
	}

	_, created := adminCreateUser(t, client, adminH)
	email := created.Email
	target, targetH := uaLogin(t, client, email, uaPassword, false)
	activeH := targetH

	t.Run("admin disables sign-in", func(t *testing.T) {
		updated, err := client.UpdateProfile(adminH, sdk.UpdateProfileRequest{ID: target.UserID, CanLogin: ptr(false)})
		if err != nil {
			t.Fatalf("UpdateProfile(canLogin=false): %v", err)
		}
		if updated.CanLogin {
			t.Errorf("CanLogin = true after disabling, want false")
		}
	})

	t.Run("sessions opened before the change stop working", func(t *testing.T) {
		_, err := client.GetProfile(targetH)
		wantStatus(t, "profile with a session from before the disable", err, http.StatusUnauthorized)
	})

	t.Run("new sign-ins are refused", func(t *testing.T) {
		_, err := uaTryLogin(t, client, sdk.LoginRequest{Email: email, Password: uaPassword}, false)
		wantStatus(t, "login while disabled", err, http.StatusForbidden)
	})

	t.Run("admin re-enables sign-in", func(t *testing.T) {
		updated, err := client.UpdateProfile(adminH, sdk.UpdateProfileRequest{ID: target.UserID, CanLogin: ptr(true)})
		if err != nil {
			t.Fatalf("UpdateProfile(canLogin=true): %v", err)
		}
		if !updated.CanLogin {
			t.Errorf("CanLogin = false after re-enabling, want true")
		}
		// Signing in again works, and gives a session for the steps that follow.
		_, activeH = uaLogin(t, client, email, uaPassword, false)
	})

	t.Run("admin cannot disable their own sign-in", func(t *testing.T) {
		_, err := client.UpdateProfile(adminH, sdk.UpdateProfileRequest{ID: admin.ID, CanLogin: ptr(false)})
		wantStatus(t, "self-disable", err, http.StatusConflict)

		profile, err := client.GetProfile(adminH)
		if err != nil {
			t.Fatalf("GetProfile(admin) after refused self-disable: %v", err)
		}
		if !profile.CanLogin {
			t.Errorf("admin CanLogin = false after a refused self-disable")
		}
	})

	t.Run("non-admin's change to its own sign-in is ignored", func(t *testing.T) {
		updated, err := client.UpdateProfile(activeH, sdk.UpdateProfileRequest{ID: target.UserID, CanLogin: ptr(false)})
		if err != nil {
			t.Fatalf("UpdateProfile by a non-admin: %v", err)
		}
		if !updated.CanLogin {
			t.Errorf("non-admin disabled its own sign-in; only admins may change canLogin")
		}
	})
}
