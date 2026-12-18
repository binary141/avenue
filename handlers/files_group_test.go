package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"
)

func decodeFilesMessage(t *testing.T, w *httptest.ResponseRecorder) sdk.MessageResponse {
	t.Helper()

	var msg sdk.MessageResponse
	if err := json.Unmarshal(w.Body.Bytes(), &msg); err != nil {
		t.Fatalf("response body %q is not a MessageResponse: %v", w.Body.String(), err)
	}
	return msg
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

			c, w := newTestContext(http.MethodGet, "/", "", "1", nil)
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

			c, w := newTestContext(http.MethodPost, "/", "", tt.userID, nil)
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

			c, w := newTestContext(http.MethodGet, "/v1/dashboard", "", "", nil)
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
