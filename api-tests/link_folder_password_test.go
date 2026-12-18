package apitests

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/binary141/avenue/sdk"
)

func TestFolderLinkPassword(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	const (
		password    = "open-sesame"
		fileContent = "folder password content"
	)
	folderID := mustCreateFolder(t, client, alice, uniqueName("pwfolder"), "")
	sub := mustCreateFolder(t, client, alice, uniqueName("pwsub"), folderID)
	file := mustUploadChunked(t, client, alice, uniqueName("pwinside")+".txt", fileContent, folderID)

	// AllowUpload is set so a refused upload can only be the password gate.
	link, err := client.CreateFolderShareLink(alice, folderID, sdk.CreateShareLinkRequest{Password: password, AllowUpload: true})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("CreateFolderShareLink with password: %v", err)
	}

	// Every public folder route refuses callers without the password.
	_, err = client.GetSharedFolderContents(anon, link.Token)
	wantStatus(t, "contents without password", err, http.StatusForbidden)
	_, err = client.GetSharedFolderContents(passwordHeader("not-the-password"), link.Token)
	wantStatus(t, "contents with wrong password", err, http.StatusForbidden)
	_, err = client.BrowseSharedSubFolder(anon, link.Token, sub)
	wantStatus(t, "browse without password", err, http.StatusForbidden)
	_, err = client.DownloadSharedFolderFile(anon, link.Token, file.UUID)
	wantStatus(t, "file download without password", err, http.StatusForbidden)
	_, err = client.DownloadSharedFolderZip(anon, link.Token, "")
	wantStatus(t, "zip without password", err, http.StatusForbidden)
	err = client.UploadToSharedFolder(anon, link.Token, "refused.txt", strings.NewReader("x"), "")
	wantStatus(t, "upload without password", err, http.StatusForbidden)

	// With the password the same routes work.
	contents, err := client.GetSharedFolderContents(passwordHeader(password), link.Token)
	if err != nil {
		t.Fatalf("contents with password: %v", err)
	}
	if !containsFileUUID(contents.Files, file.UUID) {
		t.Errorf("shared folder contents = %+v, want file %s", contents.Files, file.UUID)
	}
	resp, err := client.DownloadSharedFolderFile(passwordHeader(password), link.Token, file.UUID)
	if err != nil {
		t.Fatalf("file download with password: %v", err)
	}
	if got := string(readBody(t, resp)); got != fileContent {
		t.Errorf("file body = %q, want %q", got, fileContent)
	}
	if err := client.UploadToSharedFolder(passwordHeader(password), link.Token, "allowed.txt", strings.NewReader("x"), ""); err != nil {
		t.Errorf("upload with password: %v", err)
	}

	links, err := client.ListFolderShares(alice, folderID)
	if err != nil {
		t.Fatalf("ListFolderShares: %v", err)
	}
	if got := findFolderShare(t, links, link.Token); !got.HasPassword {
		t.Errorf("HasPassword = false, want true")
	}
}

func TestFolderLinkWithoutPasswordIsOpen(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	folderID := mustCreateFolder(t, client, alice, uniqueName("openfolder"), "")
	link, err := client.CreateFolderShareLink(alice, folderID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("CreateFolderShareLink: %v", err)
	}

	if _, err := client.GetSharedFolderContents(anon, link.Token); err != nil {
		t.Fatalf("anonymous contents of an open link: %v", err)
	}
	links, err := client.ListFolderShares(alice, folderID)
	if err != nil {
		t.Fatalf("ListFolderShares: %v", err)
	}
	if got := findFolderShare(t, links, link.Token); got.HasPassword {
		t.Errorf("HasPassword = true on an open link, want false")
	}
}

func TestFolderLinkPasswordLengthValidated(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	folderID := mustCreateFolder(t, client, alice, uniqueName("pwfoldershort"), "")
	_, err := client.CreateFolderShareLink(alice, folderID, sdk.CreateShareLinkRequest{Password: "abc"})
	skipIfSharingDisabled(t, "folder sharing", err)
	wantStatus(t, "password shorter than the minimum", err, http.StatusBadRequest)
}

func TestFolderLinkEditExpiryAndPassword(t *testing.T) {
	t.Parallel()
	client, a, b, _ := sharedUsers(t)
	alice, bob := a.h, b.h

	const (
		password  = "first-pass"
		password2 = "second-pass"
	)
	folderID := mustCreateFolder(t, client, alice, uniqueName("editfolder"), "")

	link, err := client.CreateFolderShareLink(alice, folderID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("CreateFolderShareLink: %v", err)
	}

	// Adding a password and an expiry: the link now refuses anonymous callers.
	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	err = client.UpdateShareFolderLink(alice, link.Token, sdk.UpdateShareFolderLinkRequest{ExpiresAt: &expires, Password: password})
	if err != nil {
		t.Fatalf("UpdateShareFolderLink add password: %v", err)
	}
	_, err = client.GetSharedFolderContents(anon, link.Token)
	wantStatus(t, "contents after adding password", err, http.StatusForbidden)
	if _, err := client.GetSharedFolderContents(passwordHeader(password), link.Token); err != nil {
		t.Fatalf("contents with new password: %v", err)
	}

	// Omitting the password keeps it, and the expiry is applied as sent.
	err = client.UpdateShareFolderLink(alice, link.Token, sdk.UpdateShareFolderLinkRequest{ExpiresAt: &expires})
	if err != nil {
		t.Fatalf("UpdateShareFolderLink keep password: %v", err)
	}
	links, err := client.ListFolderShares(alice, folderID)
	if err != nil {
		t.Fatalf("ListFolderShares: %v", err)
	}
	got := findFolderShare(t, links, link.Token)
	if !got.HasPassword {
		t.Errorf("HasPassword = false after update without password, want true")
	}
	if got.ExpiresAt == nil || !got.ExpiresAt.Equal(expires) {
		t.Errorf("ExpiresAt = %v, want %v", got.ExpiresAt, expires)
	}

	// Replacing the password: the old one stops working.
	err = client.UpdateShareFolderLink(alice, link.Token, sdk.UpdateShareFolderLinkRequest{Password: password2})
	if err != nil {
		t.Fatalf("UpdateShareFolderLink replace password: %v", err)
	}
	_, err = client.GetSharedFolderContents(passwordHeader(password), link.Token)
	wantStatus(t, "old password after replace", err, http.StatusForbidden)
	if _, err := client.GetSharedFolderContents(passwordHeader(password2), link.Token); err != nil {
		t.Fatalf("contents with replaced password: %v", err)
	}

	// Removing the password and clearing the expiry (omitted means never).
	err = client.UpdateShareFolderLink(alice, link.Token, sdk.UpdateShareFolderLinkRequest{ClearPassword: true})
	if err != nil {
		t.Fatalf("UpdateShareFolderLink clear password: %v", err)
	}
	if _, err := client.GetSharedFolderContents(anon, link.Token); err != nil {
		t.Fatalf("contents after clearing password: %v", err)
	}
	links, err = client.ListFolderShares(alice, folderID)
	if err != nil {
		t.Fatalf("ListFolderShares: %v", err)
	}
	got = findFolderShare(t, links, link.Token)
	if got.HasPassword {
		t.Errorf("HasPassword = true after clear, want false")
	}
	if got.ExpiresAt != nil {
		t.Errorf("ExpiresAt = %v after omitting it, want nil", got.ExpiresAt)
	}

	// Invalid edits are rejected and change nothing.
	err = client.UpdateShareFolderLink(alice, link.Token, sdk.UpdateShareFolderLinkRequest{Password: password, ClearPassword: true})
	wantStatus(t, "password and clear together", err, http.StatusBadRequest)
	past := time.Now().Add(-time.Hour)
	err = client.UpdateShareFolderLink(alice, link.Token, sdk.UpdateShareFolderLinkRequest{ExpiresAt: &past})
	wantStatus(t, "expiry in the past", err, http.StatusBadRequest)

	// Only the creator may edit the link.
	err = client.UpdateShareFolderLink(bob, link.Token, sdk.UpdateShareFolderLinkRequest{ClearPassword: true})
	wantStatus(t, "edit by another user", err, http.StatusNotFound)
}

func findFolderShare(t *testing.T, links []sdk.ShareFolderLink, token string) sdk.ShareFolderLink {
	t.Helper()
	for _, l := range links {
		if l.Token == token {
			return l
		}
	}
	t.Fatalf("folder link %s not in listing %+v", token, links)
	return sdk.ShareFolderLink{}
}

func containsFileUUID(files []sdk.File, uuid string) bool {
	for _, f := range files {
		if f.UUID == uuid {
			return true
		}
	}
	return false
}
