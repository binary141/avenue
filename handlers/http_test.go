package handlers

import (
	"embed"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"avenue/backend/sdk"
	"avenue/backend/shared"

	"github.com/gin-gonic/gin"
)

func TestExtractSessionToken(t *testing.T) {
	tests := []struct {
		name       string
		authHeader string
		queryToken string
		wantToken  string
		wantOK     bool
	}{
		{
			name:       "valid authorization header",
			authHeader: "Token abc123",
			queryToken: "",
			wantToken:  "abc123",
			wantOK:     true,
		},
		{
			name:       "falls back to query token when header empty",
			authHeader: "",
			queryToken: "xyz789",
			wantToken:  "xyz789",
			wantOK:     true,
		},
		{
			name:       "header takes precedence over query token",
			authHeader: "Token abc123",
			queryToken: "xyz789",
			wantToken:  "abc123",
			wantOK:     true,
		},
		{
			name:       "no header and no query token",
			authHeader: "",
			queryToken: "",
			wantToken:  "",
			wantOK:     false,
		},
		{
			name:       "malformed header missing Token prefix",
			authHeader: "Bearer abc123",
			queryToken: "",
			wantToken:  "",
			wantOK:     false,
		},
		{
			name:       "header with only the Token prefix and no token",
			authHeader: "Token ",
			queryToken: "",
			wantToken:  "",
			wantOK:     true,
		},
		{
			name:       "header containing the literal 'Token ' twice",
			authHeader: "Token Token abc123",
			queryToken: "",
			wantToken:  "",
			wantOK:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			token, ok := extractSessionToken(tt.authHeader, tt.queryToken)
			if ok != tt.wantOK {
				t.Errorf("ok = %v, want %v", ok, tt.wantOK)
			}
			if token != tt.wantToken {
				t.Errorf("token = %q, want %q", token, tt.wantToken)
			}
		})
	}
}

func init() {
	gin.SetMode(gin.TestMode)
}

func newTestContext(method, target string, header http.Header) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, target, nil)
	for k, v := range header {
		c.Request.Header[k] = v
	}
	return c, w
}

func TestRequestSessionToken(t *testing.T) {
	t.Parallel()

	sessionCookie := &http.Cookie{Name: string(shared.SESSIONCOOKIENAME), Value: "cookie-token"}

	tests := []struct {
		name       string
		target     string
		header     string
		cookie     *http.Cookie
		allowQuery bool
		wantToken  string
		wantOK     bool
	}{
		{name: "authorization header", target: "/x", header: "Token h-token", wantToken: "h-token", wantOK: true},
		{name: "cookie only", target: "/x", cookie: sessionCookie, wantToken: "cookie-token", wantOK: true},
		{name: "header wins over cookie", target: "/x", header: "Token h-token", cookie: sessionCookie, wantToken: "h-token", wantOK: true},
		{name: "query token ignored when not allowed", target: "/x?token=q-token", wantOK: false},
		{name: "query token used when allowed", target: "/x?token=q-token", allowQuery: true, wantToken: "q-token", wantOK: true},
		{name: "query token wins over cookie when allowed", target: "/x?token=q-token", cookie: sessionCookie, allowQuery: true, wantToken: "q-token", wantOK: true},
		{name: "query not allowed falls back to cookie", target: "/x?token=q-token", cookie: sessionCookie, wantToken: "cookie-token", wantOK: true},
		{name: "malformed header falls back to cookie", target: "/x", header: "Bearer nope", cookie: sessionCookie, wantToken: "cookie-token", wantOK: true},
		{name: "empty cookie value rejected", target: "/x", cookie: &http.Cookie{Name: string(shared.SESSIONCOOKIENAME), Value: ""}, wantOK: false},
		{name: "unrelated cookie ignored", target: "/x", cookie: &http.Cookie{Name: "other", Value: "v"}, wantOK: false},
		{name: "nothing supplied", target: "/x", wantOK: false},
		{name: "malformed header and nothing else", target: "/x", header: "Bearer nope", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newTestContext(http.MethodGet, tt.target, nil)
			if tt.header != "" {
				c.Request.Header.Set(AUTHHEADER, tt.header)
			}
			if tt.cookie != nil {
				c.Request.AddCookie(tt.cookie)
			}

			token, ok := requestSessionToken(c, tt.allowQuery)
			if ok != tt.wantOK || token != tt.wantToken {
				t.Errorf("requestSessionToken() = (%q, %v), want (%q, %v)", token, ok, tt.wantToken, tt.wantOK)
			}
		})
	}
}

// The session middleware must reject a request with a 401 before it ever
// reaches the database or the downstream handler.
func TestSessionCheckRejectsWithoutCredentials(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		target     string
		header     string
		allowQuery bool
	}{
		{name: "no credentials", target: "/v1/ping"},
		{name: "malformed authorization header", target: "/v1/ping", header: "Bearer abc"},
		{name: "doubled Token prefix", target: "/v1/ping", header: "Token Token abc"},
		{name: "query token refused on default middleware", target: "/v1/ping?token=abc"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := &Server{}
			reached := false

			r := gin.New()
			r.GET("/v1/ping", s.sessionCheck, func(c *gin.Context) { reached = true })

			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			if tt.header != "" {
				req.Header.Set(AUTHHEADER, tt.header)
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
	c, w := newTestContext(http.MethodGet, "/ping", nil)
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
	c, _ := newTestContext(http.MethodGet, "/x", nil)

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

// ServeUI is handed an embed.FS compiled in only under the "prod" tag; a zero
// value stands in for a build whose dist/ is missing, exercising the error
// paths that must answer instead of panicking.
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

func TestRequestSessionTokenQueryParam(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		allowQueryToken bool
		wantOK          bool
	}{
		{name: "query token ignored when not allowed", allowQueryToken: false, wantOK: false},
		{name: "query token accepted when allowed", allowQueryToken: true, wantOK: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/?token=abc", nil)

			_, ok := requestSessionToken(c, tt.allowQueryToken)
			if ok != tt.wantOK {
				t.Errorf("ok = %v, want %v", ok, tt.wantOK)
			}
		})
	}
}

func TestAdminRequiredWithoutUserIsUnauthorized(t *testing.T) {
	t.Parallel()

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/users", nil)

	(&Server{}).adminRequired(c)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d", w.Code, http.StatusUnauthorized)
	}
}
