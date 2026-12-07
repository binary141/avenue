package apitests

import (
	"net/http"
	"testing"
	"time"

	"avenue/backend/sdk"
)

// passwordHeader is the header set an anonymous caller sends with a link password.
func passwordHeader(password string) http.Header {
	h := http.Header{}
	h.Set(sdk.ShareLinkHeaderPassword, password)
	return h
}

func findShare(t *testing.T, links []sdk.ShareLink, token string) sdk.ShareLink {
	t.Helper()
	for _, l := range links {
		if l.Token == token {
			return l
		}
	}
	t.Fatalf("link %s not in listing %+v", token, links)
	return sdk.ShareLink{}
}

func TestFileLinkPassword(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	const (
		content  = "password protected content"
		password = "open-sesame"
	)
	file := mustUploadChunked(t, client, alice, uniqueName("pw")+".txt", content, "")

	link, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{Password: password})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink with password: %v", err)
	}

	// Without the password the link reveals nothing, not even the file name.
	_, err = client.GetShareLinkMeta(anon, link.Token)
	wantStatus(t, "meta without password", err, http.StatusForbidden)
	_, err = client.GetShareLinkMeta(passwordHeader("not-the-password"), link.Token)
	wantStatus(t, "meta with wrong password", err, http.StatusForbidden)
	_, err = client.DownloadSharedFile(anon, link.Token)
	wantStatus(t, "download without password", err, http.StatusForbidden)

	meta, err := client.GetShareLinkMeta(passwordHeader(password), link.Token)
	if err != nil {
		t.Fatalf("meta with password: %v", err)
	}
	if meta.FileName != file.Name {
		t.Errorf("meta file name = %q, want %q", meta.FileName, file.Name)
	}

	// The count goes up once per download that starts, and the owner sees it.
	for i := 1; i <= 2; i++ {
		resp, err := client.DownloadSharedFile(passwordHeader(password), link.Token)
		if err != nil {
			t.Fatalf("download %d with password: %v", i, err)
		}
		if got := string(readBody(t, resp)); got != content {
			t.Errorf("download %d body = %q, want %q", i, got, content)
		}

		links, err := client.ListFileShares(alice, file.UUID)
		if err != nil {
			t.Fatalf("ListFileShares: %v", err)
		}
		got := findShare(t, links, link.Token)
		if !got.HasPassword {
			t.Errorf("HasPassword = false, want true")
		}
		if got.DownloadCount != int64(i) {
			t.Errorf("DownloadCount after %d downloads = %d, want %d", i, got.DownloadCount, i)
		}
	}

	// Failed downloads aren't counted.
	_, err = client.DownloadSharedFile(anon, link.Token)
	wantStatus(t, "download without password after successes", err, http.StatusForbidden)
	links, err := client.ListFileShares(alice, file.UUID)
	if err != nil {
		t.Fatalf("ListFileShares: %v", err)
	}
	if got := findShare(t, links, link.Token); got.DownloadCount != 2 {
		t.Errorf("DownloadCount after a refused download = %d, want 2", got.DownloadCount)
	}
}

func TestFileLinkWithoutPasswordCountsDownloads(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	const content = "open link content"
	file := mustUploadChunked(t, client, alice, uniqueName("open")+".txt", content, "")

	link, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}

	links, err := client.ListFileShares(alice, file.UUID)
	if err != nil {
		t.Fatalf("ListFileShares: %v", err)
	}
	if got := findShare(t, links, link.Token); got.HasPassword || got.DownloadCount != 0 {
		t.Errorf("new open link: HasPassword = %t, DownloadCount = %d; want false, 0", got.HasPassword, got.DownloadCount)
	}

	resp, err := client.DownloadSharedFile(anon, link.Token)
	if err != nil {
		t.Fatalf("anonymous download: %v", err)
	}
	_ = readBody(t, resp)

	links, err = client.ListFileShares(alice, file.UUID)
	if err != nil {
		t.Fatalf("ListFileShares: %v", err)
	}
	if got := findShare(t, links, link.Token); got.HasPassword || got.DownloadCount != 1 {
		t.Errorf("open link after one download: HasPassword = %t, DownloadCount = %d; want false, 1", got.HasPassword, got.DownloadCount)
	}
}

func TestFileLinkPasswordRateLimit(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	const password = "open-sesame"
	file := mustUploadChunked(t, client, alice, uniqueName("pwlimit")+".txt", "limited", "")

	link, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{Password: password})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink with password: %v", err)
	}

	// The server allows 10 attempts per link per window (sharePasswordMaxAttempts).
	// Once they're used up, the right password is refused too.
	const maxAttempts = 10
	for range maxAttempts {
		_, err := client.GetShareLinkMeta(passwordHeader("wrong-guess"), link.Token)
		wantStatus(t, "wrong guess", err, http.StatusForbidden)
	}
	_, err = client.GetShareLinkMeta(passwordHeader(password), link.Token)
	wantStatus(t, "correct password after the limit", err, http.StatusTooManyRequests)
}

func TestFolderLinkRejectsPassword(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	folderID := mustCreateFolder(t, client, alice, uniqueName("pwfolder"), "")
	_, err := client.CreateFolderShareLink(alice, folderID, sdk.CreateShareLinkRequest{Password: "open-sesame"})
	skipIfSharingDisabled(t, "folder sharing", err)
	wantStatus(t, "folder link with password", err, http.StatusBadRequest)
}

func TestFileLinkPasswordLengthValidated(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	file := mustUploadChunked(t, client, alice, uniqueName("pwshort")+".txt", "short", "")

	_, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{Password: "abc"})
	skipIfSharingDisabled(t, "file sharing", err)
	wantStatus(t, "password shorter than the minimum", err, http.StatusBadRequest)
}

func TestFileLinkEditExpiryAndPassword(t *testing.T) {
	t.Parallel()
	client, a, b, _ := sharedUsers(t)
	alice, bob := a.h, b.h

	const (
		content   = "editable link content"
		password  = "first-pass"
		password2 = "second-pass"
	)
	file := mustUploadChunked(t, client, alice, uniqueName("edit")+".txt", content, "")

	link, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}

	// Adding a password and an expiry: the link now refuses anonymous callers.
	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	err = client.UpdateShareLink(alice, link.Token, sdk.UpdateShareLinkRequest{ExpiresAt: &expires, Password: password})
	if err != nil {
		t.Fatalf("UpdateShareLink add password: %v", err)
	}
	_, err = client.GetShareLinkMeta(anon, link.Token)
	wantStatus(t, "meta after adding password", err, http.StatusForbidden)
	if _, err := client.GetShareLinkMeta(passwordHeader(password), link.Token); err != nil {
		t.Fatalf("meta with new password: %v", err)
	}

	// Omitting the password keeps it, and the expiry is applied as sent.
	err = client.UpdateShareLink(alice, link.Token, sdk.UpdateShareLinkRequest{ExpiresAt: &expires})
	if err != nil {
		t.Fatalf("UpdateShareLink keep password: %v", err)
	}
	links, err := client.ListFileShares(alice, file.UUID)
	if err != nil {
		t.Fatalf("ListFileShares: %v", err)
	}
	got := findShare(t, links, link.Token)
	if !got.HasPassword {
		t.Errorf("HasPassword = false after update without password, want true")
	}
	if got.ExpiresAt == nil || !got.ExpiresAt.Equal(expires) {
		t.Errorf("ExpiresAt = %v, want %v", got.ExpiresAt, expires)
	}

	// Replacing the password: the old one stops working.
	err = client.UpdateShareLink(alice, link.Token, sdk.UpdateShareLinkRequest{Password: password2})
	if err != nil {
		t.Fatalf("UpdateShareLink replace password: %v", err)
	}
	_, err = client.GetShareLinkMeta(passwordHeader(password), link.Token)
	wantStatus(t, "old password after replace", err, http.StatusForbidden)
	if _, err := client.GetShareLinkMeta(passwordHeader(password2), link.Token); err != nil {
		t.Fatalf("meta with replaced password: %v", err)
	}

	// Removing the password and clearing the expiry (omitted means never).
	err = client.UpdateShareLink(alice, link.Token, sdk.UpdateShareLinkRequest{ClearPassword: true})
	if err != nil {
		t.Fatalf("UpdateShareLink clear password: %v", err)
	}
	if _, err := client.GetShareLinkMeta(anon, link.Token); err != nil {
		t.Fatalf("meta after clearing password: %v", err)
	}
	links, err = client.ListFileShares(alice, file.UUID)
	if err != nil {
		t.Fatalf("ListFileShares: %v", err)
	}
	got = findShare(t, links, link.Token)
	if got.HasPassword {
		t.Errorf("HasPassword = true after clear, want false")
	}
	if got.ExpiresAt != nil {
		t.Errorf("ExpiresAt = %v after omitting it, want nil", got.ExpiresAt)
	}

	// Invalid edits are rejected and change nothing.
	err = client.UpdateShareLink(alice, link.Token, sdk.UpdateShareLinkRequest{Password: password, ClearPassword: true})
	wantStatus(t, "password and clear together", err, http.StatusBadRequest)
	past := time.Now().Add(-time.Hour)
	err = client.UpdateShareLink(alice, link.Token, sdk.UpdateShareLinkRequest{ExpiresAt: &past})
	wantStatus(t, "expiry in the past", err, http.StatusBadRequest)

	// Only the creator may edit the link.
	err = client.UpdateShareLink(bob, link.Token, sdk.UpdateShareLinkRequest{ClearPassword: true})
	wantStatus(t, "edit by another user", err, http.StatusNotFound)
}
