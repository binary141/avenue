package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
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

func TestAccessLevelError(t *testing.T) {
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
		{name: "exact level is allowed", level: db.AccessEditor, minAccess: db.AccessEditor, wantOK: true},
		{name: "higher level is allowed", level: db.AccessOwner, minAccess: db.AccessViewer, wantOK: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := accessLevelError(tt.level, tt.minAccess, "folder")
			if (err == nil) != tt.wantOK {
				t.Fatalf("accessLevelError() = %v, want ok %v", err, tt.wantOK)
			}
			if tt.wantOK {
				return
			}
			status, msg := accessStatus(err)
			if status != tt.wantStatus || msg != tt.wantMsg {
				t.Errorf("accessStatus() = (%d, %q), want (%d, %q)", status, msg, tt.wantStatus, tt.wantMsg)
			}
		})
	}
}

func TestAccessStatusCheckFailure(t *testing.T) {
	t.Parallel()

	err := fmt.Errorf("unable to check access: %w", errors.New("connection refused"))
	if status, _ := accessStatus(err); status != http.StatusInternalServerError {
		t.Errorf("accessStatus(%v) status = %d, want %d", err, status, http.StatusInternalServerError)
	}

	wrapped := fmt.Errorf("upload: %w", &accessError{kind: "folder", visible: true})
	if status, _ := accessStatus(wrapped); status != http.StatusForbidden {
		t.Errorf("accessStatus(%v) status = %d, want %d", wrapped, status, http.StatusForbidden)
	}
}

func TestResolveUploadOwnerOwnRoot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		userID     string
		wantOwner  int64
		wantErr    bool
		wantStatus int
	}{
		{name: "numeric user owns their root", userID: "42", wantOwner: 42},
		{name: "non-numeric user id is a server error", userID: "abc", wantErr: true, wantStatus: http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			owner, err := resolveUploadOwner(tt.userID, "")
			if (err != nil) != tt.wantErr || owner != tt.wantOwner {
				t.Fatalf("resolveUploadOwner() = (%d, %v), want (%d, error %v)", owner, err, tt.wantOwner, tt.wantErr)
			}
			if !tt.wantErr {
				return
			}
			if status, _ := accessStatus(err); status != tt.wantStatus {
				t.Errorf("accessStatus() status = %d, want %d", status, tt.wantStatus)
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
