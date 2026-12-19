package apitests

import (
	"net/http"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

// rawGet performs a GET without the SDK. It is used only where the SDK cannot
// express the case: cookies, query-string tokens and CORS headers, which are
// exactly what these cross-cutting tests need to observe.
func rawGet(t *testing.T, path string, header http.Header, cookies ...*http.Cookie) *http.Response {
	t.Helper()

	req, err := http.NewRequest(http.MethodGet, baseURL()+path, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func tokenOf(h http.Header) string {
	return strings.TrimPrefix(h.Get(authHeaderName), authScheme)
}

func TestPingIsPublic(t *testing.T) {
	t.Parallel()

	client := testClient(t)
	got, err := client.Ping(http.Header{})
	if err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if got.Message != "pong" {
		t.Errorf("message = %q, want pong", got.Message)
	}
}

func TestLoginMetaIsPublic(t *testing.T) {
	t.Parallel()

	client := testClient(t)
	meta, err := client.LoginMeta(http.Header{})
	if err != nil {
		t.Fatalf("LoginMeta: %v", err)
	}
	if meta.RegistrationEnabled != "true" && meta.RegistrationEnabled != "false" {
		t.Errorf("RegistrationEnabled = %q, want \"true\" or \"false\"", meta.RegistrationEnabled)
	}
}

func TestSecuredRoutesRejectBadCredentials(t *testing.T) {
	t.Parallel()

	client := testClient(t)

	tests := []struct {
		name   string
		header http.Header
	}{
		{name: "no credentials", header: http.Header{}},
		{name: "wrong scheme", header: http.Header{authHeaderName: []string{"Bearer abc"}}},
		{name: "unknown token", header: authHeader("not-a-real-session")},
		{name: "empty token", header: authHeader("")},
		{name: "doubled prefix", header: authHeader(authScheme + "abc")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := client.DashboardInfo(tt.header)
			apiErr, ok := err.(*sdk.APIError)
			if !ok || apiErr.StatusCode != http.StatusUnauthorized {
				t.Errorf("DashboardInfo err = %v, want 401 APIError", err)
			}
		})
	}
}

func TestSecuredRouteAcceptsValidToken(t *testing.T) {
	t.Parallel()

	client, h := authedClient(t)
	if _, err := client.DashboardInfo(h); err != nil {
		t.Fatalf("DashboardInfo with a valid token: %v", err)
	}

	resp := rawGet(t, "/v1/ping", h)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /v1/ping status = %d, want 200", resp.StatusCode)
	}
}

func TestSessionCookieAuthenticatesAndRolls(t *testing.T) {
	t.Parallel()

	_, h := authedClient(t)
	cookie := &http.Cookie{Name: "session_id", Value: tokenOf(h)}

	resp := rawGet(t, "/v1/ping", http.Header{}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cookie-authenticated GET /v1/ping status = %d, want 200", resp.StatusCode)
	}

	var refreshed *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "session_id" {
			refreshed = c
		}
	}
	if refreshed == nil {
		t.Fatal("expected the session cookie to be re-issued on an authenticated request")
	}
	if refreshed.Value != cookie.Value {
		t.Errorf("re-issued cookie value changed")
	}
	if refreshed.MaxAge != 15*60 {
		t.Errorf("web session cookie Max-Age = %d, want %d", refreshed.MaxAge, 15*60)
	}
	if !refreshed.HttpOnly {
		t.Error("session cookie must be HttpOnly")
	}
	if refreshed.SameSite != http.SameSiteLaxMode {
		t.Errorf("session cookie SameSite = %v, want Lax", refreshed.SameSite)
	}
}

// A browser on another site must not be able to make a signed-in user's
// session do anything (CSRF), even though the browser attaches the cookie.
func TestCrossSiteWriteWithSessionCookieIsForbidden(t *testing.T) {
	t.Parallel()

	_, h := authedClient(t)
	cookie := &http.Cookie{Name: "session_id", Value: tokenOf(h)}

	// What an auto-submitting <form enctype="text/plain"> on another site sends.
	req, err := http.NewRequest(http.MethodPost, baseURL()+"/v1/folder", strings.NewReader(`{"name":"csrf","x":"="}`))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Origin", "http://evil.invalid")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/folder: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })

	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site POST /v1/folder status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
}

func TestQueryTokenOnlyAcceptedOnDownloadRoutes(t *testing.T) {
	t.Parallel()

	_, h := authedClient(t)
	token := tokenOf(h)

	t.Run("refused on regular secured routes", func(t *testing.T) {
		t.Parallel()
		resp := rawGet(t, "/v1/ping?token="+token, http.Header{})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", resp.StatusCode)
		}
	})

	t.Run("accepted on download routes", func(t *testing.T) {
		t.Parallel()
		// The request itself is invalid (no ids), so anything but 401 proves
		// the session middleware let it through.
		resp := rawGet(t, "/v1/files/zip?token="+token, http.Header{})
		if resp.StatusCode == http.StatusUnauthorized {
			t.Errorf("status = 401, want the query token to authenticate the request")
		}
	})

	t.Run("bad query token refused on download routes", func(t *testing.T) {
		t.Parallel()
		resp := rawGet(t, "/v1/files/zip?token=bogus", http.Header{})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", resp.StatusCode)
		}
	})
}

func TestLogoutInvalidatesSession(t *testing.T) {
	t.Parallel()

	client, h := authedClient(t)
	if _, err := client.Logout(h); err != nil {
		t.Fatalf("Logout: %v", err)
	}

	_, err := client.DashboardInfo(h)
	apiErr, ok := err.(*sdk.APIError)
	if !ok || apiErr.StatusCode != http.StatusUnauthorized {
		t.Errorf("DashboardInfo after logout err = %v, want 401 APIError", err)
	}
}

func TestLoginRejectsInvalidBody(t *testing.T) {
	t.Parallel()

	client := testClient(t)
	tests := []struct {
		name string
		req  sdk.LoginRequest
	}{
		{name: "password too short", req: sdk.LoginRequest{Email: "someone@example.com", Password: "short"}},
		{name: "missing email", req: sdk.LoginRequest{Password: "password1"}},
		{name: "missing password", req: sdk.LoginRequest{Email: "someone@example.com"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := client.Login(http.Header{}, tt.req)
			apiErr, ok := err.(*sdk.APIError)
			if !ok || apiErr.StatusCode != http.StatusBadRequest {
				t.Errorf("Login err = %v, want 400 APIError", err)
			}
		})
	}
}

func TestLoginUnknownUserIsUnauthorized(t *testing.T) {
	t.Parallel()

	client := testClient(t)
	_, err := client.Login(http.Header{}, sdk.LoginRequest{
		Email:    uniqueName("ghost") + "@example.com",
		Password: "Sup3rSecretPassw0rd!",
	})
	if isStatus(err, http.StatusTooManyRequests) {
		t.Skip("skipping: IP login rate limit already exhausted by other tests")
	}
	apiErr, ok := err.(*sdk.APIError)
	if !ok || apiErr.StatusCode != http.StatusUnauthorized {
		t.Errorf("Login err = %v, want 401 APIError", err)
	}
}

// Mobile sessions are meant to outlive app restarts, so the rolling cookie
// issued by the session middleware carries the 90 day window.
func TestMobileSessionUsesLongWindow(t *testing.T) {
	t.Parallel()

	client := testClient(t)
	meta, err := client.LoginMeta(http.Header{})
	if err != nil {
		t.Fatalf("LoginMeta: %v", err)
	}
	if meta.RegistrationEnabled != "true" {
		t.Skip("skipping: registration disabled, no throwaway account to log in with")
	}

	email := uniqueName("mobile") + "@example.com"
	const password = "Sup3rSecretPassw0rd!"
	if _, err := client.Register(http.Header{}, sdk.RegisterRequest{Email: email, Password: password}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	login, err := client.Login(http.Header{}, sdk.LoginRequest{Email: email, Password: password, ClientType: sdk.LoginClientTypeMobile})
	if err != nil {
		t.Skipf("skipping: mobile login failed (rate limited?): %v", err)
	}
	h := authHeader(login.SessionID)
	logoutOnCleanup(t, client, h)

	resp := rawGet(t, "/v1/ping", h)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/ping status = %d, want 200", resp.StatusCode)
	}
	const wantMaxAge = 90 * 24 * 60 * 60
	for _, c := range resp.Cookies() {
		if c.Name == "session_id" && c.MaxAge != wantMaxAge {
			t.Errorf("mobile session cookie Max-Age = %d, want %d", c.MaxAge, wantMaxAge)
		}
	}
}

func TestCORSPreflight(t *testing.T) {
	t.Parallel()

	testClient(t) // skip when no server is reachable

	allowed := getenv("AVENUE_TEST_ALLOWED_ORIGIN", "")
	preflight := func(t *testing.T, origin, requestHeaders string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodOptions, baseURL()+"/v1/ping", nil)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", http.MethodGet)
		req.Header.Set("Access-Control-Request-Headers", requestHeaders)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("OPTIONS: %v", err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	t.Run("unlisted origin gets no CORS grant", func(t *testing.T) {
		t.Parallel()
		resp := preflight(t, "http://not-allowed.invalid", "Authorization")
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("Allow-Origin = %q, want none", got)
		}
	})

	t.Run("listed origin may send the share password header", func(t *testing.T) {
		t.Parallel()
		if allowed == "" {
			t.Skip("skipping: set AVENUE_TEST_ALLOWED_ORIGIN to an origin in the server's ALLOWED_ORIGINS")
		}
		resp := preflight(t, allowed, sdk.ShareLinkHeaderPassword)
		if !strings.Contains(strings.ToLower(resp.Header.Get("Access-Control-Allow-Headers")), strings.ToLower(sdk.ShareLinkHeaderPassword)) {
			t.Errorf("Allow-Headers = %q, want it to include %s", resp.Header.Get("Access-Control-Allow-Headers"), sdk.ShareLinkHeaderPassword)
		}
	})

	t.Run("listed origin is granted with credentials", func(t *testing.T) {
		t.Parallel()
		if allowed == "" {
			t.Skip("skipping: set AVENUE_TEST_ALLOWED_ORIGIN to an origin in the server's ALLOWED_ORIGINS")
		}
		resp := preflight(t, allowed, "Authorization")
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != allowed {
			t.Errorf("Allow-Origin = %q, want %q", got, allowed)
		}
		if got := resp.Header.Get("Access-Control-Allow-Credentials"); got != "true" {
			t.Errorf("Allow-Credentials = %q, want true", got)
		}
	})
}

// The per-account login limiter allows 5 attempts per 15 minutes, then blocks
// even the correct password until the window passes.
func TestLoginRateLimitedPerAccount(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	meta, err := client.LoginMeta(http.Header{})
	if err != nil {
		t.Fatalf("LoginMeta: %v", err)
	}
	if meta.RegistrationEnabled != "true" {
		t.Skip("skipping: registration disabled, no throwaway account to lock out")
	}

	email := uniqueName("ratelimit") + "@example.com"
	const password = "Sup3rSecretPassw0rd!"
	if _, err := client.Register(http.Header{}, sdk.RegisterRequest{Email: email, Password: password}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	const attemptsAllowed = 5
	for i := 0; i < attemptsAllowed; i++ {
		_, err := client.Login(http.Header{}, sdk.LoginRequest{Email: email, Password: "WrongPassw0rd!"})
		apiErr, ok := err.(*sdk.APIError)
		if !ok {
			t.Fatalf("attempt %d: err = %v, want APIError", i+1, err)
		}
		if apiErr.StatusCode == http.StatusTooManyRequests {
			t.Skipf("skipping: IP login rate limit already exhausted by other tests at attempt %d", i+1)
		}
		if apiErr.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401", i+1, apiErr.StatusCode)
		}
	}

	for _, pw := range []string{"WrongPassw0rd!", password} {
		_, err := client.Login(http.Header{}, sdk.LoginRequest{Email: email, Password: pw})
		apiErr, ok := err.(*sdk.APIError)
		if !ok || apiErr.StatusCode != http.StatusTooManyRequests {
			t.Errorf("login after lockout (password %q) err = %v, want 429 APIError", pw, err)
		}
	}
}
