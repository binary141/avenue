package sdk

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestSearchFilesQuery(t *testing.T) {
	t.Parallel()

	zero := int64(0)
	after := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	tests := []struct {
		name string
		req  SearchFilesRequest
		want url.Values
	}{
		{name: "empty request sends no parameters", req: SearchFilesRequest{}, want: url.Values{}},
		{
			name: "name is query-escaped, not put in the path",
			req:  SearchFilesRequest{Query: "my file?#100%.txt"},
			want: url.Values{"q": {"my file?#100%.txt"}},
		},
		{
			name: "every filter",
			req: SearchFilesRequest{
				Query: "report", FolderID: "folder-uuid", Extensions: []string{"pdf", "docx"},
				MinSize: 10, MaxSize: &zero, CreatedAfter: after,
				Page: 2, Limit: 25, Sort: SortDesc, SortBy: SortBySize,
			},
			want: url.Values{
				"q": {"report"}, "folderId": {"folder-uuid"}, "ext": {"pdf", "docx"},
				"minSize": {"10"}, "maxSize": {"0"}, "createdAfter": {"2026-01-02T03:04:05Z"},
				"page": {"2"}, "limit": {"25"}, "sort": {"desc"}, "sortBy": {"size"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var gotPath string
			var gotQuery url.Values
			c, done := recordingServer(t, func(r *http.Request, _ []byte) {
				gotPath = r.URL.Path
				gotQuery = r.URL.Query()
			})
			defer done()

			if _, err := c.SearchFiles(http.Header{}, tt.req); err != nil {
				t.Fatalf("SearchFiles: %v", err)
			}
			if gotPath != "/v1/files" {
				t.Errorf("path = %q, want /v1/files", gotPath)
			}
			if gotQuery.Encode() != tt.want.Encode() {
				t.Errorf("query = %q, want %q", gotQuery.Encode(), tt.want.Encode())
			}
		})
	}
}
