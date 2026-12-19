package apitests

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

// filesWorkspace creates a uniquely named folder owned by alice and returns
// it, so each test lists and mutates a small, isolated tree instead of the
// account's whole root. The folder is trashed and purged on cleanup.
func filesWorkspace(t *testing.T) (*sdk.Client, http.Header, string) {
	t.Helper()

	client, alice, _, _ := sharedUsers(t)
	name := uniqueName("files-ws")
	if err := client.CreateFolder(alice.h, name, ""); err != nil {
		t.Fatalf("CreateFolder (workspace): %v", err)
	}
	ws := findItem(listRoot(t, client, alice.h), "folder", name)
	if ws == nil {
		t.Fatalf("workspace folder %q not found", name)
	}
	cleanupFolder(t, client, alice.h, ws.UUID)
	return client, alice.h, ws.UUID
}

func listFilesFolder(t *testing.T, client *sdk.Client, h http.Header, folderID string, opts sdk.ListOptions) sdk.V1FolderContentsResponse {
	t.Helper()
	contents, err := client.ListFolderContents(h, folderID, opts)
	if err != nil {
		t.Fatalf("ListFolderContents(%q): %v", folderID, err)
	}
	return contents
}

func filesItemNames(items []sdk.FolderItem) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, item.Name)
	}
	return names
}

func TestUploadDuplicateNamesAreRenamed(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)

	first := mustUpload(t, client, h, "report.txt", "one", ws)
	second := mustUpload(t, client, h, "report.txt", "two", ws)
	third := mustUpload(t, client, h, "report.txt", "three", ws)

	want := []string{"report.txt", "report (1).txt", "report (2).txt"}
	got := []string{first.Name, second.Name, third.Name}
	if !slices.Equal(got, want) {
		t.Fatalf("uploaded names = %v, want %v", got, want)
	}

	// A trashed file no longer holds its name, so it is handed out again.
	if err := client.DeleteFile(h, first.UUID); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	reused := mustUpload(t, client, h, "report.txt", "four", ws)
	if reused.Name != "report.txt" {
		t.Errorf("name after trashing the original = %q, want %q", reused.Name, "report.txt")
	}
}

func TestUploadSameNameInDifferentFolders(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)
	sub := mustCreateFolder(t, client, h, "sub", ws)

	mustUpload(t, client, h, "same.txt", "a", ws)
	inSub := mustUpload(t, client, h, "same.txt", "b", sub)
	if inSub.Name != "same.txt" {
		t.Errorf("name in a different folder = %q, want it left unchanged", inSub.Name)
	}
}

// filesBody pads content past 512 bytes. The single-request upload handler
// currently pads smaller files with NUL bytes (see
// TestUploadSmallFileIsStoredVerbatim), so tests about other behavior use
// bodies this size to stay independent of that bug.
func filesBody(content string) string {
	return content + strings.Repeat(".", 600)
}

func TestUploadSmallFileIsStoredVerbatim(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)

	const content = "tiny"
	file := mustUpload(t, client, h, "tiny.txt", content, ws)
	if file.FileSize != int64(len(content)) {
		t.Errorf("file size = %d, want %d", file.FileSize, len(content))
	}

	resp, err := client.DownloadFile(h, file.UUID)
	if err != nil {
		t.Fatalf("DownloadFile: %v", err)
	}
	if body := readBody(t, resp); string(body) != content {
		t.Errorf("downloaded %d bytes, want exactly %d (%q)", len(body), len(content), content)
	}
}

func TestFileDownloadRoundTrip(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)

	content := filesBody("round trip content\nwith a second line")
	file := mustUpload(t, client, h, "round trip.txt", content, ws)

	sum := sha256.Sum256([]byte(content))
	if file.Checksum != hex.EncodeToString(sum[:]) {
		t.Errorf("checksum = %q, want sha256 %q", file.Checksum, hex.EncodeToString(sum[:]))
	}
	if file.FileSize != int64(len(content)) {
		t.Errorf("file size = %d, want %d", file.FileSize, len(content))
	}
	if file.Extension != "txt" {
		t.Errorf("extension = %q, want %q", file.Extension, "txt")
	}

	resp, err := client.DownloadFile(h, file.UUID)
	if err != nil {
		t.Fatalf("DownloadFile: %v", err)
	}
	disposition := resp.Header.Get("Content-Disposition")
	if body := readBody(t, resp); string(body) != content {
		t.Errorf("downloaded body = %q, want %q", body, content)
	}
	if !strings.HasPrefix(disposition, "attachment;") || !strings.Contains(disposition, "round trip.txt") {
		t.Errorf("Content-Disposition = %q, want an attachment naming the file", disposition)
	}
}

func TestUploadStripsDirectoryFromFilename(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)

	file := mustUpload(t, client, h, "../../etc/passwd.txt", "x", ws)
	if file.Name != "passwd.txt" {
		t.Errorf("name = %q, want path components stripped to %q", file.Name, "passwd.txt")
	}
}

func TestMoveFile(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)
	dest := mustCreateFolder(t, client, h, "dest", ws)
	file := mustUpload(t, client, h, "moveme.txt", "x", ws)

	if err := client.MoveFile(h, file.UUID, dest); err != nil {
		t.Fatalf("MoveFile: %v", err)
	}
	if findItem(listFilesFolder(t, client, h, ws, sdk.ListOptions{}).Items, "file", "moveme.txt") != nil {
		t.Error("file still listed in the source folder after the move")
	}
	if findItem(listFilesFolder(t, client, h, dest, sdk.ListOptions{}).Items, "file", "moveme.txt") == nil {
		t.Error("file missing from the destination folder after the move")
	}

	err := client.MoveFile(h, file.UUID, "00000000-0000-0000-0000-000000000000")
	wantStatus(t, "MoveFile to a missing folder", err, http.StatusNotFound)

	err = client.MoveFile(h, "00000000-0000-0000-0000-000000000000", dest)
	wantStatus(t, "MoveFile of a missing file", err, http.StatusNotFound)
}

func TestMoveFileIntoAnotherUsersFolderIsRefused(t *testing.T) {
	t.Parallel()
	client, _, bob, _ := sharedUsers(t)
	_, _, ws := filesWorkspace(t)

	file := mustUpload(t, client, bob.h, uniqueName("bob")+".txt", "x", "")
	cleanupFile(t, client, bob.h, file.UUID)

	// Bob can't even see alice's workspace, so the move is refused outright.
	err := client.MoveFile(bob.h, file.UUID, ws)
	wantStatus(t, "MoveFile into a stranger's folder", err, http.StatusNotFound)
}

func TestSearchFiles(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)
	sub := mustCreateFolder(t, client, h, "sub", ws)

	for _, name := range []string{"100%.txt", "100x.txt", "a_b.txt", "axb.txt", "Report.txt"} {
		mustUpload(t, client, h, name, "x", ws)
	}
	mustUpload(t, client, h, "100elsewhere.txt", "x", sub)

	tests := []struct {
		name   string
		folder string
		query  string
		want   []string
	}{
		{name: "prefix match", folder: ws, query: "100", want: []string{"100%.txt", "100x.txt"}},
		{name: "percent is matched literally", folder: ws, query: "100%", want: []string{"100%.txt"}},
		{name: "underscore is matched literally", folder: ws, query: "a_", want: []string{"a_b.txt"}},
		{name: "match is by prefix, not substring", folder: ws, query: "txt", want: nil},
		{name: "search is scoped to the folder", folder: sub, query: "100", want: []string{"100elsewhere.txt"}},
		{name: "no match", folder: ws, query: "zzz", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			files, err := client.SearchFiles(h, tt.folder, tt.query)
			if err != nil {
				t.Fatalf("SearchFiles: %v", err)
			}
			got := make([]string, 0, len(files))
			for _, f := range files {
				got = append(got, f.Name)
			}
			sort.Strings(got)
			if !slices.Equal(got, tt.want) && len(got)+len(tt.want) > 0 {
				t.Errorf("SearchFiles(%q) = %v, want %v", tt.query, got, tt.want)
			}
		})
	}
}

func TestListFolderContentsOrderingFilteringAndPaging(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)

	mustCreateFolder(t, client, h, "b-folder", ws)
	mustCreateFolder(t, client, h, "a-folder", ws)
	mustUpload(t, client, h, "c.txt", strings.Repeat("c", 900), ws)
	mustUpload(t, client, h, "a.txt", strings.Repeat("a", 600), ws)
	mustUpload(t, client, h, "b.txt", strings.Repeat("b", 700), ws)

	all := func(opts sdk.ListOptions) sdk.V1FolderContentsResponse {
		opts.Page, opts.Limit = 1, 200
		return listFilesFolder(t, client, h, ws, opts)
	}

	tests := []struct {
		name string
		opts sdk.ListOptions
		want []string
	}{
		{name: "default is name ascending, folders first", want: []string{"a-folder", "b-folder", "a.txt", "b.txt", "c.txt"}},
		{name: "name descending keeps folders first", opts: sdk.ListOptions{Sort: sdk.SortDesc}, want: []string{"b-folder", "a-folder", "c.txt", "b.txt", "a.txt"}},
		{name: "size ascending", opts: sdk.ListOptions{SortBy: sdk.SortBySize, Sort: sdk.SortAsc}, want: []string{"a.txt", "b.txt", "c.txt"}},
		{name: "size descending", opts: sdk.ListOptions{SortBy: sdk.SortBySize, Sort: sdk.SortDesc, Type: sdk.FolderItemTypeFile}, want: []string{"c.txt", "b.txt", "a.txt"}},
		{name: "folders only", opts: sdk.ListOptions{Type: sdk.FolderItemTypeFolder}, want: []string{"a-folder", "b-folder"}},
		{name: "files only", opts: sdk.ListOptions{Type: sdk.FolderItemTypeFile}, want: []string{"a.txt", "b.txt", "c.txt"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := filesItemNames(all(tt.opts).Items)
			// The size sort leaves folders (all size 0) first; only compare the files.
			if tt.opts.SortBy == sdk.SortBySize && tt.opts.Type == "" {
				got = got[2:]
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("order = %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("total counts both types, or just the filtered type", func(t *testing.T) {
		t.Parallel()
		if got := all(sdk.ListOptions{}).Total; got != 5 {
			t.Errorf("total = %d, want 5", got)
		}
		if got := all(sdk.ListOptions{Type: sdk.FolderItemTypeFolder}).Total; got != 2 {
			t.Errorf("folder total = %d, want 2", got)
		}
		if got := all(sdk.ListOptions{Type: sdk.FolderItemTypeFile}).Total; got != 3 {
			t.Errorf("file total = %d, want 3", got)
		}
	})

	t.Run("pages are contiguous and do not overlap", func(t *testing.T) {
		t.Parallel()
		var got []string
		for page := 1; page <= 3; page++ {
			resp := listFilesFolder(t, client, h, ws, sdk.ListOptions{Page: page, Limit: 2})
			if resp.Page != page || resp.Limit != 2 || resp.Total != 5 {
				t.Errorf("page %d meta = (page %d, limit %d, total %d), want (%d, 2, 5)", page, resp.Page, resp.Limit, resp.Total, page)
			}
			got = append(got, filesItemNames(resp.Items)...)
		}
		want := []string{"a-folder", "b-folder", "a.txt", "b.txt", "c.txt"}
		if !slices.Equal(got, want) {
			t.Errorf("concatenated pages = %v, want %v", got, want)
		}
	})

	t.Run("page past the end is empty", func(t *testing.T) {
		t.Parallel()
		if resp := listFilesFolder(t, client, h, ws, sdk.ListOptions{Page: 9, Limit: 2}); len(resp.Items) != 0 {
			t.Errorf("items = %v, want none", filesItemNames(resp.Items))
		}
	})

	t.Run("owner role on own folder", func(t *testing.T) {
		t.Parallel()
		if got := all(sdk.ListOptions{}).Access; got != "owner" {
			t.Errorf("access = %q, want owner", got)
		}
	})

	t.Run("unknown type filter is rejected", func(t *testing.T) {
		t.Parallel()
		_, err := client.ListFolderContents(h, ws, sdk.ListOptions{Type: "symlink"})
		wantStatus(t, "ListFolderContents type=symlink", err, http.StatusBadRequest)
	})
}

func TestListFolderContentsBreadcrumbs(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)
	outer := mustCreateFolder(t, client, h, "outer", ws)
	inner := mustCreateFolder(t, client, h, "inner", outer)

	crumbs := listFilesFolder(t, client, h, inner, sdk.ListOptions{}).BreadCrumbs
	if len(crumbs) != 4 {
		t.Fatalf("breadcrumbs = %+v, want Drive > workspace > outer > inner", crumbs)
	}
	if crumbs[0].Label != "Drive" || crumbs[0].FolderID != "" {
		t.Errorf("first crumb = %+v, want the Drive root", crumbs[0])
	}
	wantIDs := []string{ws, outer, inner}
	for i, id := range wantIDs {
		if crumbs[i+1].FolderID != id {
			t.Errorf("crumb %d folder = %q, want %q", i+1, crumbs[i+1].FolderID, id)
		}
	}
	if crumbs[2].Label != "outer" || crumbs[3].Label != "inner" {
		t.Errorf("crumb labels = %q, %q, want outer, inner", crumbs[2].Label, crumbs[3].Label)
	}
}

func TestCreateFolderValidation(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)

	err := client.CreateFolder(h, "", ws)
	wantStatus(t, "CreateFolder with an empty name", err, http.StatusBadRequest)

	err = client.CreateFolder(h, "orphan", "00000000-0000-0000-0000-000000000000")
	wantStatus(t, "CreateFolder in a missing parent", err, http.StatusNotFound)
}

func TestStrangerCannotTouchAnotherUsersFiles(t *testing.T) {
	t.Parallel()
	client, alice, bob, _ := sharedUsers(t)
	_, _, ws := filesWorkspace(t)

	file := mustUpload(t, client, alice.h, uniqueName("private")+".txt", "secret", ws)

	resp, err := client.DownloadFile(bob.h, file.UUID)
	if err == nil {
		_ = resp.Body.Close()
	}
	wantStatus(t, "stranger download", err, http.StatusNotFound)

	wantStatus(t, "stranger rename", client.UpdateFileName(bob.h, file.UUID, "mine.txt"), http.StatusNotFound)
	wantStatus(t, "stranger delete", client.DeleteFile(bob.h, file.UUID), http.StatusNotFound)
	wantStatus(t, "stranger purge", client.PurgeFile(bob.h, file.UUID), http.StatusNotFound)
	wantStatus(t, "stranger restore", client.RestoreFile(bob.h, file.UUID), http.StatusNotFound)

	_, err = client.ListFolderContents(bob.h, ws, sdk.ListOptions{})
	wantStatus(t, "stranger list", err, http.StatusNotFound)

	_, err = client.DeleteFolder(bob.h, ws)
	wantStatus(t, "stranger delete folder", err, http.StatusNotFound)
	wantStatus(t, "stranger rename folder", client.UpdateFolderName(bob.h, ws, "mine"), http.StatusNotFound)

	_, err = client.BulkMove(bob.h, sdk.BulkMoveRequest{FileIDs: []string{file.UUID}, Parent: ws})
	wantStatus(t, "stranger bulk move into alice's folder", err, http.StatusNotFound)

	// Alice's file must be untouched by all of the above.
	if findItem(listFilesFolder(t, client, alice.h, ws, sdk.ListOptions{}).Items, "file", file.Name) == nil {
		t.Error("alice's file disappeared after a stranger's attempts")
	}
}

func TestTrashRestorePurgeErrors(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)
	const missing = "00000000-0000-0000-0000-000000000000"

	file := mustUpload(t, client, h, "live.txt", "x", ws)
	folder := mustCreateFolder(t, client, h, "live-folder", ws)

	wantStatus(t, "restore a file that is not trashed", client.RestoreFile(h, file.UUID), http.StatusNotFound)
	wantStatus(t, "purge a file that is not trashed", client.PurgeFile(h, file.UUID), http.StatusNotFound)
	wantStatus(t, "restore a missing file", client.RestoreFile(h, missing), http.StatusNotFound)
	wantStatus(t, "trash a missing file", client.DeleteFile(h, missing), http.StatusNotFound)
	wantStatus(t, "restore a folder that is not trashed", client.RestoreFolder(h, folder), http.StatusNotFound)
	wantStatus(t, "purge a folder that is not trashed", client.PurgeFolder(h, folder), http.StatusNotFound)
	_, err := client.DeleteFolder(h, missing)
	wantStatus(t, "trash a missing folder", err, http.StatusNotFound)

	// Purging a trashed file removes it for good.
	if err := client.DeleteFile(h, file.UUID); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if err := client.PurgeFile(h, file.UUID); err != nil {
		t.Fatalf("PurgeFile: %v", err)
	}
	wantStatus(t, "restore a purged file", client.RestoreFile(h, file.UUID), http.StatusNotFound)
	resp, err := client.DownloadFile(h, file.UUID)
	if err == nil {
		_ = resp.Body.Close()
	}
	wantStatus(t, "download a purged file", err, http.StatusNotFound)

	// Trashed files can't be downloaded or renamed until restored.
	other := mustUpload(t, client, h, "other.txt", "x", ws)
	if err := client.DeleteFile(h, other.UUID); err != nil {
		t.Fatalf("DeleteFile(other): %v", err)
	}
	resp, err = client.DownloadFile(h, other.UUID)
	if err == nil {
		_ = resp.Body.Close()
	}
	wantStatus(t, "download a trashed file", err, http.StatusNotFound)
	wantStatus(t, "rename a trashed file", client.UpdateFileName(h, other.UUID, "x.txt"), http.StatusNotFound)
}

// Not parallel: it asserts on the exact trash totals of the shared user, which
// any other test that trashes something as that user would change mid-test.
// Sequential tests run before any parallel test resumes.
// Not parallel: it compares account-wide trash totals before and after, which
// other tests trashing files as the same shared user would disturb.
func TestTrashingFolderHidesAndRestoresNestedContents(t *testing.T) {
	client, h, ws := filesWorkspace(t)

	parent := mustCreateFolder(t, client, h, "parent", ws)
	child := mustCreateFolder(t, client, h, "child", parent)
	nested := mustUpload(t, client, h, "nested.txt", filesBody("nested"), child)

	before, err := client.ListTrash(h, sdk.ListOptions{Page: 1, Limit: 200})
	if err != nil {
		t.Fatalf("ListTrash: %v", err)
	}

	if _, err := client.DeleteFolder(h, parent); err != nil {
		t.Fatalf("DeleteFolder: %v", err)
	}

	// Only the explicitly trashed folder shows in the trash, not its contents.
	trash, err := client.ListTrash(h, sdk.ListOptions{Page: 1, Limit: 200})
	if err != nil {
		t.Fatalf("ListTrash: %v", err)
	}
	if findItem(trash.Items, "folder", "parent") == nil {
		t.Error("trashed folder missing from the trash")
	}
	if findItem(trash.Items, "folder", "child") != nil || findItem(trash.Items, "file", "nested.txt") != nil {
		t.Error("nested items must not be listed separately in the trash")
	}
	if trash.Total != before.Total+1 {
		t.Errorf("trash total = %d, want %d", trash.Total, before.Total+1)
	}
	if trash.RetentionDays <= 0 {
		t.Errorf("retentionDays = %d, want a positive number", trash.RetentionDays)
	}

	// Nested contents are unreachable while an ancestor is trashed.
	resp, err := client.DownloadFile(h, nested.UUID)
	if err == nil {
		_ = resp.Body.Close()
	}
	wantStatus(t, "download from a trashed folder", err, http.StatusNotFound)
	_, err = client.ListFolderContents(h, child, sdk.ListOptions{})
	wantStatus(t, "list a folder inside a trashed folder", err, http.StatusNotFound)

	restored, err := client.BulkRestore(h, sdk.BulkRestoreRequest{FolderIDs: []string{parent}})
	if err != nil {
		t.Fatalf("BulkRestore: %v", err)
	}
	if restored.Total != before.Total {
		t.Errorf("restore response total = %d, want %d", restored.Total, before.Total)
	}

	resp, err = client.DownloadFile(h, nested.UUID)
	if err != nil {
		t.Fatalf("download after restore: %v", err)
	}
	if body := readBody(t, resp); string(body) != filesBody("nested") {
		t.Errorf("restored file body has %d bytes, want %d", len(body), len(filesBody("nested")))
	}
}

func TestTrashSortingAndPaging(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)

	names := []string{uniqueName("trash-b") + ".txt", uniqueName("trash-a") + ".txt"}
	sort.Strings(names)
	for _, name := range names {
		f := mustUpload(t, client, h, name, strings.Repeat("x", len(name)), ws)
		if err := client.DeleteFile(h, f.UUID); err != nil {
			t.Fatalf("DeleteFile: %v", err)
		}
	}

	orderOf := func(opts sdk.ListOptions) []string {
		opts.Page, opts.Limit = 1, 200
		trash, err := client.ListTrash(h, opts)
		if err != nil {
			t.Fatalf("ListTrash: %v", err)
		}
		var got []string
		for _, item := range trash.Items {
			if item.Name == names[0] || item.Name == names[1] {
				got = append(got, item.Name)
			}
		}
		return got
	}

	if got := orderOf(sdk.ListOptions{SortBy: sdk.SortByName, Sort: sdk.SortAsc}); !slices.Equal(got, names) {
		t.Errorf("name asc = %v, want %v", got, names)
	}
	if got := orderOf(sdk.ListOptions{SortBy: sdk.SortByName, Sort: sdk.SortDesc}); !slices.Equal(got, []string{names[1], names[0]}) {
		t.Errorf("name desc = %v, want %v", got, []string{names[1], names[0]})
	}

	paged, err := client.ListTrash(h, sdk.ListOptions{Page: 1, Limit: 1})
	if err != nil {
		t.Fatalf("ListTrash: %v", err)
	}
	if len(paged.Items) != 1 || paged.Limit != 1 || paged.Total < 2 {
		t.Errorf("paged trash = %d items, limit %d, total %d; want 1 item, limit 1, total >= 2", len(paged.Items), paged.Limit, paged.Total)
	}
}

// TestEmptyTrash is deliberately not parallel: EmptyTrash wipes the whole
// trash of the account and the test asserts it ends up empty, so it must not
// overlap other tests that trash things as the shared user. Sequential tests
// run before any parallel test resumes.
// Not parallel: EmptyTrash and the trash totals are account-wide, so running
// alongside other tests that trash files as the same shared user would race.
func TestEmptyTrash(t *testing.T) {
	client, h, ws := filesWorkspace(t)

	file := mustUpload(t, client, h, "doomed.txt", "x", ws)
	folder := mustCreateFolder(t, client, h, "doomed-folder", ws)
	inside := mustUpload(t, client, h, "inside.txt", "y", folder)

	if _, err := client.BulkDelete(h, sdk.BulkDeleteRequest{FileIDs: []string{file.UUID}, FolderIDs: []string{folder}}); err != nil {
		t.Fatalf("BulkDelete: %v", err)
	}
	if err := client.EmptyTrash(h); err != nil {
		t.Fatalf("EmptyTrash: %v", err)
	}

	trash, err := client.ListTrash(h, sdk.ListOptions{Page: 1, Limit: 200})
	if err != nil {
		t.Fatalf("ListTrash: %v", err)
	}
	if len(trash.Items) != 0 || trash.Total != 0 {
		t.Errorf("trash after EmptyTrash = %d items (total %d), want empty", len(trash.Items), trash.Total)
	}

	// Everything is gone for good, including the nested file.
	for _, id := range []string{file.UUID, inside.UUID} {
		wantStatus(t, "restore after EmptyTrash", client.RestoreFile(h, id), http.StatusNotFound)
	}
	wantStatus(t, "restore folder after EmptyTrash", client.RestoreFolder(h, folder), http.StatusNotFound)
}

func TestBulkValidation(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)
	const missing = "00000000-0000-0000-0000-000000000000"

	_, err := client.BulkDelete(h, sdk.BulkDeleteRequest{})
	wantStatus(t, "empty BulkDelete", err, http.StatusBadRequest)
	_, err = client.BulkRestore(h, sdk.BulkRestoreRequest{})
	wantStatus(t, "empty BulkRestore", err, http.StatusBadRequest)
	_, err = client.BulkMove(h, sdk.BulkMoveRequest{Parent: ws})
	wantStatus(t, "empty BulkMove", err, http.StatusBadRequest)

	file := mustUpload(t, client, h, "f.txt", "x", ws)
	_, err = client.BulkMove(h, sdk.BulkMoveRequest{FileIDs: []string{file.UUID}, Parent: missing})
	wantStatus(t, "BulkMove to a missing destination", err, http.StatusNotFound)
}

func TestBulkMoveFolderIntoDescendantIsRejected(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)

	outer := mustCreateFolder(t, client, h, "outer", ws)
	inner := mustCreateFolder(t, client, h, "inner", outer)

	if _, err := client.BulkMove(h, sdk.BulkMoveRequest{FolderIDs: []string{outer}, Parent: inner}); err == nil {
		t.Fatal("expected moving a folder into its own descendant to fail")
	}

	// The tree must be unchanged after the refusal.
	if findItem(listFilesFolder(t, client, h, ws, sdk.ListOptions{}).Items, "folder", "outer") == nil {
		t.Error("outer folder is no longer in the workspace after the rejected move")
	}
	if findItem(listFilesFolder(t, client, h, outer, sdk.ListOptions{}).Items, "folder", "inner") == nil {
		t.Error("inner folder is no longer inside outer after the rejected move")
	}
}

func TestBulkMoveToRoot(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)
	sub := mustCreateFolder(t, client, h, "sub", ws)
	name := uniqueName("to-root") + ".txt"
	file := mustUpload(t, client, h, name, "x", sub)
	cleanupFile(t, client, h, file.UUID)

	if _, err := client.BulkMove(h, sdk.BulkMoveRequest{FileIDs: []string{file.UUID}, Parent: ""}); err != nil {
		t.Fatalf("BulkMove to root: %v", err)
	}
	if findItem(listRoot(t, client, h), "file", name) == nil {
		t.Error("file not found in the root after moving it there")
	}
}

// readZipEntries returns the name -> content of every entry in a zip response.
func readZipEntries(t *testing.T, resp *http.Response) map[string]string {
	t.Helper()

	body := readBody(t, resp)
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	out := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		data, err := io.ReadAll(rc)
		if closeErr := rc.Close(); closeErr != nil {
			t.Fatalf("close %s: %v", f.Name, closeErr)
		}
		if err != nil {
			t.Fatalf("read %s: %v", f.Name, err)
		}
		out[f.Name] = string(data)
	}
	return out
}

func TestDownloadFilesZipSeveralFiles(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)
	one := mustUpload(t, client, h, "one.txt", filesBody("first"), ws)
	two := mustUpload(t, client, h, "two.txt", filesBody("second"), ws)

	resp, err := client.DownloadFilesZip(h, sdk.DownloadFilesZipRequest{FileIDs: []string{one.UUID, two.UUID}})
	if err != nil {
		t.Fatalf("DownloadFilesZip: %v", err)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/zip" {
		t.Errorf("Content-Type = %q, want application/zip", ct)
	}
	got := readZipEntries(t, resp)
	if len(got) != 2 || got["one.txt"] != filesBody("first") || got["two.txt"] != filesBody("second") {
		t.Errorf("zip entries = %v, want one.txt and two.txt with their contents", got)
	}
}

func TestDownloadFilesZipFolderKeepsStructure(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)
	top := mustCreateFolder(t, client, h, "archive", ws)
	deep := mustCreateFolder(t, client, h, "deep", top)
	mustUpload(t, client, h, "top.txt", filesBody("t"), top)
	mustUpload(t, client, h, "bottom.txt", filesBody("b"), deep)

	resp, err := client.DownloadFilesZip(h, sdk.DownloadFilesZipRequest{FolderIDs: []string{top}})
	if err != nil {
		t.Fatalf("DownloadFilesZip: %v", err)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "archive.zip") {
		t.Errorf("Content-Disposition = %q, want it to name archive.zip", cd)
	}
	got := readZipEntries(t, resp)

	contents := map[string]string{}
	for name, data := range got {
		contents[name[strings.LastIndex(name, "/")+1:]] = data
	}
	if len(got) != 2 || contents["top.txt"] != filesBody("t") || contents["bottom.txt"] != filesBody("b") {
		t.Fatalf("zip entries = %v, want top.txt and bottom.txt", got)
	}
	for name := range got {
		if strings.HasSuffix(name, "bottom.txt") && !strings.Contains(name, "deep/") {
			t.Errorf("entry %q lost its deep/ directory", name)
		}
	}
}

func TestDownloadFilesZipRejectsInvalidSelections(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)
	file := mustUpload(t, client, h, "one.txt", filesBody("first"), ws)
	folder := mustCreateFolder(t, client, h, "zip-invalid", ws)

	tests := []struct {
		name   string
		req    sdk.DownloadFilesZipRequest
		status int
	}{
		{name: "nothing selected", req: sdk.DownloadFilesZipRequest{}, status: http.StatusBadRequest},
		{name: "a folder and a file", req: sdk.DownloadFilesZipRequest{FileIDs: []string{file.UUID}, FolderIDs: []string{folder}}, status: http.StatusBadRequest},
		{name: "two folders", req: sdk.DownloadFilesZipRequest{FolderIDs: []string{folder, ws}}, status: http.StatusBadRequest},
		{name: "a missing file", req: sdk.DownloadFilesZipRequest{FileIDs: []string{"00000000-0000-0000-0000-000000000000"}}, status: http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := client.DownloadFilesZip(h, tt.req)
			wantStatus(t, "DownloadFilesZip", err, tt.status)
		})
	}
}

func TestDownloadFilesZipStrangerIsRefused(t *testing.T) {
	t.Parallel()
	client, h, ws := filesWorkspace(t)
	file := mustUpload(t, client, h, "one.txt", filesBody("first"), ws)
	_, _, bob, _ := sharedUsers(t)

	_, err := client.DownloadFilesZip(bob.h, sdk.DownloadFilesZipRequest{FileIDs: []string{file.UUID}})
	wantStatus(t, "stranger zip of a file", err, http.StatusNotFound)
	_, err = client.DownloadFilesZip(bob.h, sdk.DownloadFilesZipRequest{FolderIDs: []string{ws}})
	wantStatus(t, "stranger zip of a folder", err, http.StatusNotFound)
}

func TestDashboardReportsLimits(t *testing.T) {
	t.Parallel()
	client, h := authedClient(t)

	dashboard, err := client.DashboardInfo(h)
	if err != nil {
		t.Fatalf("DashboardInfo: %v", err)
	}
	if dashboard.UploadChunkSize <= 0 {
		t.Errorf("UploadChunkSize = %d, want a positive number", dashboard.UploadChunkSize)
	}
	if dashboard.MaxFileSize <= 0 {
		t.Errorf("MaxFileSize = %d, want a positive number", dashboard.MaxFileSize)
	}
}

// Every user has their own root, so a name only collides with the uploader's
// own root files. Counting other users' would rename uploads for no reason
// and tell the uploader which names other people have.
func TestRootNamesDoNotCollideAcrossUsers(t *testing.T) {
	t.Parallel()
	client, aliceH, _ := authedUser(t)
	_, bobH, _ := authedUser(t)
	name := uniqueName("root-dup") + ".txt"

	alices := mustUpload(t, client, aliceH, name, "alice", "")
	t.Cleanup(func() { cleanupFile(t, client, aliceH, alices.UUID) })
	bobs := mustUpload(t, client, bobH, name, "bob", "")
	t.Cleanup(func() { cleanupFile(t, client, bobH, bobs.UUID) })

	if alices.Name != name || bobs.Name != name {
		t.Errorf("root names = %q (alice) and %q (bob), want both %q", alices.Name, bobs.Name, name)
	}
}
