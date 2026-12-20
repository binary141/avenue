package handlers

import (
	"embed"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/gin-gonic/gin"
)

func TestRequestCredential(t *testing.T) {
	t.Parallel()

	sessionCookie := &http.Cookie{Name: string(shared.SESSIONCOOKIENAME), Value: "cookie-token"}

	tests := []struct {
		name      string
		target    string
		header    string
		cookie    *http.Cookie
		wantToken string
		wantAPI   bool
		wantOK    bool
	}{
		{name: "authorization header", target: "/x", header: "Token h-token", wantToken: "h-token", wantOK: true},
		{name: "cookie only", target: "/x", cookie: sessionCookie, wantToken: "cookie-token", wantOK: true},
		{name: "header wins over cookie", target: "/x", header: "Token h-token", cookie: sessionCookie, wantToken: "h-token", wantOK: true},
		// Tokens in URLs leak into logs and history, so the query is never read.
		{name: "query token ignored", target: "/x?token=q-token", wantOK: false},
		{name: "query token ignored in favor of the cookie", target: "/x?token=q-token", cookie: sessionCookie, wantToken: "cookie-token", wantOK: true},
		{name: "malformed header falls back to cookie", target: "/x", header: "Bearer nope", cookie: sessionCookie, wantToken: "cookie-token", wantOK: true},
		{name: "empty cookie value rejected", target: "/x", cookie: &http.Cookie{Name: string(shared.SESSIONCOOKIENAME), Value: ""}, wantOK: false},
		{name: "unrelated cookie ignored", target: "/x", cookie: &http.Cookie{Name: "other", Value: "v"}, wantOK: false},
		{name: "header with only the Token prefix yields an empty token", target: "/x", header: "Token ", wantOK: true},
		{name: "header repeating the Token prefix", target: "/x", header: "Token Token abc123", wantOK: false},
		{name: "nothing supplied", target: "/x", wantOK: false},
		{name: "malformed header and nothing else", target: "/x", header: "Bearer nope", wantOK: false},
		{name: "api token in header", target: "/x", header: "Token avt_abc", wantToken: "avt_abc", wantAPI: true, wantOK: true},
		// Nothing sets an API token as a cookie, so one there is just an
		// unknown session token.
		{name: "api token in cookie is a session token", target: "/x", cookie: &http.Cookie{Name: string(shared.SESSIONCOOKIENAME), Value: "avt_abc"}, wantToken: "avt_abc", wantOK: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newTestContext(http.MethodGet, tt.target, "", "", nil)
			if tt.header != "" {
				c.Request.Header.Set(authHeader, tt.header)
			}
			if tt.cookie != nil {
				c.Request.AddCookie(tt.cookie)
			}

			cred, ok := requestCredential(c)
			if ok != tt.wantOK || cred.token != tt.wantToken || cred.isAPIToken != tt.wantAPI {
				t.Errorf("requestCredential() = (%+v, %v), want ({token:%s isAPIToken:%v}, %v)", cred, ok, tt.wantToken, tt.wantAPI, tt.wantOK)
			}
		})
	}
}

// The session middleware must reject a request with a 401 before it ever
// reaches the database or the downstream handler.
func TestSessionCheckRejectsWithoutCredentials(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		target string
		header string
	}{
		{name: "no credentials", target: "/v1/ping"},
		{name: "malformed authorization header", target: "/v1/ping", header: "Bearer abc"},
		{name: "doubled Token prefix", target: "/v1/ping", header: "Token Token abc"},
		{name: "query token refused", target: "/v1/ping?token=abc"},
		{name: "query token refused on a download route", target: "/v1/file/abc?token=abc"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := &Server{}
			reached := false

			r := gin.New()
			r.GET("/v1/ping", s.checkSession, func(c *gin.Context) { reached = true })
			r.GET("/v1/file/:fileID", s.checkSession, func(c *gin.Context) { reached = true })

			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			if tt.header != "" {
				req.Header.Set(authHeader, tt.header)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want %d", w.Code, http.StatusUnauthorized)
			}
			if reached {
				t.Error("downstream handler ran for an unauthenticated request")
			}
		})
	}
}

func TestSharingRequiredMiddleware(t *testing.T) {
	// Mutates process env, so neither this test nor its subtests are parallel.
	s := &Server{}

	tests := []struct {
		name       string
		envKey     string
		envValue   string
		middleware gin.HandlerFunc
		wantStatus int
	}{
		{name: "file sharing unset", envKey: "ENABLE_FILE_SHARING", envValue: "", middleware: s.fileSharingRequired, wantStatus: http.StatusNotFound},
		{name: "file sharing false", envKey: "ENABLE_FILE_SHARING", envValue: "false", middleware: s.fileSharingRequired, wantStatus: http.StatusNotFound},
		{name: "file sharing invalid value", envKey: "ENABLE_FILE_SHARING", envValue: "yes please", middleware: s.fileSharingRequired, wantStatus: http.StatusNotFound},
		{name: "file sharing true", envKey: "ENABLE_FILE_SHARING", envValue: "true", middleware: s.fileSharingRequired, wantStatus: http.StatusOK},
		{name: "folder sharing unset", envKey: "ENABLE_FOLDER_SHARING", envValue: "", middleware: s.folderSharingRequired, wantStatus: http.StatusNotFound},
		{name: "folder sharing false", envKey: "ENABLE_FOLDER_SHARING", envValue: "0", middleware: s.folderSharingRequired, wantStatus: http.StatusNotFound},
		{name: "folder sharing true", envKey: "ENABLE_FOLDER_SHARING", envValue: "1", middleware: s.folderSharingRequired, wantStatus: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(tt.envKey, tt.envValue)

			r := gin.New()
			r.GET("/x", tt.middleware, func(c *gin.Context) { c.Status(http.StatusOK) })
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}

	t.Run("file flag does not enable folder sharing", func(t *testing.T) {
		t.Setenv("ENABLE_FILE_SHARING", "true")
		t.Setenv("ENABLE_FOLDER_SHARING", "false")

		r := gin.New()
		r.GET("/x", s.folderSharingRequired, func(c *gin.Context) { c.Status(http.StatusOK) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))

		if w.Code != http.StatusNotFound {
			t.Errorf("status = %d, want %d", w.Code, http.StatusNotFound)
		}
	})
}

func TestPingHandler(t *testing.T) {
	t.Parallel()

	s := &Server{}
	c, w := newTestContext(http.MethodGet, "/ping", "", "", nil)
	s.pingHandler(c)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}
	var got sdk.MessageResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	if got.Message != "pong" || got.Error != "" {
		t.Errorf("body = %+v, want message pong and no error", got)
	}
}

func TestAuthenticationHelpersRejectMissingToken(t *testing.T) {
	t.Parallel()

	s := &Server{}
	c, _ := newTestContext(http.MethodGet, "/x", "", "", nil)

	if id, ok := s.getAuthenticatedUserID(c); ok || id != 0 {
		t.Errorf("getAuthenticatedUserID() = (%d, %v), want (0, false)", id, ok)
	}
	if s.isAuthenticated(c) {
		t.Error("isAuthenticated() = true with no token")
	}
}

func newRoutedServer(t *testing.T, origins string) *Server {
	t.Helper()
	t.Setenv("ALLOWED_ORIGINS", origins)
	t.Setenv("UPLOAD_DIR", t.TempDir())
	s := SetupServer()
	s.SetupRoutes()
	return &s
}

func TestSetupRoutesCORS(t *testing.T) {
	// Uses t.Setenv, so not parallel.
	s := newRoutedServer(t, "http://allowed.example, http://other.example")

	tests := []struct {
		name            string
		origin          string
		wantAllowOrigin string
	}{
		{name: "first origin allowed", origin: "http://allowed.example", wantAllowOrigin: "http://allowed.example"},
		{name: "second origin allowed despite whitespace in env", origin: "http://other.example", wantAllowOrigin: "http://other.example"},
		{name: "unlisted origin gets no CORS headers", origin: "http://evil.example", wantAllowOrigin: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodOptions, "/v1/ping", nil)
			req.Header.Set("Origin", tt.origin)
			req.Header.Set("Access-Control-Request-Method", http.MethodGet)
			req.Header.Set("Access-Control-Request-Headers", "Authorization")
			w := httptest.NewRecorder()
			s.router.ServeHTTP(w, req)

			if got := w.Header().Get("Access-Control-Allow-Origin"); got != tt.wantAllowOrigin {
				t.Errorf("Allow-Origin = %q, want %q", got, tt.wantAllowOrigin)
			}
			if tt.wantAllowOrigin == "" {
				return
			}
			if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
				t.Errorf("Allow-Credentials = %q, want true", got)
			}
		})
	}
}

// Not parallel: t.Setenv mutates process environment.
func TestSetupRoutesPublicAndSecuredRoutes(t *testing.T) {
	s := newRoutedServer(t, "http://allowed.example")
	t.Setenv("ENABLE_FILE_SHARING", "false")
	t.Setenv("ENABLE_FOLDER_SHARING", "false")

	tests := []struct {
		name       string
		method     string
		path       string
		wantStatus int
	}{
		{name: "ping is public", method: http.MethodGet, path: "/ping", wantStatus: http.StatusOK},
		{name: "loginMeta is public", method: http.MethodGet, path: "/loginMeta", wantStatus: http.StatusOK},
		{name: "secured ping requires a session", method: http.MethodGet, path: "/v1/ping", wantStatus: http.StatusUnauthorized},
		{name: "secured file list requires a session", method: http.MethodGet, path: "/v1/file/list", wantStatus: http.StatusUnauthorized},
		{name: "secured user profile requires a session", method: http.MethodGet, path: "/v1/user/profile", wantStatus: http.StatusUnauthorized},
		{name: "download route requires a session", method: http.MethodGet, path: "/v1/file/abc", wantStatus: http.StatusUnauthorized},
		{name: "zip route requires a session", method: http.MethodGet, path: "/v1/files/zip", wantStatus: http.StatusUnauthorized},
		{name: "public file share hidden when sharing disabled", method: http.MethodGet, path: "/api/share/sometoken", wantStatus: http.StatusNotFound},
		{name: "public folder share hidden when sharing disabled", method: http.MethodGet, path: "/api/share/folder/sometoken", wantStatus: http.StatusNotFound},
		{name: "unknown route", method: http.MethodGet, path: "/nope", wantStatus: http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.router.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
			if w.Code != tt.wantStatus {
				t.Errorf("%s %s status = %d, want %d", tt.method, tt.path, w.Code, tt.wantStatus)
			}
		})
	}
}

// Every response, including errors and unknown routes, carries the browser
// hardening headers.
// Not parallel: t.Setenv mutates process environment.
func TestSetupServerSetsSecurityHeaders(t *testing.T) {
	s := newRoutedServer(t, "")

	want := map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Referrer-Policy":         "no-referrer",
		"Content-Security-Policy": contentSecurityPolicy,
	}

	for _, path := range []string{"/ping", "/v1/ping", "/nope"} {
		t.Run(path, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			for header, value := range want {
				if got := w.Header().Get(header); got != value {
					t.Errorf("%s = %q, want %q", header, got, value)
				}
			}
		})
	}
}

// A cross-site request must be refused (403) before it reaches the session
// check, while same-origin browsers, trusted origins and non-browser clients
// fall through to the session check (401 here, as no session is sent). With
// ALLOWED_ORIGINS empty no CORS middleware is installed, so that config is the
// one that proves the cross-origin check itself does the blocking.
// Not parallel: t.Setenv mutates process environment.
func TestSetupRoutesRejectsCrossOriginWrites(t *testing.T) {
	const (
		allowed = "http://allowed.example"
		evil    = "http://evil.example"
		// httptest.NewRequest addresses requests to this host.
		sameOrigin = "http://example.com"
	)

	type crossOriginCase struct {
		name          string
		method        string
		path          string
		origin        string
		secFetchSite  string
		wantForbidden bool
	}

	tests := []crossOriginCase{
		{name: "cross-site browser POST", method: http.MethodPost, path: "/v1/logout", origin: evil, secFetchSite: "cross-site", wantForbidden: true},
		{name: "cross-site POST from a browser without Sec-Fetch-Site", method: http.MethodPost, path: "/v1/logout", origin: evil, wantForbidden: true},
		{name: "cross-site POST from an opaque origin", method: http.MethodPost, path: "/v1/logout", origin: "null", wantForbidden: true},
		{name: "cross-site DELETE", method: http.MethodDelete, path: "/v1/file/abc", origin: evil, secFetchSite: "cross-site", wantForbidden: true},
		{name: "cross-site POST to a public route", method: http.MethodPost, path: "/login", origin: evil, secFetchSite: "cross-site", wantForbidden: true},
		{name: "same-origin browser POST", method: http.MethodPost, path: "/v1/logout", origin: sameOrigin, secFetchSite: "same-origin"},
		{name: "same-origin POST without Sec-Fetch-Site", method: http.MethodPost, path: "/v1/logout", origin: sameOrigin},
		{name: "non-browser client POST", method: http.MethodPost, path: "/v1/logout"},
		{name: "cross-site GET is not blocked", method: http.MethodGet, path: "/v1/ping", secFetchSite: "cross-site"},
	}

	for _, origins := range []string{"", allowed} {
		t.Run("ALLOWED_ORIGINS="+origins, func(t *testing.T) {
			s := newRoutedServer(t, origins)

			cases := tests
			if origins != "" {
				cases = append(slices.Clone(cases), crossOriginCase{name: "trusted origin POST", method: http.MethodPost, path: "/v1/logout", origin: allowed, secFetchSite: "same-site"})
			}

			for _, tt := range cases {
				t.Run(tt.name, func(t *testing.T) {
					req := httptest.NewRequest(tt.method, tt.path, nil)
					if tt.origin != "" {
						req.Header.Set("Origin", tt.origin)
					}
					if tt.secFetchSite != "" {
						req.Header.Set("Sec-Fetch-Site", tt.secFetchSite)
					}
					w := httptest.NewRecorder()
					s.router.ServeHTTP(w, req)

					want := http.StatusUnauthorized
					if tt.wantForbidden {
						want = http.StatusForbidden
					}
					if w.Code != want {
						t.Errorf("%s %s status = %d, want %d", tt.method, tt.path, w.Code, want)
					}
				})
			}
		})
	}
}

func TestSetSessionCookiesAreSameSiteLax(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		maxAge int
	}{
		{name: "set", maxAge: 900},
		{name: "delete", maxAge: -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, w := newTestContext(http.MethodPost, "/login", "", "", nil)

			setSessionCookies(c, "42", "tok", tt.maxAge)

			cookies := w.Result().Cookies()
			if len(cookies) != 2 {
				t.Fatalf("got %d cookies, want 2", len(cookies))
			}
			for _, ck := range cookies {
				if ck.SameSite != http.SameSiteLaxMode {
					t.Errorf("cookie %s SameSite = %v, want Lax", ck.Name, ck.SameSite)
				}
				if !ck.HttpOnly {
					t.Errorf("cookie %s must be HttpOnly", ck.Name)
				}
			}
		})
	}
}

// ServeUI is handed an embed.FS compiled in only under the "prod" tag; a zero
// value stands in for a build whose dist/ is missing, exercising the error
// paths that must answer instead of panicking.
// Not parallel: t.Setenv mutates process environment.
func TestServeUIWithMissingAssets(t *testing.T) {
	s := newRoutedServer(t, "http://allowed.example")
	if err := s.ServeUI(embed.FS{}); err != nil {
		t.Fatalf("ServeUI(embed.FS{}) returned an error: %v", err)
	}

	tests := []struct {
		name       string
		path       string
		wantStatus int
	}{
		{name: "missing favicon", path: "/favicon.ico", wantStatus: http.StatusNotFound},
		{name: "SPA fallback without index.html", path: "/some/spa/route", wantStatus: http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.path, nil))
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}
}

// Not parallel: t.Setenv mutates process environment.
func TestSetupServerJailsUploadDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("UPLOAD_DIR", dir)

	s := SetupServer()
	if s.FS() == nil {
		t.Fatal("FS() = nil")
	}
	if err := shared.CheckBlobRootWritable(s.FS()); err != nil {
		t.Fatalf("blob root not writable: %v", err)
	}
	if err := shared.EnsureBlobDir(s.FS(), "abcd1234"); err != nil {
		t.Fatalf("EnsureBlobDir: %v", err)
	}
}

func TestAdminRequiredWithoutUserIsUnauthorized(t *testing.T) {
	t.Parallel()

	c, w := newTestContext(http.MethodGet, "/users", "", "", nil)

	(&Server{}).adminRequired(c)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d", w.Code, http.StatusUnauthorized)
	}
}
