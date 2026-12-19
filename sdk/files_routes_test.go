package sdk

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// The file, folder, trash and dashboard methods must hit exactly the routes
// registered in handlers.SetupRoutes with the body shape the handlers bind.
func TestFileAndFolderRoutes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		call       func(c *Client) error
		wantMethod string
		wantURI    string
		wantBody   string
	}{
		{
			name:       "CreateFolder at root",
			call:       func(c *Client) error { return c.CreateFolder(http.Header{}, "docs", "") },
			wantMethod: http.MethodPost,
			wantURI:    "/v1/folder",
			wantBody:   `{"name":"docs","parent":""}`,
		},
		{
			name:       "CreateFolder in a parent",
			call:       func(c *Client) error { return c.CreateFolder(http.Header{}, "docs", "p-1") },
			wantMethod: http.MethodPost,
			wantURI:    "/v1/folder",
			wantBody:   `{"name":"docs","parent":"p-1"}`,
		},
		{
			name: "DeleteFolder",
			call: func(c *Client) error {
				_, err := c.DeleteFolder(http.Header{}, "f-1")
				return err
			},
			wantMethod: http.MethodDelete,
			wantURI:    "/v1/folder/f-1",
		},
		{
			name:       "RestoreFolder",
			call:       func(c *Client) error { return c.RestoreFolder(http.Header{}, "f-1") },
			wantMethod: http.MethodPatch,
			wantURI:    "/v1/folder/f-1/restore",
		},
		{
			name:       "PurgeFolder",
			call:       func(c *Client) error { return c.PurgeFolder(http.Header{}, "f-1") },
			wantMethod: http.MethodDelete,
			wantURI:    "/v1/folder/f-1/purge",
		},
		{
			name: "ListFiles",
			call: func(c *Client) error {
				_, err := c.ListFiles(http.Header{})
				return err
			},
			wantMethod: http.MethodGet,
			wantURI:    "/v1/file/list",
		},
		{
			name: "DownloadFile",
			call: func(c *Client) error {
				resp, err := c.DownloadFile(http.Header{}, "u-1")
				if err == nil {
					_ = resp.Body.Close()
				}
				return err
			},
			wantMethod: http.MethodGet,
			wantURI:    "/v1/file/u-1",
		},
		{
			name: "CreateFileDownloadLink",
			call: func(c *Client) error {
				_, err := c.CreateFileDownloadLink(http.Header{}, "u-1")
				return err
			},
			wantMethod: http.MethodPost,
			wantURI:    "/v1/file/u-1/download-link",
		},
		{
			name: "DownloadWithLink",
			call: func(c *Client) error {
				resp, err := c.DownloadWithLink("tok")
				if err == nil {
					_ = resp.Body.Close()
				}
				return err
			},
			wantMethod: http.MethodGet,
			wantURI:    "/api/download/tok",
		},
		{
			name:       "MoveFile to a folder",
			call:       func(c *Client) error { return c.MoveFile(http.Header{}, "u-1", "p-1") },
			wantMethod: http.MethodPatch,
			wantURI:    "/v1/file/u-1/move",
			wantBody:   `{"parent":"p-1"}`,
		},
		{
			name:       "MoveFile to the root sends an empty parent",
			call:       func(c *Client) error { return c.MoveFile(http.Header{}, "u-1", "") },
			wantMethod: http.MethodPatch,
			wantURI:    "/v1/file/u-1/move",
			wantBody:   `{"parent":""}`,
		},
		{
			name:       "DeleteFile",
			call:       func(c *Client) error { return c.DeleteFile(http.Header{}, "u-1") },
			wantMethod: http.MethodDelete,
			wantURI:    "/v1/file/u-1",
		},
		{
			name:       "RestoreFile",
			call:       func(c *Client) error { return c.RestoreFile(http.Header{}, "u-1") },
			wantMethod: http.MethodPatch,
			wantURI:    "/v1/file/u-1/restore",
		},
		{
			name:       "PurgeFile",
			call:       func(c *Client) error { return c.PurgeFile(http.Header{}, "u-1") },
			wantMethod: http.MethodDelete,
			wantURI:    "/v1/file/u-1/purge",
		},
		{
			name: "BulkDelete",
			call: func(c *Client) error {
				_, err := c.BulkDelete(http.Header{}, BulkDeleteRequest{FileIDs: []string{"a"}, FolderIDs: []string{"b"}})
				return err
			},
			wantMethod: http.MethodDelete,
			wantURI:    "/v1/files/bulk-delete",
			wantBody:   `{"fileIds":["a"],"folderIds":["b"]}`,
		},
		{
			name: "BulkRestore",
			call: func(c *Client) error {
				_, err := c.BulkRestore(http.Header{}, BulkRestoreRequest{FileIDs: []string{"a"}})
				return err
			},
			wantMethod: http.MethodPatch,
			wantURI:    "/v1/files/bulk-restore",
			wantBody:   `{"fileIds":["a"],"folderIds":null}`,
		},
		{
			name: "BulkMove",
			call: func(c *Client) error {
				_, err := c.BulkMove(http.Header{}, BulkMoveRequest{FolderIDs: []string{"b"}, Parent: "p-1"})
				return err
			},
			wantMethod: http.MethodPatch,
			wantURI:    "/v1/files/bulk-move",
			wantBody:   `{"fileIds":null,"folderIds":["b"],"parent":"p-1"}`,
		},
		{
			name: "BulkMove with a conflict strategy",
			call: func(c *Client) error {
				_, err := c.BulkMove(http.Header{}, BulkMoveRequest{FileIDs: []string{"a"}, Parent: "p-1", Conflict: ConflictSkip})
				return err
			},
			wantMethod: http.MethodPatch,
			wantURI:    "/v1/files/bulk-move",
			wantBody:   `{"fileIds":["a"],"folderIds":null,"parent":"p-1","conflict":"skip"}`,
		},
		{
			name: "MoveFileWithConflict",
			call: func(c *Client) error {
				_, err := c.MoveFileWithConflict(http.Header{}, "u-1", "p-1", ConflictReplace)
				return err
			},
			wantMethod: http.MethodPatch,
			wantURI:    "/v1/file/u-1/move",
			wantBody:   `{"parent":"p-1","conflict":"replace"}`,
		},
		{
			name:       "EmptyTrash",
			call:       func(c *Client) error { return c.EmptyTrash(http.Header{}) },
			wantMethod: http.MethodPost,
			wantURI:    "/v1/trash/empty",
		},
		{
			name: "DashboardInfo",
			call: func(c *Client) error {
				_, err := c.DashboardInfo(http.Header{})
				return err
			},
			wantMethod: http.MethodGet,
			wantURI:    "/v1/dashboard",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotMethod, gotURI, gotBody string
			c, done := recordingServer(t, func(r *http.Request, body []byte) {
				gotMethod, gotURI, gotBody = r.Method, r.RequestURI, string(body)
			})
			defer done()

			if err := tt.call(c); err != nil {
				t.Fatalf("call failed: %v", err)
			}
			if gotMethod != tt.wantMethod || gotURI != tt.wantURI {
				t.Errorf("request = %s %s, want %s %s", gotMethod, gotURI, tt.wantMethod, tt.wantURI)
			}
			if gotBody != tt.wantBody {
				t.Errorf("body = %q, want %q", gotBody, tt.wantBody)
			}
		})
	}
}

func TestDownloadFilesZipQuery(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		req     DownloadFilesZipRequest
		wantIDs []string
		wantDir []string
	}{
		{name: "several files", req: DownloadFilesZipRequest{FileIDs: []string{"a", "b"}}, wantIDs: []string{"a", "b"}},
		{name: "one folder", req: DownloadFilesZipRequest{FolderIDs: []string{"d"}}, wantDir: []string{"d"}},
		{name: "ids are url-encoded", req: DownloadFilesZipRequest{FileIDs: []string{"a&b=c"}}, wantIDs: []string{"a&b=c"}},
		{name: "empty request sends no ids"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotPath string
			var gotIDs, gotDirs []string
			c, done := recordingServer(t, func(r *http.Request, _ []byte) {
				gotPath = r.URL.Path
				gotIDs = r.URL.Query()["ids"]
				gotDirs = r.URL.Query()["folderIds"]
			})
			defer done()

			resp, err := c.DownloadFilesZip(http.Header{}, tt.req)
			if err != nil {
				t.Fatalf("DownloadFilesZip: %v", err)
			}
			_ = resp.Body.Close()

			if gotPath != "/v1/files/zip" {
				t.Errorf("path = %q, want /v1/files/zip", gotPath)
			}
			if !reflect.DeepEqual(gotIDs, tt.wantIDs) {
				t.Errorf("ids = %v, want %v", gotIDs, tt.wantIDs)
			}
			if !reflect.DeepEqual(gotDirs, tt.wantDir) {
				t.Errorf("folderIds = %v, want %v", gotDirs, tt.wantDir)
			}
		})
	}
}

func TestListOptionsQuery(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		opts ListOptions
		want string
	}{
		{name: "zero value is empty", want: ""},
		{name: "non-positive page and limit are omitted", opts: ListOptions{Page: -1, Limit: 0}, want: ""},
		{name: "every field", opts: ListOptions{Page: 3, Limit: 25, Sort: SortDesc, SortBy: SortByDate, Type: FolderItemTypeFolder}, want: "limit=25&page=3&sort=desc&sortBy=date&type=folder"},
		{name: "sort constants are lowercase wire values", opts: ListOptions{Sort: SortAsc, SortBy: SortByName}, want: "sort=asc&sortBy=name"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.opts.query(); got != tt.want {
				t.Errorf("query() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSortConstantsWireValues(t *testing.T) {
	t.Parallel()

	// The handlers compare against these literals, so renaming one silently
	// breaks ordering.
	tests := []struct {
		got  string
		want string
	}{
		{string(SortAsc), "asc"},
		{string(SortDesc), "desc"},
		{string(SortByName), "name"},
		{string(SortBySize), "size"},
		{string(SortByDate), "date"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("constant = %q, want %q", tt.got, tt.want)
		}
	}
}

func TestDashboardInfoDecodes(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"maxFileSize":          100,
			"uploadChunkSize":      10,
			"fileSharingEnabled":   true,
			"folderSharingEnabled": false,
		})
	}))
	defer srv.Close()

	got, err := NewClient(srv.URL).DashboardInfo(http.Header{})
	if err != nil {
		t.Fatalf("DashboardInfo: %v", err)
	}
	want := V1DashboardResponse{MaxFileSize: 100, UploadChunkSize: 10, FileSharingEnabled: true}
	if got != want {
		t.Errorf("response = %+v, want %+v", got, want)
	}
}

func TestFileRoutesSurfaceAPIErrors(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"file not found"}`))
	}))
	defer srv.Close()

	err := NewClient(srv.URL).DeleteFile(http.Header{}, "missing")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", apiErr.StatusCode)
	}
}
