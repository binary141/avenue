package apitests

import (
	"net/http"
	"sync"
	"testing"

	"github.com/binary141/avenue/sdk"
)

func TestFileLinkMaxDownloads(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	const content = "capped content"
	file := mustUploadChunked(t, client, alice, uniqueName("cap")+".txt", content, "")

	link, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{MaxDownloads: 2})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink with max downloads: %v", err)
	}

	for i := 1; i <= 2; i++ {
		resp, err := client.DownloadSharedFile(anon, link.Token)
		if err != nil {
			t.Fatalf("download %d within the limit: %v", i, err)
		}
		_ = readBody(t, resp)
	}

	// Once the limit is reached the link behaves as gone for everyone.
	_, err = client.DownloadSharedFile(anon, link.Token)
	wantStatus(t, "download past the limit", err, http.StatusNotFound)
	_, err = client.GetShareLinkMeta(anon, link.Token)
	wantStatus(t, "meta past the limit", err, http.StatusNotFound)

	// The owner still sees the exhausted link with its count and limit.
	links, err := client.ListFileShares(alice, file.UUID)
	if err != nil {
		t.Fatalf("ListFileShares: %v", err)
	}
	got := findShare(t, links, link.Token)
	if got.DownloadCount != 2 || got.MaxDownloads != 2 {
		t.Errorf("DownloadCount = %d, MaxDownloads = %d; want 2, 2", got.DownloadCount, got.MaxDownloads)
	}

	// Raising the limit back to unlimited (omitting it) makes the link usable again.
	if err := client.UpdateShareLink(alice, link.Token, sdk.UpdateShareLinkRequest{}); err != nil {
		t.Fatalf("UpdateShareLink to unlimited: %v", err)
	}
	resp, err := client.DownloadSharedFile(anon, link.Token)
	if err != nil {
		t.Fatalf("download after lifting the limit: %v", err)
	}
	_ = readBody(t, resp)
}

func TestFileLinkOneTimeWithPassword(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	const password = "one-shot-pass"
	file := mustUploadChunked(t, client, alice, uniqueName("once")+".txt", "single use", "")

	link, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{MaxDownloads: 1, Password: password})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}

	// Refused attempts (no password, wrong password) don't use up the download.
	_, err = client.DownloadSharedFile(anon, link.Token)
	wantStatus(t, "download without password", err, http.StatusForbidden)
	_, err = client.DownloadSharedFile(passwordHeader("wrong-guess"), link.Token)
	wantStatus(t, "download with wrong password", err, http.StatusForbidden)

	resp, err := client.DownloadSharedFile(passwordHeader(password), link.Token)
	if err != nil {
		t.Fatalf("first download with password: %v", err)
	}
	_ = readBody(t, resp)

	_, err = client.DownloadSharedFile(passwordHeader(password), link.Token)
	wantStatus(t, "second download of a one-time link", err, http.StatusNotFound)
}

func TestFileLinkMaxDownloadsHoldsUnderConcurrency(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	const (
		limit    = 3
		attempts = 12
	)
	file := mustUploadChunked(t, client, alice, uniqueName("race")+".txt", "raced", "")
	link, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{MaxDownloads: limit})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}

	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded int
	)
	for range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := client.DownloadSharedFile(anon, link.Token)
			if err != nil {
				return
			}
			defer func() { _ = resp.Body.Close() }()
			mu.Lock()
			succeeded++
			mu.Unlock()
		}()
	}
	wg.Wait()

	if succeeded != limit {
		t.Errorf("%d downloads succeeded with a limit of %d; want exactly the limit", succeeded, limit)
	}

	links, err := client.ListFileShares(alice, file.UUID)
	if err != nil {
		t.Fatalf("ListFileShares: %v", err)
	}
	if got := findShare(t, links, link.Token); got.DownloadCount != limit {
		t.Errorf("DownloadCount = %d, want %d", got.DownloadCount, limit)
	}
}

func TestFileLinkMaxDownloadsValidated(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	file := mustUploadChunked(t, client, alice, uniqueName("capneg")+".txt", "neg", "")
	_, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{MaxDownloads: -1})
	skipIfSharingDisabled(t, "file sharing", err)
	wantStatus(t, "negative max downloads", err, http.StatusBadRequest)
}
