package apitests

import (
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/binary141/avenue/sdk"
)

// resultNames returns the names of a search's results, sorted.
func resultNames(resp sdk.V1SearchFilesResponse) []string {
	names := make([]string, 0, len(resp.Items))
	for _, r := range resp.Items {
		names = append(names, r.Name)
	}
	sort.Strings(names)
	return names
}

// TestSearchFiles searches a fresh user's drive, so drive-wide searches see
// exactly the files the test puts there.
func TestSearchFiles(t *testing.T) {
	t.Parallel()
	client, h := authedClient(t)

	projects := mustCreateFolder(t, client, h, "Projects", "")
	deep := mustCreateFolder(t, client, h, "Deep", projects)

	mustUploadChunked(t, client, h, "Report-2025.pdf", strings.Repeat("r", 300), "")
	mustUploadChunked(t, client, h, "notes.txt", strings.Repeat("n", 10), "")
	mustUploadChunked(t, client, h, "100%.txt", "x", "")
	mustUploadChunked(t, client, h, "a_b.txt", "x", "")
	mustUploadChunked(t, client, h, "axb.txt", "x", "")
	mustUploadChunked(t, client, h, "photo.jpg", strings.Repeat("p", 5000), projects)
	mustUploadChunked(t, client, h, "deep report.pdf", strings.Repeat("d", 200), deep)
	empty := mustUpload(t, client, h, "empty.txt", "", "")
	cleanupFile(t, client, h, empty.UUID)
	trashed := mustUploadChunked(t, client, h, "report-old.pdf", "old", "")
	if err := client.DeleteFile(h, trashed.UUID); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}

	hourAgo, inAnHour := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	all := []string{"100%.txt", "Report-2025.pdf", "a_b.txt", "axb.txt", "deep report.pdf", "empty.txt", "notes.txt", "photo.jpg"}

	tests := []struct {
		name string
		req  sdk.SearchFilesRequest
		want []string
	}{
		{name: "no filters lists the whole drive, without the trash", req: sdk.SearchFilesRequest{}, want: all},
		{name: "name matches anywhere, ignoring case, in every folder", req: sdk.SearchFilesRequest{Query: "REPORT"}, want: []string{"Report-2025.pdf", "deep report.pdf"}},
		{name: "percent is matched literally", req: sdk.SearchFilesRequest{Query: "100%"}, want: []string{"100%.txt"}},
		{name: "underscore is matched literally", req: sdk.SearchFilesRequest{Query: "a_b"}, want: []string{"a_b.txt"}},
		{name: "folder search includes subfolders", req: sdk.SearchFilesRequest{FolderID: projects}, want: []string{"deep report.pdf", "photo.jpg"}},
		{name: "folder search with a name", req: sdk.SearchFilesRequest{FolderID: projects, Query: "report"}, want: []string{"deep report.pdf"}},
		{name: "one extension", req: sdk.SearchFilesRequest{Extensions: []string{"pdf"}}, want: []string{"Report-2025.pdf", "deep report.pdf"}},
		{name: "several extensions", req: sdk.SearchFilesRequest{Extensions: []string{"jpg", "pdf"}, Query: "o"}, want: []string{"Report-2025.pdf", "deep report.pdf", "photo.jpg"}},
		{name: "minimum size", req: sdk.SearchFilesRequest{MinSize: 300}, want: []string{"Report-2025.pdf", "photo.jpg"}},
		{name: "size range is inclusive", req: sdk.SearchFilesRequest{MinSize: 10, MaxSize: ptr(int64(300))}, want: []string{"Report-2025.pdf", "deep report.pdf", "notes.txt"}},
		{name: "max size 0 finds empty files", req: sdk.SearchFilesRequest{MaxSize: ptr(int64(0))}, want: []string{"empty.txt"}},
		{name: "created in a range", req: sdk.SearchFilesRequest{CreatedAfter: hourAgo, CreatedBefore: inAnHour, Extensions: []string{"jpg"}}, want: []string{"photo.jpg"}},
		{name: "created after now finds nothing", req: sdk.SearchFilesRequest{CreatedAfter: inAnHour}, want: []string{}},
		{name: "no match", req: sdk.SearchFilesRequest{Query: "zzz"}, want: []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			resp, err := client.FindFiles(h, tt.req)
			if err != nil {
				t.Fatalf("FindFiles: %v", err)
			}
			if got := resultNames(resp); !slices.Equal(got, tt.want) {
				t.Errorf("FindFiles(%+v) = %v, want %v", tt.req, got, tt.want)
			}
			if resp.Total != len(tt.want) {
				t.Errorf("Total = %d, want %d", resp.Total, len(tt.want))
			}
		})
	}

	t.Run("results carry their folder", func(t *testing.T) {
		t.Parallel()
		resp, err := client.FindFiles(h, sdk.SearchFilesRequest{Query: "report"})
		if err != nil {
			t.Fatalf("FindFiles: %v", err)
		}
		for _, r := range resp.Items {
			wantParent, wantFolder := "", ""
			if r.Name == "deep report.pdf" {
				wantParent, wantFolder = deep, "Deep"
			}
			if r.Parent != wantParent || r.FolderName != wantFolder {
				t.Errorf("%s is in %q (%s), want %q (%s)", r.Name, r.FolderName, r.Parent, wantFolder, wantParent)
			}
		}
	})

	t.Run("sorting and paging", func(t *testing.T) {
		t.Parallel()
		req := sdk.SearchFilesRequest{SortBy: sdk.SortBySize, Sort: sdk.SortDesc, Limit: 3, Page: 1}
		first, err := client.FindFiles(h, req)
		if err != nil {
			t.Fatalf("FindFiles page 1: %v", err)
		}
		names := make([]string, 0, len(first.Items))
		for _, r := range first.Items {
			names = append(names, r.Name)
		}
		if want := "photo.jpg,Report-2025.pdf,deep report.pdf"; strings.Join(names, ",") != want {
			t.Errorf("largest first = %s, want %s", strings.Join(names, ","), want)
		}
		if first.Total != len(all) || first.Page != 1 || first.Limit != 3 {
			t.Errorf("page 1: total %d page %d limit %d, want %d 1 3", first.Total, first.Page, first.Limit, len(all))
		}

		req.Page = 10
		past, err := client.FindFiles(h, req)
		if err != nil {
			t.Fatalf("FindFiles past the end: %v", err)
		}
		if len(past.Items) != 0 || past.Total != len(all) {
			t.Errorf("past the end: %d items, total %d; want 0 items, total %d", len(past.Items), past.Total, len(all))
		}
	})
}

// Searching under a folder follows the same access rules as listing it: a
// folder shared with the caller can be searched, anyone else's can't.
func TestSearchFilesAccess(t *testing.T) {
	t.Parallel()
	f := newShareFixture(t, sdk.UserShareRoleViewer)
	mustUploadChunked(t, f.client, f.alice, "shared-search.txt", "x", f.folderID)

	resp, err := f.client.FindFiles(f.bob, sdk.SearchFilesRequest{FolderID: f.folderID, Query: "shared-search"})
	if err != nil {
		t.Fatalf("FindFiles as a viewer: %v", err)
	}
	if got := resultNames(resp); !slices.Equal(got, []string{"shared-search.txt"}) {
		t.Errorf("viewer's search = %v, want [shared-search.txt]", got)
	}

	_, err = f.client.FindFiles(f.carol, sdk.SearchFilesRequest{FolderID: f.folderID})
	wantStatus(t, "searching a folder that isn't shared with you", err, http.StatusNotFound)

	// Without a folder the search covers the caller's own drive, so alice's
	// file doesn't show up for bob there.
	resp, err = f.client.FindFiles(f.bob, sdk.SearchFilesRequest{Query: "shared-search"})
	if err != nil {
		t.Fatalf("FindFiles (bob's drive): %v", err)
	}
	if len(resp.Items) != 0 {
		t.Errorf("bob's drive search found %v, want nothing", resultNames(resp))
	}
}

func TestSearchFilesValidation(t *testing.T) {
	t.Parallel()
	client, h := authedClient(t)

	tooManyExts := make([]string, sdk.MaxSearchExtensions+1)
	for i := range tooManyExts {
		tooManyExts[i] = "e"
	}
	now := time.Now()

	tests := []struct {
		name string
		req  sdk.SearchFilesRequest
	}{
		{name: "folder id that isn't a uuid", req: sdk.SearchFilesRequest{FolderID: "not-a-uuid"}},
		{name: "limit over the max", req: sdk.SearchFilesRequest{Limit: 201}},
		{name: "page over the max", req: sdk.SearchFilesRequest{Page: sdk.MaxSearchPage + 1}},
		{name: "unknown sort column", req: sdk.SearchFilesRequest{SortBy: "owner"}},
		{name: "unknown sort direction", req: sdk.SearchFilesRequest{Sort: "sideways"}},
		{name: "max size below min size", req: sdk.SearchFilesRequest{MinSize: 10, MaxSize: ptr(int64(5))}},
		{name: "too many extensions", req: sdk.SearchFilesRequest{Extensions: tooManyExts}},
		{name: "query too long", req: sdk.SearchFilesRequest{Query: strings.Repeat("q", 256)}},
		{name: "empty date range", req: sdk.SearchFilesRequest{CreatedAfter: now, CreatedBefore: now}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := client.FindFiles(h, tt.req)
			wantStatus(t, tt.name, err, http.StatusBadRequest)
		})
	}

	t.Run("requires a session", func(t *testing.T) {
		t.Parallel()
		_, err := client.FindFiles(http.Header{}, sdk.SearchFilesRequest{})
		wantStatus(t, "search without a session", err, http.StatusUnauthorized)
	})
}

// The deprecated path-based routes, through the deprecated SDK method, keep
// their old response (a plain array of files) but use the new matching.
func TestSearchFilesLegacyRoutes(t *testing.T) {
	t.Parallel()
	client, h := authedClient(t)
	_, stranger := authedClient(t)

	projects := mustCreateFolder(t, client, h, "Projects", "")
	deep := mustCreateFolder(t, client, h, "Deep", projects)
	// Lowercase names, so the expected name order holds under both C and
	// locale collations; the uppercase query still checks case is ignored.
	mustUploadChunked(t, client, h, "report.pdf", "r", "")
	mustUploadChunked(t, client, h, "100%.txt", "x", "")
	mustUploadChunked(t, client, h, "deep report.txt", "d", deep)
	mustUploadChunked(t, client, h, "other.txt", "o", projects)

	names := func(files []sdk.File) []string {
		out := make([]string, 0, len(files))
		for _, f := range files {
			out = append(out, f.Name)
		}
		return out
	}

	tests := []struct {
		name   string
		folder string
		query  string
		want   []string
	}{
		{name: "root route searches the whole drive, ignoring case", folder: "", query: "REPORT", want: []string{"deep report.txt", "report.pdf"}},
		{name: "folder route includes subfolders", folder: projects, query: "report", want: []string{"deep report.txt"}},
		{name: "special characters are matched literally", folder: "", query: "100%", want: []string{"100%.txt"}},
		{name: "no match is an empty array", folder: projects, query: "zzz", want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			files, err := client.SearchFiles(h, tt.folder, tt.query) //nolint:staticcheck // tests the deprecated method on purpose
			if err != nil {
				t.Fatalf("SearchFiles: %v", err)
			}
			if got := names(files); !slices.Equal(got, tt.want) {
				t.Errorf("SearchFiles(%q, %q) = %v, want %v (ordered by name)", tt.folder, tt.query, got, tt.want)
			}
		})
	}

	t.Run("someone else's folder is not found", func(t *testing.T) {
		t.Parallel()
		_, err := client.SearchFiles(stranger, projects, "report") //nolint:staticcheck // tests the deprecated method on purpose
		wantStatus(t, "legacy search in a stranger's folder", err, http.StatusNotFound)
	})

	t.Run("folder id must be a uuid", func(t *testing.T) {
		t.Parallel()
		_, err := client.SearchFiles(h, "not-a-uuid", "report") //nolint:staticcheck // tests the deprecated method on purpose
		wantStatus(t, "legacy search with a bad folder id", err, http.StatusBadRequest)
	})
}
