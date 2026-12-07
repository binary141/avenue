package sdk

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestShareRoutes(t *testing.T) {
	t.Parallel()

	h := http.Header{"Authorization": []string{"Token abc"}}

	tests := []struct {
		name       string
		call       func(c *Client) error
		wantMethod string
		wantPath   string
		wantBody   string
	}{
		{"create file link", func(c *Client) error {
			_, err := c.CreateShareLink(h, "f1", CreateShareLinkRequest{RequireLogin: true})
			return err
		}, http.MethodPost, "/v1/file/f1/share", `{"require_login":true,"allow_upload":false,"max_file_size":0}`},
		{"file link meta", func(c *Client) error { _, err := c.GetShareLinkMeta(h, "tok"); return err },
			http.MethodGet, "/api/share/tok", ""},
		{"list file shares", func(c *Client) error { _, err := c.ListFileShares(h, "f1"); return err },
			http.MethodGet, "/v1/file/f1/shares", ""},
		{"list user shares", func(c *Client) error { _, err := c.ListUserShares(h); return err },
			http.MethodGet, "/v1/shares", ""},
		{"list expired user shares", func(c *Client) error { _, err := c.ListExpiredUserShares(h); return err },
			http.MethodGet, "/v1/shares/expired", ""},
		{"revoke file link", func(c *Client) error { return c.RevokeShareLink(h, "tok") },
			http.MethodDelete, "/v1/share/tok", ""},
		{"download shared file", func(c *Client) error {
			resp, err := c.DownloadSharedFile(h, "tok")
			if err == nil {
				_ = resp.Body.Close()
			}
			return err
		}, http.MethodGet, "/api/share/tok/download", ""},
		{"create folder link", func(c *Client) error {
			_, err := c.CreateFolderShareLink(h, "d1", CreateShareLinkRequest{AllowUpload: true, MaxFileSize: 5})
			return err
		}, http.MethodPost, "/v1/folder/d1/share", `{"require_login":false,"allow_upload":true,"max_file_size":5}`},
		{"list folder shares", func(c *Client) error { _, err := c.ListFolderShares(h, "d1"); return err },
			http.MethodGet, "/v1/folder/d1/shares", ""},
		{"list user folder shares", func(c *Client) error { _, err := c.ListUserFolderShares(h); return err },
			http.MethodGet, "/v1/folder-shares", ""},
		{"list expired user folder shares", func(c *Client) error { _, err := c.ListExpiredUserFolderShares(h); return err },
			http.MethodGet, "/v1/folder-shares/expired", ""},
		{"revoke folder link", func(c *Client) error { return c.RevokeShareFolderLink(h, "tok") },
			http.MethodDelete, "/v1/share/folder/tok", ""},
		{"update folder link", func(c *Client) error {
			return c.UpdateShareFolderLink(h, "tok", UpdateShareFolderLinkRequest{Password: "secret"})
		}, http.MethodPatch, "/v1/share/folder/tok", `{"password":"secret","clear_password":false}`},
		{"shared folder contents", func(c *Client) error { _, err := c.GetSharedFolderContents(h, "tok"); return err },
			http.MethodGet, "/api/share/folder/tok", ""},
		{"browse shared subfolder", func(c *Client) error { _, err := c.BrowseSharedSubFolder(h, "tok", "sub"); return err },
			http.MethodGet, "/api/share/folder/tok/browse/sub", ""},
		{"download shared folder file", func(c *Client) error {
			resp, err := c.DownloadSharedFolderFile(h, "tok", "u1")
			if err == nil {
				_ = resp.Body.Close()
			}
			return err
		}, http.MethodGet, "/api/share/folder/tok/file/u1", ""},
		{"create file user share", func(c *Client) error {
			_, err := c.CreateFileUserShare(h, "f1", CreateUserShareRequest{Email: "a@b.c", Role: "viewer"})
			return err
		}, http.MethodPost, "/v1/file/f1/user-shares", `{"email":"a@b.c","role":"viewer"}`},
		{"create folder user share", func(c *Client) error {
			_, err := c.CreateFolderUserShare(h, "d1", CreateUserShareRequest{Email: "a@b.c", Role: "editor"})
			return err
		}, http.MethodPost, "/v1/folder/d1/user-shares", `{"email":"a@b.c","role":"editor"}`},
		{"list file user shares", func(c *Client) error { _, err := c.ListFileUserShares(h, "f1"); return err },
			http.MethodGet, "/v1/file/f1/user-shares", ""},
		{"list folder user shares", func(c *Client) error { _, err := c.ListFolderUserShares(h, "d1"); return err },
			http.MethodGet, "/v1/folder/d1/user-shares", ""},
		{"update user share", func(c *Client) error {
			return c.UpdateUserShare(h, 42, UpdateUserShareRequest{Role: "editor"})
		}, http.MethodPatch, "/v1/user-shares/42", `{"role":"editor"}`},
		{"delete user share", func(c *Client) error { return c.DeleteUserShare(h, 42) },
			http.MethodDelete, "/v1/user-shares/42", ""},
		{"shared with me", func(c *Client) error { _, err := c.ListSharedWithMe(h); return err },
			http.MethodGet, "/v1/shared-with-me", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotMethod, gotPath, gotAuth, gotBody string
			c, done := recordingServer(t, func(r *http.Request, body []byte) {
				gotMethod, gotPath, gotAuth, gotBody = r.Method, r.URL.Path, r.Header.Get("Authorization"), string(body)
			})
			defer done()

			if err := tt.call(c); err != nil {
				t.Fatalf("call returned error: %v", err)
			}
			if gotMethod != tt.wantMethod || gotPath != tt.wantPath {
				t.Errorf("request = %s %s, want %s %s", gotMethod, gotPath, tt.wantMethod, tt.wantPath)
			}
			if gotAuth != "Token abc" {
				t.Errorf("Authorization = %q, want the caller's header forwarded", gotAuth)
			}
			if tt.wantBody != "" && gotBody != tt.wantBody {
				t.Errorf("body = %s, want %s", gotBody, tt.wantBody)
			}
		})
	}
}

func TestCreateShareLinkOmitsUnsetExpiry(t *testing.T) {
	t.Parallel()

	expiry := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name       string
		expiresAt  *time.Time
		wantExpiry bool
	}{
		{"nil expiry is omitted", nil, false},
		{"set expiry is sent", &expiry, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var got map[string]any
			c, done := recordingServer(t, func(r *http.Request, body []byte) {
				if err := json.Unmarshal(body, &got); err != nil {
					t.Errorf("decode request body %q: %v", body, err)
				}
			})
			defer done()

			if _, err := c.CreateShareLink(http.Header{}, "f1", CreateShareLinkRequest{ExpiresAt: tt.expiresAt}); err != nil {
				t.Fatalf("CreateShareLink: %v", err)
			}
			if _, has := got["expires_at"]; has != tt.wantExpiry {
				t.Errorf("expires_at present = %v, want %v (body %v)", has, tt.wantExpiry, got)
			}
		})
	}
}

func TestShareErrorsAreAPIErrors(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"authentication required"}`))
	}))
	t.Cleanup(srv.Close) // not defer: parallel subtests outlive this function body
	c := NewClient(srv.URL)

	tests := []struct {
		name string
		call func() error
	}{
		{"json route", func() error { _, err := c.GetShareLinkMeta(http.Header{}, "tok"); return err }},
		{"raw download route", func() error { _, err := c.DownloadSharedFile(http.Header{}, "tok"); return err }},
		{"raw folder download route", func() error { _, err := c.DownloadSharedFolderFile(http.Header{}, "tok", "u"); return err }},
		{"upload route", func() error {
			return c.UploadToSharedFolder(http.Header{}, "tok", "a.txt", strings.NewReader("x"), "")
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			apiErr, ok := tt.call().(*APIError)
			if !ok {
				t.Fatalf("error is not *APIError")
			}
			if apiErr.StatusCode != http.StatusUnauthorized || apiErr.Message != "authentication required" {
				t.Errorf("apiErr = %+v, want 401 with decoded message", apiErr)
			}
		})
	}
}

func TestUploadToSharedFolder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		target     string
		wantFolder string
		wantQuery  string
	}{
		{"no target uploads to share root", "", "", ""},
		{"target folder is sent as query param", "abc-123", "abc-123", "folder=abc-123"},
		{"target folder is query escaped", "a&b=c d", "a&b=c d", "folder=a%26b%3Dc+d"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotMethod, gotPath, gotRawQuery, gotFilename, gotContent, gotFolder string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod, gotPath, gotRawQuery, gotFolder = r.Method, r.URL.Path, r.URL.RawQuery, r.URL.Query().Get("folder")
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					t.Errorf("ParseMultipartForm: %v", err)
					return
				}
				file, hdr, err := r.FormFile("file")
				if err != nil {
					t.Errorf("FormFile: %v", err)
					return
				}
				defer func() { _ = file.Close() }()
				gotFilename = hdr.Filename
				b, err := io.ReadAll(file)
				if err != nil {
					t.Errorf("read uploaded file: %v", err)
				}
				gotContent = string(b)
				w.WriteHeader(http.StatusCreated)
			}))
			defer srv.Close()

			c := NewClient(srv.URL)
			if err := c.UploadToSharedFolder(http.Header{}, "tok", "hello.txt", strings.NewReader("hello"), tt.target); err != nil {
				t.Fatalf("UploadToSharedFolder: %v", err)
			}
			if gotMethod != http.MethodPost || gotPath != "/api/share/folder/tok/upload" {
				t.Errorf("request = %s %s, want POST /api/share/folder/tok/upload", gotMethod, gotPath)
			}
			if gotRawQuery != tt.wantQuery {
				t.Errorf("raw query = %q, want %q", gotRawQuery, tt.wantQuery)
			}
			if gotFolder != tt.wantFolder {
				t.Errorf("folder param = %q, want %q", gotFolder, tt.wantFolder)
			}
			if gotFilename != "hello.txt" || gotContent != "hello" {
				t.Errorf("file = %q/%q, want hello.txt/hello", gotFilename, gotContent)
			}
		})
	}
}
