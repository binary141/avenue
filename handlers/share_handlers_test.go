package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"avenue/backend/shared"

	"github.com/gin-gonic/gin"
)

// newShareTestRouter registers handler at method+path. When userID is
// non-empty it is placed in the request context the way the session
// middleware does; otherwise the request is anonymous.
func newShareTestRouter(method, path string, handler gin.HandlerFunc, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if userID != "" {
			ctx := context.WithValue(c.Request.Context(), shared.USERCOOKIENAME, userID)
			c.Request = c.Request.WithContext(ctx)
		}
		c.Next()
	})
	r.Handle(method, path, handler)
	return r
}

func doShareRequest(r *gin.Engine, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestValidUserShareRole(t *testing.T) {
	t.Parallel()

	tests := []struct {
		role string
		want bool
	}{
		{"viewer", true},
		{"editor", true},
		{"", false},
		{"owner", false},
		{"admin", false},
		{"Viewer", false},
		{"EDITOR", false},
		{" viewer", false},
		{"viewer ", false},
		{"viewer,editor", false},
	}

	for _, tt := range tests {
		t.Run("role="+tt.role, func(t *testing.T) {
			t.Parallel()
			if got := validUserShareRole(tt.role); got != tt.want {
				t.Errorf("validUserShareRole(%q) = %v, want %v", tt.role, got, tt.want)
			}
		})
	}
}

// Not parallel: t.Setenv cannot be used in parallel tests.
func TestEffectiveMaxFileSize(t *testing.T) {
	tests := []struct {
		name    string
		linkMax int64
		env     string
		want    int64
	}{
		{"link limit wins over server default", 1024, "", 1024},
		{"link limit wins over env", 1024, "5000", 1024},
		{"zero falls back to default when env unset", 0, "", shared.DEFAULTMAXFILESIZE},
		{"zero falls back to env", 0, "5000", 5000},
		{"negative is treated as unset", -1, "5000", 5000},
		{"invalid env falls back to default", 0, "not-a-number", shared.DEFAULTMAXFILESIZE},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("MAX_FILE_BYTE_SIZE", tt.env)
			if got := effectiveMaxFileSize(tt.linkMax); got != tt.want {
				t.Errorf("effectiveMaxFileSize(%d) = %d, want %d", tt.linkMax, got, tt.want)
			}
		})
	}
}

// Not parallel: t.Setenv cannot be used in parallel tests.
func TestSharingFeatureFlagMiddleware(t *testing.T) {
	s := &Server{}

	tests := []struct {
		name       string
		envKey     string
		envVal     string
		middleware gin.HandlerFunc
		wantStatus int
	}{
		{"file sharing enabled", "ENABLE_FILE_SHARING", "true", s.fileSharingRequired, http.StatusOK},
		{"file sharing disabled", "ENABLE_FILE_SHARING", "false", s.fileSharingRequired, http.StatusNotFound},
		{"file sharing unset defaults to disabled", "ENABLE_FILE_SHARING", "", s.fileSharingRequired, http.StatusNotFound},
		{"folder sharing enabled", "ENABLE_FOLDER_SHARING", "true", s.folderSharingRequired, http.StatusOK},
		{"folder sharing disabled", "ENABLE_FOLDER_SHARING", "false", s.folderSharingRequired, http.StatusNotFound},
		{"folder sharing unset defaults to disabled", "ENABLE_FOLDER_SHARING", "", s.folderSharingRequired, http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ENABLE_FILE_SHARING", "")
			t.Setenv("ENABLE_FOLDER_SHARING", "")
			t.Setenv(tt.envKey, tt.envVal)

			gin.SetMode(gin.TestMode)
			r := gin.New()
			r.GET("/x", tt.middleware, func(c *gin.Context) { c.Status(http.StatusOK) })

			w := doShareRequest(r, http.MethodGet, "/x", "")
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}

	t.Run("enabling file sharing does not enable folder sharing", func(t *testing.T) {
		t.Setenv("ENABLE_FILE_SHARING", "true")
		t.Setenv("ENABLE_FOLDER_SHARING", "")

		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.GET("/x", s.folderSharingRequired, func(c *gin.Context) { c.Status(http.StatusOK) })

		if w := doShareRequest(r, http.MethodGet, "/x", ""); w.Code != http.StatusNotFound {
			t.Errorf("status = %d, want %d", w.Code, http.StatusNotFound)
		}
	})
}

// Every authenticated sharing handler must fail closed (500, no DB access)
// when the session middleware did not put a user in the context.
func TestShareHandlersRequireUserInContext(t *testing.T) {
	t.Parallel()

	s := &Server{}
	tests := []struct {
		name    string
		method  string
		route   string
		target  string
		handler gin.HandlerFunc
	}{
		{"create file link", http.MethodPost, "/file/:fileID/share", "/file/f/share", s.CreateShareLink},
		{"list file links", http.MethodGet, "/file/:fileID/shares", "/file/f/shares", s.ListFileShares},
		{"list user links", http.MethodGet, "/shares", "/shares", s.ListUserShares},
		{"list expired user links", http.MethodGet, "/shares/expired", "/shares/expired", s.ListExpiredUserShares},
		{"revoke file link", http.MethodDelete, "/share/:token", "/share/t", s.RevokeShareLink},
		{"create folder link", http.MethodPost, "/folder/:folderID/share", "/folder/f/share", s.CreateFolderShareLink},
		{"list folder links", http.MethodGet, "/folder/:folderID/shares", "/folder/f/shares", s.ListFolderShares},
		{"list user folder links", http.MethodGet, "/folder-shares", "/folder-shares", s.ListUserFolderShares},
		{"list expired user folder links", http.MethodGet, "/folder-shares/expired", "/folder-shares/expired", s.ListExpiredUserFolderShares},
		{"revoke folder link", http.MethodDelete, "/share/folder/:token", "/share/folder/t", s.RevokeShareFolderLink},
		{"create file user share", http.MethodPost, "/file/:fileID/user-shares", "/file/f/user-shares", s.CreateFileUserShare},
		{"create folder user share", http.MethodPost, "/folder/:folderID/user-shares", "/folder/f/user-shares", s.CreateFolderUserShare},
		{"list file user shares", http.MethodGet, "/file/:fileID/user-shares", "/file/f/user-shares", s.ListFileUserShares},
		{"list folder user shares", http.MethodGet, "/folder/:folderID/user-shares", "/folder/f/user-shares", s.ListFolderUserShares},
		{"update user share", http.MethodPatch, "/user-shares/:shareID", "/user-shares/1", s.UpdateUserShare},
		{"delete user share", http.MethodDelete, "/user-shares/:shareID", "/user-shares/1", s.DeleteUserShare},
		{"shared with me", http.MethodGet, "/shared-with-me", "/shared-with-me", s.ListSharedWithMe},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := newShareTestRouter(tt.method, tt.route, tt.handler, "")
			w := doShareRequest(r, tt.method, tt.target, `{"role":"viewer","email":"a@b.c"}`)
			if w.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want %d", w.Code, http.StatusInternalServerError)
			}
		})
	}
}

// These cases are all rejected before the handler touches the database.
func TestUpdateAndDeleteUserShareInputValidation(t *testing.T) {
	t.Parallel()

	s := &Server{}
	tests := []struct {
		name       string
		method     string
		handler    gin.HandlerFunc
		target     string
		body       string
		wantStatus int
	}{
		{"update: non-numeric share id", http.MethodPatch, s.UpdateUserShare, "/user-shares/abc", `{"role":"viewer"}`, http.StatusBadRequest},
		{"update: share id overflows int64", http.MethodPatch, s.UpdateUserShare, "/user-shares/99999999999999999999", `{"role":"viewer"}`, http.StatusBadRequest},
		{"update: fractional share id", http.MethodPatch, s.UpdateUserShare, "/user-shares/1.5", `{"role":"viewer"}`, http.StatusBadRequest},
		{"update: malformed json", http.MethodPatch, s.UpdateUserShare, "/user-shares/1", `{"role":`, http.StatusBadRequest},
		{"update: empty body", http.MethodPatch, s.UpdateUserShare, "/user-shares/1", ``, http.StatusBadRequest},
		{"update: missing role", http.MethodPatch, s.UpdateUserShare, "/user-shares/1", `{}`, http.StatusBadRequest},
		{"update: unknown role", http.MethodPatch, s.UpdateUserShare, "/user-shares/1", `{"role":"owner"}`, http.StatusBadRequest},
		{"update: role casing is exact", http.MethodPatch, s.UpdateUserShare, "/user-shares/1", `{"role":"Editor"}`, http.StatusBadRequest},
		{"delete: non-numeric share id", http.MethodDelete, s.DeleteUserShare, "/user-shares/abc", ``, http.StatusBadRequest},
		{"delete: share id overflows int64", http.MethodDelete, s.DeleteUserShare, "/user-shares/99999999999999999999", ``, http.StatusBadRequest},
		{"delete: negative-looking junk id", http.MethodDelete, s.DeleteUserShare, "/user-shares/1;drop", ``, http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := newShareTestRouter(tt.method, "/user-shares/:shareID", tt.handler, "1")
			w := doShareRequest(r, tt.method, tt.target, tt.body)
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d (body %s)", w.Code, tt.wantStatus, w.Body.String())
			}
		})
	}
}
