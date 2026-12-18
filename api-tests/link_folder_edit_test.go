package apitests

import (
	"net/http"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

func TestFolderLinkEditAccessSettings(t *testing.T) {
	t.Parallel()
	client, a, b, _ := sharedUsers(t)
	alice, bob := a.h, b.h

	const (
		capBytes   = 10
		overBytes  = "more than ten bytes of upload"
		smallBytes = "tiny"
	)
	folderID := mustCreateFolder(t, client, alice, uniqueName("accessfolder"), "")

	// A new link allows neither uploads nor a size cap, and is open to anyone.
	link, err := client.CreateFolderShareLink(alice, folderID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("CreateFolderShareLink: %v", err)
	}
	err = client.UploadToSharedFolder(anon, link.Token, "refused.txt", strings.NewReader(smallBytes), "")
	wantStatus(t, "upload before uploads are allowed", err, http.StatusForbidden)

	// Turning uploads on takes effect for anonymous callers.
	allow := true
	capped := int64(capBytes)
	if err := client.UpdateShareFolderLink(alice, link.Token, sdk.UpdateShareFolderLinkRequest{AllowUpload: &allow, MaxFileSize: &capped}); err != nil {
		t.Fatalf("UpdateShareFolderLink allow upload: %v", err)
	}
	if err := client.UploadToSharedFolder(anon, link.Token, "small.txt", strings.NewReader(smallBytes), ""); err != nil {
		t.Fatalf("upload within the cap: %v", err)
	}
	err = client.UploadToSharedFolder(anon, link.Token, "big.txt", strings.NewReader(overBytes), "")
	wantStatus(t, "upload over the new cap", err, http.StatusRequestEntityTooLarge)

	// Omitted fields keep their current values, including when the password changes.
	if err := client.UpdateShareFolderLink(alice, link.Token, sdk.UpdateShareFolderLinkRequest{Password: "keep-settings"}); err != nil {
		t.Fatalf("UpdateShareFolderLink password only: %v", err)
	}
	links, err := client.ListFolderShares(alice, folderID)
	if err != nil {
		t.Fatalf("ListFolderShares: %v", err)
	}
	got := findFolderShare(t, links, link.Token)
	if !got.AllowUpload || got.MaxFileSize != capped || got.RequireLogin {
		t.Errorf("after a password-only edit: allow_upload=%t max_file_size=%d require_login=%t, want true, %d, false",
			got.AllowUpload, got.MaxFileSize, got.RequireLogin, capped)
	}

	// A negative cap is rejected and changes nothing.
	negative := int64(-1)
	err = client.UpdateShareFolderLink(alice, link.Token, sdk.UpdateShareFolderLinkRequest{MaxFileSize: &negative})
	wantStatus(t, "negative max file size", err, http.StatusBadRequest)

	// Turning uploads off stops them for anonymous callers.
	deny := false
	if err := client.UpdateShareFolderLink(alice, link.Token, sdk.UpdateShareFolderLinkRequest{AllowUpload: &deny}); err != nil {
		t.Fatalf("UpdateShareFolderLink disallow upload: %v", err)
	}
	err = client.UploadToSharedFolder(anon, link.Token, "refused.txt", strings.NewReader(smallBytes), "")
	wantStatus(t, "upload after uploads are turned off", err, http.StatusForbidden)

	// Requiring login refuses anonymous callers, even with the password. The
	// signed-in owner gets in, but the password still applies to them.
	login := true
	if err := client.UpdateShareFolderLink(alice, link.Token, sdk.UpdateShareFolderLinkRequest{RequireLogin: &login}); err != nil {
		t.Fatalf("UpdateShareFolderLink require login: %v", err)
	}
	_, err = client.GetSharedFolderContents(passwordHeader("keep-settings"), link.Token)
	wantStatus(t, "anonymous contents when login is required", err, http.StatusUnauthorized)
	ownerWithPassword := passwordHeader("keep-settings")
	for k, v := range alice {
		ownerWithPassword[k] = v
	}
	if _, err := client.GetSharedFolderContents(ownerWithPassword, link.Token); err != nil {
		t.Errorf("signed-in owner with password when login is required: %v", err)
	}
	_, err = client.GetSharedFolderContents(alice, link.Token)
	wantStatus(t, "signed-in owner without password", err, http.StatusForbidden)
	links, err = client.ListFolderShares(alice, folderID)
	if err != nil {
		t.Fatalf("ListFolderShares: %v", err)
	}
	if got := findFolderShare(t, links, link.Token); !got.RequireLogin || !got.HasPassword {
		t.Errorf("RequireLogin = %t, HasPassword = %t, want true, true", got.RequireLogin, got.HasPassword)
	}

	// Only the creator may change these settings.
	err = client.UpdateShareFolderLink(bob, link.Token, sdk.UpdateShareFolderLinkRequest{AllowUpload: &allow})
	wantStatus(t, "edit access settings by another user", err, http.StatusNotFound)
}
