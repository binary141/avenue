package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"avenue/backend/db"
	"avenue/backend/sdk"
	"avenue/backend/shared"

	"github.com/gin-gonic/gin"
)

// newFilesTestContext builds a gin context for a request, optionally authenticated
// as userID the same way the session middleware does (a value on the request
// context). An empty userID leaves the request unauthenticated.
func newFilesTestContext(t *testing.T, method, target, body, userID string, params gin.Params) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()

	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if userID != "" {
		req = req.WithContext(context.WithValue(req.Context(), shared.USERCOOKIENAME, userID))
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req
	c.Params = params
	return c, w
}

func decodeFilesMessage(t *testing.T, w *httptest.ResponseRecorder) sdk.MessageResponse {
	t.Helper()

	var msg sdk.MessageResponse
	if err := json.Unmarshal(w.Body.Bytes(), &msg); err != nil {
		t.Fatalf("response body %q is not a MessageResponse: %v", w.Body.String(), err)
	}
	return msg
}

// These cases all fail request validation before the handler touches the
// database, so they can run without one.
func TestHandlersRejectInvalidRequestsBeforeDB(t *testing.T) {
	t.Parallel()

	s := &Server{}

	tests := []struct {
		name       string
		handler    func(*gin.Context)
		method     string
		target     string
		body       string
		userID     string
		params     gin.Params
		wantStatus int
		wantMsg    string
	}{
		{
			name:       "BulkDelete without a user id is a server error",
			handler:    s.BulkDelete,
			method:     http.MethodDelete,
			target:     "/v1/files/bulk-delete",
			body:       `{"fileIds":["a"]}`,
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:       "BulkDelete with malformed JSON",
			handler:    s.BulkDelete,
			method:     http.MethodDelete,
			target:     "/v1/files/bulk-delete",
			body:       `{"fileIds":`,
			userID:     "1",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "BulkDelete with empty id lists",
			handler:    s.BulkDelete,
			method:     http.MethodDelete,
			target:     "/v1/files/bulk-delete",
			body:       `{"fileIds":[],"folderIds":[]}`,
			userID:     "1",
			wantStatus: http.StatusBadRequest,
			wantMsg:    "no file or folder ids provided",
		},
		{
			name:       "BulkRestore with no ids",
			handler:    s.BulkRestore,
			method:     http.MethodPatch,
			target:     "/v1/files/bulk-restore",
			body:       `{}`,
			userID:     "1",
			wantStatus: http.StatusBadRequest,
			wantMsg:    "no file or folder ids provided",
		},
		{
			name:       "BulkRestore with malformed JSON",
			handler:    s.BulkRestore,
			method:     http.MethodPatch,
			target:     "/v1/files/bulk-restore",
			body:       `not json`,
			userID:     "1",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "BulkMove with no ids",
			handler:    s.BulkMove,
			method:     http.MethodPatch,
			target:     "/v1/files/bulk-move",
			body:       `{"parent":"some-folder"}`,
			userID:     "1",
			wantStatus: http.StatusBadRequest,
			wantMsg:    "no file or folder ids provided",
		},
		{
			name:       "BulkMove with malformed JSON",
			handler:    s.BulkMove,
			method:     http.MethodPatch,
			target:     "/v1/files/bulk-move",
			body:       `[`,
			userID:     "1",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "CreateFolder without a name",
			handler:    s.CreateFolder,
			method:     http.MethodPost,
			target:     "/v1/folder",
			body:       `{"parent":""}`,
			userID:     "1",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "CreateFolder without a user id",
			handler:    s.CreateFolder,
			method:     http.MethodPost,
			target:     "/v1/folder",
			body:       `{"name":"x"}`,
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:       "UpdateFolderName with empty name",
			handler:    s.UpdateFolderName,
			method:     http.MethodPatch,
			target:     "/v1/folder/f/",
			userID:     "1",
			params:     gin.Params{{Key: "folderID", Value: "f"}, {Key: "folderName", Value: ""}},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "UpdateFileName with empty name",
			handler:    s.UpdateFileName,
			method:     http.MethodPatch,
			target:     "/v1/file/f/",
			userID:     "1",
			params:     gin.Params{{Key: "fileID", Value: "f"}, {Key: "fileName", Value: ""}},
			wantStatus: http.StatusBadRequest,
			wantMsg:    "filename can't be empty",
		},
		{
			name:       "MoveFile with malformed JSON",
			handler:    s.MoveFile,
			method:     http.MethodPatch,
			target:     "/v1/file/f/move",
			body:       `{`,
			userID:     "1",
			params:     gin.Params{{Key: "fileID", Value: "f"}},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "SearchFiles with empty query",
			handler:    s.SearchFiles,
			method:     http.MethodGet,
			target:     "/v1/folder/files/",
			userID:     "1",
			params:     gin.Params{{Key: "fileName", Value: ""}},
			wantStatus: http.StatusBadRequest,
			wantMsg:    "search query can't be empty",
		},
		{
			name:       "ListFolderContents with unknown type filter",
			handler:    s.ListFolderContents,
			method:     http.MethodGet,
			target:     "/v1/folder/list/?type=symlink",
			userID:     "1",
			wantStatus: http.StatusBadRequest,
			wantMsg:    "type must be 'folder' or 'file'",
		},
		{
			name:       "ListFolderContents without a user id",
			handler:    s.ListFolderContents,
			method:     http.MethodGet,
			target:     "/v1/folder/list/",
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:       "ListTrash without a user id",
			handler:    s.ListTrash,
			method:     http.MethodGet,
			target:     "/v1/trash",
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:       "DownloadFilesZip with no ids",
			handler:    s.DownloadFilesZip,
			method:     http.MethodGet,
			target:     "/v1/files/zip",
			userID:     "1",
			wantStatus: http.StatusBadRequest,
			wantMsg:    "no file or folder ids provided",
		},
		{
			name:       "DownloadFilesZip with a folder and a file",
			handler:    s.DownloadFilesZip,
			method:     http.MethodGet,
			target:     "/v1/files/zip?ids=11111111-1111-4111-8111-111111111111&folderIds=22222222-2222-4222-8222-222222222222",
			userID:     "1",
			wantStatus: http.StatusBadRequest,
			wantMsg:    "a folder can't be downloaded alongside other files or folders",
		},
		{
			name:       "DownloadFilesZip with two folders",
			handler:    s.DownloadFilesZip,
			method:     http.MethodGet,
			target:     "/v1/files/zip?folderIds=22222222-2222-4222-8222-222222222222&folderIds=33333333-3333-4333-8333-333333333333",
			userID:     "1",
			wantStatus: http.StatusBadRequest,
			wantMsg:    "a folder can't be downloaded alongside other files or folders",
		},
		{
			name:       "DownloadFilesZip with an id that is not a uuid",
			handler:    s.DownloadFilesZip,
			method:     http.MethodGet,
			target:     "/v1/files/zip?ids=not-a-uuid",
			userID:     "1",
			wantStatus: http.StatusBadRequest,
			wantMsg:    "invalid request",
		},
		{
			name:       "DownloadFilesZip with too many ids",
			handler:    s.DownloadFilesZip,
			method:     http.MethodGet,
			target:     "/v1/files/zip?" + strings.Repeat("ids=11111111-1111-4111-8111-111111111111&", sdk.MaxZipDownloadIDs+1),
			userID:     "1",
			wantStatus: http.StatusBadRequest,
			wantMsg:    "invalid request",
		},
		{
			name:       "DownloadFilesZip without a user id",
			handler:    s.DownloadFilesZip,
			method:     http.MethodGet,
			target:     "/v1/files/zip?ids=f1",
			wantStatus: http.StatusInternalServerError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, w := newFilesTestContext(t, tt.method, tt.target, tt.body, tt.userID, tt.params)
			tt.handler(c)

			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", w.Code, tt.wantStatus, w.Body.String())
			}
			if tt.wantMsg != "" {
				if got := decodeFilesMessage(t, w).Message; got != tt.wantMsg {
					t.Errorf("message = %q, want %q", got, tt.wantMsg)
				}
			}
		})
	}
}

func TestCheckAccess(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		level      int
		minAccess  int
		wantOK     bool
		wantStatus int
		wantMsg    string
	}{
		{name: "no access reports not found", level: db.AccessNone, minAccess: db.AccessViewer, wantStatus: http.StatusNotFound, wantMsg: "folder not found"},
		{name: "no access is not found even when no access is required", level: db.AccessNone, minAccess: db.AccessNone, wantStatus: http.StatusNotFound, wantMsg: "folder not found"},
		{name: "viewer cannot edit", level: db.AccessViewer, minAccess: db.AccessEditor, wantStatus: http.StatusForbidden, wantMsg: "you don't have permission to do that to this folder"},
		{name: "editor cannot own", level: db.AccessEditor, minAccess: db.AccessOwner, wantStatus: http.StatusForbidden, wantMsg: "you don't have permission to do that to this folder"},
		{name: "exact level is allowed", level: db.AccessEditor, minAccess: db.AccessEditor, wantOK: true, wantStatus: http.StatusOK},
		{name: "higher level is allowed", level: db.AccessOwner, minAccess: db.AccessViewer, wantOK: true, wantStatus: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, w := newFilesTestContext(t, http.MethodGet, "/", "", "1", nil)
			if got := checkAccess(c, tt.level, tt.minAccess, "folder"); got != tt.wantOK {
				t.Fatalf("checkAccess() = %v, want %v", got, tt.wantOK)
			}
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			if tt.wantMsg != "" {
				if got := decodeFilesMessage(t, w).Message; got != tt.wantMsg {
					t.Errorf("message = %q, want %q", got, tt.wantMsg)
				}
			}
		})
	}
}

func TestResolveUploadOwnerOwnRoot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		userID     string
		wantOwner  int64
		wantOK     bool
		wantStatus int
	}{
		{name: "numeric user owns their root", userID: "42", wantOwner: 42, wantOK: true, wantStatus: http.StatusOK},
		{name: "non-numeric user id is a server error", userID: "abc", wantStatus: http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, w := newFilesTestContext(t, http.MethodPost, "/", "", tt.userID, nil)
			owner, ok := resolveUploadOwner(c, tt.userID, "")
			if ok != tt.wantOK || owner != tt.wantOwner {
				t.Errorf("resolveUploadOwner() = (%d, %v), want (%d, %v)", owner, ok, tt.wantOwner, tt.wantOK)
			}
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}
}

// Not parallel: t.Setenv is incompatible with t.Parallel.
func TestDashboardInfoWithoutUser(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want sdk.V1DashboardResponse
	}{
		{
			name: "defaults",
			want: sdk.V1DashboardResponse{
				MaxFileSize:     shared.DEFAULTMAXFILESIZE,
				UploadChunkSize: shared.DEFAULTUPLOADCHUNKSIZE,
			},
		},
		{
			name: "env overrides and sharing flags",
			env: map[string]string{
				"MAX_FILE_BYTE_SIZE":    "1000",
				"UPLOAD_CHUNK_SIZE":     "256",
				"ENABLE_FILE_SHARING":   "true",
				"ENABLE_FOLDER_SHARING": "true",
			},
			want: sdk.V1DashboardResponse{
				MaxFileSize:          1000,
				UploadChunkSize:      256,
				FileSharingEnabled:   true,
				FolderSharingEnabled: true,
			},
		},
		{
			name: "only file sharing enabled",
			env:  map[string]string{"ENABLE_FILE_SHARING": "true"},
			want: sdk.V1DashboardResponse{
				MaxFileSize:        shared.DEFAULTMAXFILESIZE,
				UploadChunkSize:    shared.DEFAULTUPLOADCHUNKSIZE,
				FileSharingEnabled: true,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, k := range []string{"MAX_FILE_BYTE_SIZE", "UPLOAD_CHUNK_SIZE", "ENABLE_FILE_SHARING", "ENABLE_FOLDER_SHARING"} {
				t.Setenv(k, tt.env[k])
			}

			c, w := newFilesTestContext(t, http.MethodGet, "/v1/dashboard", "", "", nil)
			(&Server{}).DashboardInfo(c)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", w.Code)
			}
			var got sdk.V1DashboardResponse
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if got != tt.want {
				t.Errorf("response = %+v, want %+v", got, tt.want)
			}
		})
	}
}
