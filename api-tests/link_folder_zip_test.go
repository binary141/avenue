package apitests

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

// zipEntries reads a zip archive into a map from entry name to contents.
func zipEntries(t *testing.T, body []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("response is not a valid zip: %v", err)
	}
	entries := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read zip entry %s: %v", f.Name, err)
		}
		entries[f.Name] = string(data)
	}
	return entries
}

// findEntry returns the single entry whose name ends with suffix, failing the
// test if there isn't exactly one.
func findEntry(t *testing.T, entries map[string]string, suffix string) (string, string) {
	t.Helper()
	var name, content string
	matches := 0
	for n, c := range entries {
		if strings.HasSuffix(n, suffix) {
			name, content = n, c
			matches++
		}
	}
	if matches != 1 {
		t.Fatalf("entries %v: want exactly one ending in %q, got %d", entries, suffix, matches)
	}
	return name, content
}

func TestFolderLinkZipDownload(t *testing.T) {
	t.Parallel()
	f := newFolderLinkFixture(t)

	link, err := f.client.CreateFolderShareLink(f.alice, f.folderID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("CreateFolderShareLink: %v", err)
	}

	// The whole shared folder, including the nested subfolder, keeping its layout.
	resp, err := f.client.DownloadSharedFolderZip(anon, link.Token, "")
	if err != nil {
		t.Fatalf("anonymous zip: %v", err)
	}
	entries := zipEntries(t, readBody(t, resp))
	if len(entries) != 2 {
		t.Fatalf("root zip entries = %v, want the top-level and nested file only", entries)
	}
	if name, content := findEntry(t, entries, "/"+f.rootFile.Name); strings.Count(name, "/") != 1 || content != f.rootContent {
		t.Errorf("top-level entry %q = %q, want one directory level and %q", name, content, f.rootContent)
	}
	if name, content := findEntry(t, entries, "/"+f.subFile.Name); strings.Count(name, "/") != 2 || content != f.subContent {
		t.Errorf("nested entry %q = %q, want two directory levels and %q", name, content, f.subContent)
	}

	// A subfolder inside the tree can be downloaded on its own.
	resp, err = f.client.DownloadSharedFolderZip(anon, link.Token, f.subID)
	if err != nil {
		t.Fatalf("subfolder zip: %v", err)
	}
	sub := zipEntries(t, readBody(t, resp))
	if len(sub) != 1 {
		t.Fatalf("subfolder zip entries = %v, want just the nested file", sub)
	}
	if _, content := findEntry(t, sub, "/"+f.subFile.Name); content != f.subContent {
		t.Errorf("subfolder file = %q, want %q", content, f.subContent)
	}

	// Folders outside the shared tree are invisible, however they are addressed.
	_, err = f.client.DownloadSharedFolderZip(anon, link.Token, f.outsideFolderID)
	wantStatus(t, "zip of folder outside tree", err, http.StatusNotFound)
	_, err = f.client.DownloadSharedFolderZip(anon, link.Token, "00000000-0000-0000-0000-000000000000")
	wantStatus(t, "zip of unknown folder", err, http.StatusNotFound)

	// A trashed file no longer appears in the archive.
	if err := f.client.DeleteFile(f.alice, f.rootFile.UUID); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	resp, err = f.client.DownloadSharedFolderZip(anon, link.Token, "")
	if err != nil {
		t.Fatalf("zip after trashing a file: %v", err)
	}
	after := zipEntries(t, readBody(t, resp))
	for name := range after {
		if strings.HasSuffix(name, "/"+f.rootFile.Name) {
			t.Errorf("trashed file %q still in zip", name)
		}
	}
}

func TestFolderLinkZipRequiresLoginWhenRequired(t *testing.T) {
	t.Parallel()
	f := newFolderLinkFixture(t)

	link, err := f.client.CreateFolderShareLink(f.alice, f.folderID, sdk.CreateShareLinkRequest{RequireLogin: true})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("CreateFolderShareLink: %v", err)
	}

	_, err = f.client.DownloadSharedFolderZip(anon, link.Token, "")
	wantStatus(t, "anonymous zip of login-only link", err, http.StatusUnauthorized)

	resp, err := f.client.DownloadSharedFolderZip(f.bob, link.Token, "")
	if err != nil {
		t.Fatalf("logged-in zip of login-only link: %v", err)
	}
	if got := zipEntries(t, readBody(t, resp)); len(got) != 2 {
		t.Errorf("logged-in zip entries = %v, want 2", got)
	}

	_, err = f.client.DownloadSharedFolderZip(anon, "no-such-token", "")
	wantStatus(t, "zip with unknown token", err, http.StatusNotFound)
}
