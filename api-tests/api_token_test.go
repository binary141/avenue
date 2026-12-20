package apitests

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/binary141/avenue/sdk"
)

// mustCreateAPIToken creates a token with the session in h and returns it
// along with the header that authenticates with it.
func mustCreateAPIToken(t *testing.T, client *sdk.Client, h http.Header, req sdk.CreateAPITokenRequest) (sdk.CreatedAPIToken, http.Header) {
	t.Helper()

	created, err := client.CreateAPIToken(h, req)
	if err != nil {
		t.Fatalf("CreateAPIToken(%q): %v", req.Name, err)
	}
	return created, authHeader(created.Token)
}

// TestAPITokenLifecycle creates a token, uses it, and revokes it. The
// subtests build on each other, so they run in order.
func TestAPITokenLifecycle(t *testing.T) {
	t.Parallel()
	client, session, email := authedUser(t)

	created, tokenH := mustCreateAPIToken(t, client, session, sdk.CreateAPITokenRequest{Name: "ci"})

	t.Run("token is returned once, with its prefix", func(t *testing.T) {
		if !strings.HasPrefix(created.Token, sdk.APITokenPrefix) {
			t.Errorf("token %q doesn't start with %q", created.Token, sdk.APITokenPrefix)
		}
		if !strings.HasPrefix(created.Token, created.Prefix) || len(created.Prefix) >= len(created.Token) {
			t.Errorf("prefix %q isn't a proper prefix of the token", created.Prefix)
		}
		if created.Name != "ci" || created.ExpiresAt != nil || created.LastUsedAt != nil {
			t.Errorf("created = %+v, want name ci, no expiry, never used", created.APIToken)
		}
	})

	t.Run("token authenticates as its owner", func(t *testing.T) {
		profile, err := client.GetProfile(tokenH)
		if err != nil {
			t.Fatalf("GetProfile with token: %v", err)
		}
		if profile.Email != email {
			t.Errorf("token authenticated as %s, want %s", profile.Email, email)
		}

		// Cleaned up with the session: the token is revoked further down.
		file, err := client.UploadFileChunked(tokenH, "via-token.txt", strings.NewReader("hello"), 5, "")
		if err != nil {
			t.Fatalf("UploadFileChunked with token: %v", err)
		}
		cleanupFile(t, client, session, file.UUID)
		resp, err := client.DownloadFile(tokenH, file.UUID)
		if err != nil {
			t.Fatalf("DownloadFile with token: %v", err)
		}
		if body := string(readBody(t, resp)); body != "hello" {
			t.Errorf("downloaded %q, want hello", body)
		}
	})

	t.Run("token requests set no cookies", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, baseURL()+"/v1/ping", nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header = tokenH.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("ping with token: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		_, _ = io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("ping with token: status %d", resp.StatusCode)
		}
		if cookies := resp.Cookies(); len(cookies) != 0 {
			t.Errorf("token request set %d cookies, want none", len(cookies))
		}
	})

	t.Run("listing shows the token's use but never the token", func(t *testing.T) {
		tokens, err := client.ListAPITokens(session)
		if err != nil {
			t.Fatalf("ListAPITokens: %v", err)
		}
		if len(tokens) != 1 {
			t.Fatalf("ListAPITokens returned %d tokens, want 1", len(tokens))
		}
		if tokens[0].ID != created.ID || tokens[0].Prefix != created.Prefix {
			t.Errorf("listed %+v, want id %d prefix %s", tokens[0], created.ID, created.Prefix)
		}
		if tokens[0].LastUsedAt == nil || tokens[0].LastUsedIP == "" {
			t.Errorf("listed token has no last use after being used: %+v", tokens[0])
		}
	})

	t.Run("revoked token stops working", func(t *testing.T) {
		if err := client.RevokeAPIToken(session, created.ID); err != nil {
			t.Fatalf("RevokeAPIToken: %v", err)
		}
		_, err := client.GetProfile(tokenH)
		wantStatus(t, "profile with a revoked token", err, http.StatusUnauthorized)

		err = client.RevokeAPIToken(session, created.ID)
		wantStatus(t, "revoking it again", err, http.StatusNotFound)
	})
}

// A token can do what its owner can, except manage the account's
// credentials, so a leaked token can't mint more tokens or lock its owner out.
func TestAPITokenCannotManageCredentials(t *testing.T) {
	t.Parallel()
	client, session := authedClient(t)
	_, tokenH := mustCreateAPIToken(t, client, session, sdk.CreateAPITokenRequest{Name: "limited"})

	calls := map[string]func() error{
		"list tokens": func() error { _, err := client.ListAPITokens(tokenH); return err },
		"create token": func() error {
			_, err := client.CreateAPIToken(tokenH, sdk.CreateAPITokenRequest{Name: "more"})
			return err
		},
		"revoke token":   func() error { return client.RevokeAPIToken(tokenH, 1) },
		"list sessions":  func() error { _, err := client.ListSessions(tokenH); return err },
		"revoke others":  func() error { return client.RevokeOtherSessions(tokenH) },
		"logout":         func() error { _, err := client.Logout(tokenH); return err },
		"password":       func() error { _, err := client.UpdatePassword(tokenH, uaPassword, "AnotherPassw0rd!"); return err },
		"revoke session": func() error { return client.RevokeSession(tokenH, 1) },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			wantStatus(t, name+" with a token", call(), http.StatusForbidden)
		})
	}
}

func TestAPITokenOwnership(t *testing.T) {
	t.Parallel()
	client, alice := authedClient(t)
	_, bob := authedClient(t)

	created, _ := mustCreateAPIToken(t, client, alice, sdk.CreateAPITokenRequest{Name: "alice's"})

	err := client.RevokeAPIToken(bob, created.ID)
	wantStatus(t, "revoking another user's token", err, http.StatusNotFound)

	tokens, err := client.ListAPITokens(bob)
	if err != nil {
		t.Fatalf("ListAPITokens (bob): %v", err)
	}
	if len(tokens) != 0 {
		t.Errorf("bob sees %d tokens, want 0", len(tokens))
	}
}

func TestAPITokenValidation(t *testing.T) {
	t.Parallel()
	client, session := authedClient(t)

	tests := []struct {
		name string
		req  sdk.CreateAPITokenRequest
	}{
		{name: "empty name", req: sdk.CreateAPITokenRequest{Name: ""}},
		{name: "name too long", req: sdk.CreateAPITokenRequest{Name: strings.Repeat("n", 65)}},
		{name: "expiry in the past", req: sdk.CreateAPITokenRequest{Name: "old", ExpiresAt: ptr(time.Now().Add(-time.Hour))}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := client.CreateAPIToken(session, tt.req)
			wantStatus(t, tt.name, err, http.StatusBadRequest)
		})
	}

	t.Run("unknown token is rejected", func(t *testing.T) {
		t.Parallel()
		_, err := client.GetProfile(authHeader(sdk.APITokenPrefix + "not-a-real-token"))
		wantStatus(t, "profile with an unknown token", err, http.StatusUnauthorized)
	})
}

func TestAPITokenExpires(t *testing.T) {
	t.Parallel()
	client, session := authedClient(t)

	expiresAt := time.Now().Add(2 * time.Second)
	created, tokenH := mustCreateAPIToken(t, client, session, sdk.CreateAPITokenRequest{Name: "short", ExpiresAt: &expiresAt})
	if created.ExpiresAt == nil || created.ExpiresAt.Sub(expiresAt).Abs() > time.Second {
		t.Errorf("ExpiresAt = %v, want about %v", created.ExpiresAt, expiresAt)
	}

	if _, err := client.GetProfile(tokenH); err != nil {
		t.Fatalf("GetProfile before expiry: %v", err)
	}
	waitUntil(t, 10*time.Second, 250*time.Millisecond, "the token to expire", func() bool {
		_, err := client.GetProfile(tokenH)
		return isStatus(err, http.StatusUnauthorized)
	})
}

func TestAPITokenLimit(t *testing.T) {
	t.Parallel()
	client, session := authedClient(t)

	for i := range sdk.MaxAPITokens {
		if _, err := client.CreateAPIToken(session, sdk.CreateAPITokenRequest{Name: "bulk"}); err != nil {
			t.Fatalf("CreateAPIToken #%d: %v", i+1, err)
		}
	}
	_, err := client.CreateAPIToken(session, sdk.CreateAPITokenRequest{Name: "one too many"})
	wantStatus(t, "token past the limit", err, http.StatusUnprocessableEntity)
}

// Changing the password also revokes every API token, so whoever may have
// used the old password to create one is cut off. The session that made the
// change stays signed in.
func TestPasswordChangeRevokesAPITokens(t *testing.T) {
	t.Parallel()
	client, session := authedClient(t)
	_, tokenH := mustCreateAPIToken(t, client, session, sdk.CreateAPITokenRequest{Name: "before"})

	if _, err := client.UpdatePassword(session, uaPassword, "AnotherPassw0rd!"); err != nil {
		t.Fatalf("UpdatePassword: %v", err)
	}

	_, err := client.GetProfile(tokenH)
	wantStatus(t, "token after a password change", err, http.StatusUnauthorized)
	if _, err := client.GetProfile(session); err != nil {
		t.Errorf("session that changed the password stopped working: %v", err)
	}
}

// Disabling an account revokes its tokens, so re-enabling it doesn't bring
// them back.
func TestDisablingSignInRevokesAPITokens(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	adminH := uaAdmin(t, client)

	_, created := adminCreateUser(t, client, adminH)
	_, userH := uaLogin(t, client, created.Email, uaPassword, false)
	_, tokenH := mustCreateAPIToken(t, client, userH, sdk.CreateAPITokenRequest{Name: "doomed"})

	if _, err := client.UpdateProfile(adminH, sdk.UpdateProfileRequest{ID: created.ID, CanLogin: ptr(false)}); err != nil {
		t.Fatalf("UpdateProfile(canLogin=false): %v", err)
	}
	if _, err := client.UpdateProfile(adminH, sdk.UpdateProfileRequest{ID: created.ID, CanLogin: ptr(true)}); err != nil {
		t.Fatalf("UpdateProfile(canLogin=true): %v", err)
	}

	_, err := client.GetProfile(tokenH)
	wantStatus(t, "token after the account was disabled and re-enabled", err, http.StatusUnauthorized)
}
