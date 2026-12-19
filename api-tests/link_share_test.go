package apitests

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/binary141/avenue/sdk"
)

// Link shares only exist when the server runs with ENABLE_FILE_SHARING and
// ENABLE_FOLDER_SHARING set to true; the tests skip themselves otherwise.

const (
	// linkShortTTL is how long a deliberately short-lived link stays valid, and
	// linkExpiryPoll/linkExpiryTimeout bound how often and how long the test
	// waits for the server to notice it expired.
	linkShortTTL      = 3 * time.Second
	linkExpiryPoll    = 300 * time.Millisecond
	linkExpiryTimeout = 10 * time.Second
)

// anon is the header set of a caller who is not logged in.
var anon = http.Header{}

// skipIfSharingDisabled skips the test when err is the 404 the server
// returns for a link-sharing route that is switched off.
func skipIfSharingDisabled(t *testing.T, what string, err error) {
	t.Helper()
	var apiErr *sdk.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound && apiErr.Message == "" {
		t.Skipf("skipping: %s is not enabled on this server", what)
	}
}

func hasFileLink(links []sdk.ShareLinkWithFileName, token string) bool {
	for _, l := range links {
		if l.Token == token {
			return true
		}
	}
	return false
}

func hasFolderLink(links []sdk.ShareFolderLink, token string) bool {
	for _, l := range links {
		if l.Token == token {
			return true
		}
	}
	return false
}

func TestFileLinkLifecycle(t *testing.T) {
	t.Parallel()
	client, a, b, _ := sharedUsers(t)
	alice, bob := a.h, b.h

	const content = "public link content"
	file := mustUploadChunked(t, client, alice, uniqueName("link")+".txt", content, "")

	link, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}
	if len(link.Token) != 32 {
		t.Errorf("token length = %d, want 32", len(link.Token))
	}
	if link.ExpiresAt != nil {
		t.Errorf("ExpiresAt = %v, want nil for a link with no expiry", link.ExpiresAt)
	}

	// Anyone with the token can read metadata and download without logging in.
	meta, err := client.GetShareLinkMeta(anon, link.Token)
	if err != nil {
		t.Fatalf("anonymous meta: %v", err)
	}
	if meta.FileName != file.Name || meta.FileSize != int64(len(content)) {
		t.Errorf("meta = %+v, want name %q size %d", meta, file.Name, len(content))
	}
	resp, err := client.DownloadSharedFile(anon, link.Token)
	if err != nil {
		t.Fatalf("anonymous download: %v", err)
	}
	if got := string(readBody(t, resp)); got != content {
		t.Errorf("downloaded %q, want %q", got, content)
	}

	// The owner sees the link in both listings; nobody else does.
	perFile, err := client.ListFileShares(alice, file.UUID)
	if err != nil || len(perFile) != 1 || perFile[0].Token != link.Token {
		t.Fatalf("ListFileShares = %+v, %v; want exactly the new link", perFile, err)
	}
	if perFile[0].LastAccessed == nil {
		t.Errorf("LastAccessed is nil after the link was used")
	}
	all, err := client.ListUserShares(alice)
	if err != nil || !hasFileLink(all, link.Token) {
		t.Fatalf("ListUserShares = %+v, %v; want the new link", all, err)
	}
	for _, l := range all {
		if l.Token == link.Token && l.FileName != file.Name {
			t.Errorf("ListUserShares file name = %q, want %q", l.FileName, file.Name)
		}
	}
	bobLinks, err := client.ListUserShares(bob)
	if err != nil || hasFileLink(bobLinks, link.Token) {
		t.Fatalf("bob's ListUserShares = %+v, %v; must not include alice's link", bobLinks, err)
	}

	// Someone who isn't the owner can't revoke it: the link isn't theirs, so
	// it is reported as not found and left alone.
	wantStatus(t, "bob revoke", client.RevokeShareLink(bob, link.Token), http.StatusNotFound)
	if _, err := client.GetShareLinkMeta(anon, link.Token); err != nil {
		t.Fatalf("link must survive a revoke by a non-owner: %v", err)
	}

	if err := client.RevokeShareLink(alice, link.Token); err != nil {
		t.Fatalf("owner revoke: %v", err)
	}
	_, err = client.GetShareLinkMeta(anon, link.Token)
	wantStatus(t, "meta after revoke", err, http.StatusNotFound)
	_, err = client.DownloadSharedFile(anon, link.Token)
	wantStatus(t, "download after revoke", err, http.StatusNotFound)
	perFile, err = client.ListFileShares(alice, file.UUID)
	if err != nil || len(perFile) != 0 {
		t.Errorf("ListFileShares after revoke = %+v, %v; want empty", perFile, err)
	}
}

func TestFileLinkOnlyOwnerMayCreateOrList(t *testing.T) {
	t.Parallel()
	client, a, b, c := sharedUsers(t)
	alice, bob, carol := a.h, b.h, c.h

	file := mustUploadChunked(t, client, alice, uniqueName("link")+".txt", "private", "")

	_, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "file sharing", err)

	// Even a user the file is shared with (as an editor) can't publish it.
	if _, err := client.CreateFileUserShare(alice, file.UUID, sdk.CreateUserShareRequest{Email: b.email, Role: "editor"}); err != nil {
		t.Fatalf("CreateFileUserShare: %v", err)
	}
	for name, h := range map[string]http.Header{"stranger": carol, "editor grantee": bob} {
		_, err := client.CreateShareLink(h, file.UUID, sdk.CreateShareLinkRequest{})
		wantStatus(t, name+" create link", err, http.StatusNotFound)
		_, err = client.ListFileShares(h, file.UUID)
		wantStatus(t, name+" list links", err, http.StatusNotFound)
	}

	_, err = client.CreateShareLink(anon, file.UUID, sdk.CreateShareLinkRequest{})
	wantStatus(t, "anonymous create link", err, http.StatusUnauthorized)

	_, err = client.GetShareLinkMeta(anon, "no-such-token-"+uniqueName("t"))
	wantStatus(t, "unknown token", err, http.StatusNotFound)
}

func TestFileLinkExpiry(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	file := mustUploadChunked(t, client, alice, uniqueName("link")+".txt", "expiring", "")

	// UTC: the timestamp columns carry no zone, so the server only compares
	// correctly when the offset is already UTC.
	future := time.Now().UTC().Add(time.Hour)
	live, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{ExpiresAt: &future})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("create future link: %v", err)
	}
	if live.ExpiresAt == nil || live.ExpiresAt.Sub(future).Abs() > time.Second {
		t.Errorf("ExpiresAt = %v, want about %v", live.ExpiresAt, future)
	}

	// The server refuses to create a link that is already expired, so make
	// one that runs out in a moment and wait for it to.
	shortLived := time.Now().UTC().Add(linkShortTTL)
	dead, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{ExpiresAt: &shortLived})
	if err != nil {
		t.Fatalf("create short lived link: %v", err)
	}
	waitUntil(t, linkExpiryTimeout, linkExpiryPoll, "the short lived link to expire", func() bool {
		_, err := client.GetShareLinkMeta(anon, dead.Token)
		return err != nil
	})

	// A link that has run out stops working, but still shows in the owner's
	// expired list.
	_, err = client.GetShareLinkMeta(anon, dead.Token)
	wantStatus(t, "meta on expired link", err, http.StatusNotFound)
	_, err = client.DownloadSharedFile(anon, dead.Token)
	wantStatus(t, "download on expired link", err, http.StatusNotFound)
	if _, err := client.GetShareLinkMeta(anon, live.Token); err != nil {
		t.Errorf("unexpired link should work: %v", err)
	}

	active, err := client.ListUserShares(alice)
	if err != nil {
		t.Fatal(err)
	}
	if hasFileLink(active, dead.Token) || !hasFileLink(active, live.Token) {
		t.Errorf("active list: expired present=%v, live present=%v; want false, true", hasFileLink(active, dead.Token), hasFileLink(active, live.Token))
	}
	perFile, err := client.ListFileShares(alice, file.UUID)
	if err != nil || len(perFile) != 1 || perFile[0].Token != live.Token {
		t.Errorf("ListFileShares = %+v, %v; want only the live link", perFile, err)
	}
	expired, err := client.ListExpiredUserShares(alice)
	if err != nil {
		t.Fatal(err)
	}
	if !hasFileLink(expired, dead.Token) || hasFileLink(expired, live.Token) {
		t.Errorf("expired list: expired present=%v, live present=%v; want true, false", hasFileLink(expired, dead.Token), hasFileLink(expired, live.Token))
	}

	// A link that is live now stops working once its time is up.
	soon := time.Now().UTC().Add(linkShortTTL)
	short, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{ExpiresAt: &soon})
	if err != nil {
		t.Fatalf("create short link: %v", err)
	}
	if _, err := client.GetShareLinkMeta(anon, short.Token); err != nil {
		t.Fatalf("short link should work before it expires: %v", err)
	}
	waitUntil(t, linkExpiryTimeout, linkExpiryPoll, "the short link to expire", func() bool {
		_, err := client.GetShareLinkMeta(anon, short.Token)
		if err == nil {
			return false
		}
		wantStatus(t, "meta after short link expires", err, http.StatusNotFound)
		return true
	})
}

func TestFileLinkRequireLogin(t *testing.T) {
	t.Parallel()
	client, a, b, _ := sharedUsers(t)
	alice, bob := a.h, b.h

	file := mustUploadChunked(t, client, alice, uniqueName("link")+".txt", "members only", "")

	link, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{RequireLogin: true})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}

	_, err = client.GetShareLinkMeta(anon, link.Token)
	wantStatus(t, "anonymous meta", err, http.StatusUnauthorized)
	_, err = client.DownloadSharedFile(anon, link.Token)
	wantStatus(t, "anonymous download", err, http.StatusUnauthorized)
	_, err = client.GetShareLinkMeta(authHeader("not-a-real-session"), link.Token)
	wantStatus(t, "bogus session meta", err, http.StatusUnauthorized)

	// Any logged-in user is enough; the file doesn't have to be shared with them.
	if _, err := client.GetShareLinkMeta(bob, link.Token); err != nil {
		t.Errorf("logged-in meta: %v", err)
	}
	resp, err := client.DownloadSharedFile(bob, link.Token)
	if err != nil {
		t.Fatalf("logged-in download: %v", err)
	}
	if got := string(readBody(t, resp)); got != "members only" {
		t.Errorf("downloaded %q, want %q", got, "members only")
	}

	links, err := client.ListFileShares(alice, file.UUID)
	if err != nil || len(links) != 1 || !links[0].RequireLogin {
		t.Errorf("ListFileShares = %+v, %v; want one link with RequireLogin", links, err)
	}
}

func TestFileLinkRevokedWhenFileTrashed(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	alice := a.h

	file := mustUploadChunked(t, client, alice, uniqueName("link")+".txt", "soon gone", "")
	link, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}

	if err := client.DeleteFile(alice, file.UUID); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	_, err = client.GetShareLinkMeta(anon, link.Token)
	wantStatus(t, "meta for trashed file", err, http.StatusNotFound)
	_, err = client.DownloadSharedFile(anon, link.Token)
	wantStatus(t, "download for trashed file", err, http.StatusNotFound)

	// Trashing deletes the link for good, so restoring doesn't revive it.
	if err := client.RestoreFile(alice, file.UUID); err != nil {
		t.Fatalf("RestoreFile: %v", err)
	}
	_, err = client.GetShareLinkMeta(anon, link.Token)
	wantStatus(t, "meta after restore", err, http.StatusNotFound)
	links, err := client.ListFileShares(alice, file.UUID)
	if err != nil || len(links) != 0 {
		t.Errorf("ListFileShares after restore = %+v, %v; want empty", links, err)
	}
}

func TestLinksRevokedWhenFolderTrashed(t *testing.T) {
	t.Parallel()
	f := newFolderLinkFixture(t)

	folderLink, err := f.client.CreateFolderShareLink(f.alice, f.folderID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("CreateFolderShareLink: %v", err)
	}
	fileLink, err := f.client.CreateShareLink(f.alice, f.rootFile.UUID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}

	if _, err := f.client.DeleteFolder(f.alice, f.folderID); err != nil {
		t.Fatalf("DeleteFolder: %v", err)
	}
	_, err = f.client.GetSharedFolderContents(anon, folderLink.Token)
	wantStatus(t, "folder link after trash", err, http.StatusNotFound)
	_, err = f.client.GetShareLinkMeta(anon, fileLink.Token)
	wantStatus(t, "link to a file inside the trashed folder", err, http.StatusNotFound)
}

// folderLinkFixture is a folder owned by alice with a file and a subfolder
// (which holds a file), plus a file alice owns outside the folder.
type folderLinkFixture struct {
	client                  *sdk.Client
	alice, bob, carol       http.Header
	folderID, subID         string
	rootFile, subFile       sdk.File
	outsideFile             sdk.File
	outsideFolderID         string
	rootContent, subContent string
}

func newFolderLinkFixture(t *testing.T) *folderLinkFixture {
	t.Helper()
	client, a, b, c := sharedUsers(t)
	f := &folderLinkFixture{
		client: client, alice: a.h, bob: b.h, carol: c.h,
		rootContent: "root file", subContent: "nested file",
	}

	f.folderID = mustCreateFolder(t, client, f.alice, uniqueName("linkdir"), "")
	f.subID = mustCreateFolder(t, client, f.alice, uniqueName("linkdir"), f.folderID)
	f.outsideFolderID = mustCreateFolder(t, client, f.alice, uniqueName("linkdir"), "")

	upload := func(name, content, parent string) sdk.File {
		file, err := client.UploadFileChunked(f.alice, name, strings.NewReader(content), int64(len(content)), parent)
		if err != nil {
			t.Fatalf("upload %s: %v", name, err)
		}
		return file
	}
	f.rootFile = upload(uniqueName("top")+".txt", f.rootContent, f.folderID)
	f.subFile = upload(uniqueName("nested")+".txt", f.subContent, f.subID)
	f.outsideFile = upload(uniqueName("outside")+".txt", "not shared", f.outsideFolderID)
	return f
}

func hasFile(files []sdk.File, uuid string) bool {
	for _, f := range files {
		if f.UUID == uuid {
			return true
		}
	}
	return false
}

func hasFolder(folders []sdk.Folder, uuid string) bool {
	for _, f := range folders {
		if f.UUID == uuid {
			return true
		}
	}
	return false
}

func TestFolderLinkBrowseAndDownload(t *testing.T) {
	t.Parallel()
	f := newFolderLinkFixture(t)

	link, err := f.client.CreateFolderShareLink(f.alice, f.folderID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("CreateFolderShareLink: %v", err)
	}

	root, err := f.client.GetSharedFolderContents(anon, link.Token)
	if err != nil {
		t.Fatalf("anonymous contents: %v", err)
	}
	if root.FolderUUID != f.folderID {
		t.Errorf("FolderUUID = %q, want %q", root.FolderUUID, f.folderID)
	}
	if !hasFile(root.Files, f.rootFile.UUID) || hasFile(root.Files, f.subFile.UUID) || hasFile(root.Files, f.outsideFile.UUID) {
		t.Errorf("root files = %+v; want only the top-level file", root.Files)
	}
	if !hasFolder(root.Folders, f.subID) || hasFolder(root.Folders, f.outsideFolderID) {
		t.Errorf("root folders = %+v; want only the subfolder", root.Folders)
	}
	if root.AllowUpload {
		t.Errorf("AllowUpload = true on a link created without uploads")
	}

	sub, err := f.client.BrowseSharedSubFolder(anon, link.Token, f.subID)
	if err != nil {
		t.Fatalf("browse subfolder: %v", err)
	}
	if sub.FolderUUID != f.subID || !hasFile(sub.Files, f.subFile.UUID) || len(sub.Files) != 1 {
		t.Errorf("subfolder contents = %+v; want just the nested file", sub)
	}

	// Anything outside the shared tree is invisible, however it is addressed.
	_, err = f.client.BrowseSharedSubFolder(anon, link.Token, f.outsideFolderID)
	wantStatus(t, "browse folder outside tree", err, http.StatusNotFound)
	_, err = f.client.BrowseSharedSubFolder(anon, link.Token, "00000000-0000-0000-0000-000000000000")
	wantStatus(t, "browse unknown folder", err, http.StatusNotFound)
	_, err = f.client.DownloadSharedFolderFile(anon, link.Token, f.outsideFile.UUID)
	wantStatus(t, "download file outside tree", err, http.StatusNotFound)
	_, err = f.client.DownloadSharedFolderFile(anon, link.Token, "00000000-0000-0000-0000-000000000000")
	wantStatus(t, "download unknown file", err, http.StatusNotFound)

	for name, file := range map[string]struct {
		id, want string
	}{
		"top-level file": {f.rootFile.UUID, f.rootContent},
		"nested file":    {f.subFile.UUID, f.subContent},
	} {
		resp, err := f.client.DownloadSharedFolderFile(anon, link.Token, file.id)
		if err != nil {
			t.Fatalf("download %s: %v", name, err)
		}
		if got := string(readBody(t, resp)); got != file.want {
			t.Errorf("%s = %q, want %q", name, got, file.want)
		}
	}

	// A token for one folder can't be used against another folder's files.
	other, err := f.client.CreateFolderShareLink(f.alice, f.outsideFolderID, sdk.CreateShareLinkRequest{})
	if err != nil {
		t.Fatalf("create second link: %v", err)
	}
	_, err = f.client.DownloadSharedFolderFile(anon, other.Token, f.rootFile.UUID)
	wantStatus(t, "download with another folder's token", err, http.StatusNotFound)

	// A trashed file drops out of the shared view.
	if err := f.client.DeleteFile(f.alice, f.rootFile.UUID); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	root, err = f.client.GetSharedFolderContents(anon, link.Token)
	if err != nil || hasFile(root.Files, f.rootFile.UUID) {
		t.Errorf("trashed file still listed: %+v, %v", root.Files, err)
	}
	_, err = f.client.DownloadSharedFolderFile(anon, link.Token, f.rootFile.UUID)
	wantStatus(t, "download trashed file", err, http.StatusNotFound)
}

func TestFolderLinkManagement(t *testing.T) {
	t.Parallel()
	f := newFolderLinkFixture(t)

	link, err := f.client.CreateFolderShareLink(f.alice, f.folderID, sdk.CreateShareLinkRequest{AllowUpload: true, MaxFileSize: 1234})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("CreateFolderShareLink: %v", err)
	}

	// Only the owner may create, list or revoke.
	_, err = f.client.CreateFolderShareLink(f.carol, f.folderID, sdk.CreateShareLinkRequest{})
	wantStatus(t, "stranger create", err, http.StatusNotFound)
	_, err = f.client.ListFolderShares(f.carol, f.folderID)
	wantStatus(t, "stranger list", err, http.StatusNotFound)
	_, err = f.client.CreateFolderShareLink(anon, f.folderID, sdk.CreateShareLinkRequest{})
	wantStatus(t, "anonymous create", err, http.StatusUnauthorized)

	if _, err := f.client.CreateFolderUserShare(f.alice, f.folderID, sdk.CreateUserShareRequest{Email: emailOf(t, f.client, f.bob), Role: "editor"}); err != nil {
		t.Fatalf("CreateFolderUserShare: %v", err)
	}
	_, err = f.client.CreateFolderShareLink(f.bob, f.folderID, sdk.CreateShareLinkRequest{})
	wantStatus(t, "editor grantee create", err, http.StatusNotFound)

	perFolder, err := f.client.ListFolderShares(f.alice, f.folderID)
	if err != nil || len(perFolder) != 1 {
		t.Fatalf("ListFolderShares = %+v, %v; want one link", perFolder, err)
	}
	got := perFolder[0]
	if got.Token != link.Token || !got.AllowUpload || got.MaxFileSize != 1234 || got.FolderUUID != f.folderID {
		t.Errorf("listed link = %+v; want token %s, upload allowed, max 1234, folder %s", got, link.Token, f.folderID)
	}
	all, err := f.client.ListUserFolderShares(f.alice)
	if err != nil || !hasFolderLink(all, link.Token) {
		t.Errorf("ListUserFolderShares = %+v, %v; want the link", all, err)
	}
	bobAll, err := f.client.ListUserFolderShares(f.bob)
	if err != nil || hasFolderLink(bobAll, link.Token) {
		t.Errorf("bob's ListUserFolderShares = %+v, %v; must not include alice's link", bobAll, err)
	}

	// A non-owner revoke is a 404 and leaves the link alone.
	wantStatus(t, "stranger revoke", f.client.RevokeShareFolderLink(f.carol, link.Token), http.StatusNotFound)
	if _, err := f.client.GetSharedFolderContents(anon, link.Token); err != nil {
		t.Fatalf("link must survive a revoke by a non-owner: %v", err)
	}

	if err := f.client.RevokeShareFolderLink(f.alice, link.Token); err != nil {
		t.Fatalf("owner revoke: %v", err)
	}
	_, err = f.client.GetSharedFolderContents(anon, link.Token)
	wantStatus(t, "contents after revoke", err, http.StatusNotFound)
	_, err = f.client.BrowseSharedSubFolder(anon, link.Token, f.subID)
	wantStatus(t, "browse after revoke", err, http.StatusNotFound)
	_, err = f.client.DownloadSharedFolderFile(anon, link.Token, f.rootFile.UUID)
	wantStatus(t, "download after revoke", err, http.StatusNotFound)
	err = f.client.UploadToSharedFolder(anon, link.Token, "x.txt", strings.NewReader("x"), "")
	wantStatus(t, "upload after revoke", err, http.StatusNotFound)
}

func emailOf(t *testing.T, client *sdk.Client, h http.Header) string {
	t.Helper()
	profile, err := client.GetProfile(h)
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	return profile.Email
}

func TestFolderLinkExpiryAndLogin(t *testing.T) {
	t.Parallel()
	f := newFolderLinkFixture(t)

	shortLived := time.Now().UTC().Add(linkShortTTL)
	dead, err := f.client.CreateFolderShareLink(f.alice, f.folderID, sdk.CreateShareLinkRequest{ExpiresAt: &shortLived})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("create short lived link: %v", err)
	}
	waitUntil(t, linkExpiryTimeout, linkExpiryPoll, "the short lived folder link to expire", func() bool {
		_, err := f.client.GetSharedFolderContents(anon, dead.Token)
		return err != nil
	})
	gated, err := f.client.CreateFolderShareLink(f.alice, f.folderID, sdk.CreateShareLinkRequest{RequireLogin: true})
	if err != nil {
		t.Fatalf("create login-only link: %v", err)
	}

	_, err = f.client.GetSharedFolderContents(anon, dead.Token)
	wantStatus(t, "contents on expired link", err, http.StatusNotFound)
	_, err = f.client.DownloadSharedFolderFile(anon, dead.Token, f.rootFile.UUID)
	wantStatus(t, "download on expired link", err, http.StatusNotFound)
	err = f.client.UploadToSharedFolder(anon, dead.Token, "x.txt", strings.NewReader("x"), "")
	wantStatus(t, "upload on expired link", err, http.StatusNotFound)

	active, err := f.client.ListUserFolderShares(f.alice)
	if err != nil || hasFolderLink(active, dead.Token) || !hasFolderLink(active, gated.Token) {
		t.Errorf("active list = %+v, %v; want gated link only", active, err)
	}
	expired, err := f.client.ListExpiredUserFolderShares(f.alice)
	if err != nil || !hasFolderLink(expired, dead.Token) || hasFolderLink(expired, gated.Token) {
		t.Errorf("expired list = %+v, %v; want expired link only", expired, err)
	}

	_, err = f.client.GetSharedFolderContents(anon, gated.Token)
	wantStatus(t, "anonymous contents on login link", err, http.StatusUnauthorized)
	_, err = f.client.BrowseSharedSubFolder(anon, gated.Token, f.subID)
	wantStatus(t, "anonymous browse on login link", err, http.StatusUnauthorized)
	_, err = f.client.DownloadSharedFolderFile(anon, gated.Token, f.rootFile.UUID)
	wantStatus(t, "anonymous download on login link", err, http.StatusUnauthorized)

	if _, err := f.client.GetSharedFolderContents(f.carol, gated.Token); err != nil {
		t.Errorf("logged-in contents: %v", err)
	}
	resp, err := f.client.DownloadSharedFolderFile(f.carol, gated.Token, f.rootFile.UUID)
	if err != nil {
		t.Fatalf("logged-in download: %v", err)
	}
	if got := string(readBody(t, resp)); got != f.rootContent {
		t.Errorf("downloaded %q, want %q", got, f.rootContent)
	}
}

func TestFolderLinkUpload(t *testing.T) {
	t.Parallel()
	f := newFolderLinkFixture(t)

	noUpload, err := f.client.CreateFolderShareLink(f.alice, f.folderID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("create read-only link: %v", err)
	}
	err = f.client.UploadToSharedFolder(anon, noUpload.Token, "x.txt", strings.NewReader("x"), "")
	wantStatus(t, "upload on read-only link", err, http.StatusForbidden)

	link, err := f.client.CreateFolderShareLink(f.alice, f.folderID, sdk.CreateShareLinkRequest{AllowUpload: true, MaxFileSize: 2048})
	if err != nil {
		t.Fatalf("create upload link: %v", err)
	}

	meta, err := f.client.GetSharedFolderContents(anon, link.Token)
	if err != nil {
		t.Fatal(err)
	}
	if !meta.AllowUpload || meta.MaxFileSize <= 0 || meta.MaxFileSize > 2048 {
		t.Errorf("AllowUpload=%v MaxFileSize=%d; want upload allowed with a limit of at most 2048", meta.AllowUpload, meta.MaxFileSize)
	}

	// Into the shared folder's root, and into a subfolder.
	rootName, subName := uniqueName("up-root")+".txt", uniqueName("up-sub")+".txt"
	if err := f.client.UploadToSharedFolder(anon, link.Token, rootName, strings.NewReader("hello root"), ""); err != nil {
		t.Fatalf("upload to root: %v", err)
	}
	if err := f.client.UploadToSharedFolder(anon, link.Token, subName, strings.NewReader("hello sub"), f.subID); err != nil {
		t.Fatalf("upload to subfolder: %v", err)
	}
	// Check the uploads landed where intended and belong to the folder owner.
	root, err := f.client.GetSharedFolderContents(anon, link.Token)
	if err != nil {
		t.Fatal(err)
	}
	var uploaded *sdk.File
	for i := range root.Files {
		if root.Files[i].Name == rootName {
			uploaded = &root.Files[i]
		}
	}
	if uploaded == nil {
		t.Fatalf("uploaded file %q missing from shared root: %+v", rootName, root.Files)
	}
	if uploaded.FileSize != int64(len("hello root")) {
		t.Errorf("uploaded size = %d, want %d", uploaded.FileSize, len("hello root"))
	}
	profile, err := f.client.GetProfile(f.alice)
	if err != nil {
		t.Fatal(err)
	}
	if uploaded.CreatedBy != profile.ID {
		t.Errorf("anonymous upload created_by = %d, want folder owner %d", uploaded.CreatedBy, profile.ID)
	}
	sub, err := f.client.BrowseSharedSubFolder(anon, link.Token, f.subID)
	if err != nil {
		t.Fatal(err)
	}
	foundSub := false
	for _, file := range sub.Files {
		foundSub = foundSub || file.Name == subName
	}
	if !foundSub {
		t.Errorf("file %q missing from subfolder after upload: %+v", subName, sub.Files)
	}
	if uploaded != nil {
		resp, err := f.client.DownloadSharedFolderFile(anon, link.Token, uploaded.UUID)
		if err != nil {
			t.Fatalf("download uploaded file: %v", err)
		}
		if got := string(readBody(t, resp)); got != "hello root" {
			t.Errorf("uploaded content = %q, want %q", got, "hello root")
		}
	}

	// Targets outside the shared tree are refused.
	err = f.client.UploadToSharedFolder(anon, link.Token, "x.txt", strings.NewReader("x"), f.outsideFolderID)
	wantStatus(t, "upload to folder outside tree", err, http.StatusNotFound)
	err = f.client.UploadToSharedFolder(anon, link.Token, "x.txt", strings.NewReader("x"), "00000000-0000-0000-0000-000000000000")
	wantStatus(t, "upload to unknown folder", err, http.StatusNotFound)

	// Files over the link's size limit are refused and leave nothing behind.
	bigName := uniqueName("too-big") + ".txt"
	err = f.client.UploadToSharedFolder(anon, link.Token, bigName, strings.NewReader(strings.Repeat("x", 16384)), "")
	wantStatus(t, "upload over size limit", err, http.StatusRequestEntityTooLarge)
	root, err = f.client.GetSharedFolderContents(anon, link.Token)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range root.Files {
		if file.Name == bigName {
			t.Errorf("oversized upload %q was left behind in the folder", bigName)
		}
	}
}

// Files in a tree all belong to the tree's owner. A visitor who happens to be
// signed in while using a public upload link must not end up owning a file
// inside someone else's folder, or paying for it from their own quota.
func TestSignedInVisitorUploadViaLinkBelongsToLinkOwner(t *testing.T) {
	t.Parallel()
	client, ownerH, _ := authedUser(t)
	_, visitorH, _ := authedUser(t)

	folderID := mustCreateFolder(t, client, ownerH, uniqueName("dropbox"), "")
	link, err := client.CreateFolderShareLink(ownerH, folderID, sdk.CreateShareLinkRequest{AllowUpload: true})
	if err != nil {
		t.Fatalf("create upload link: %v", err)
	}

	name := uniqueName("visitor-upload") + ".txt"
	const content = "dropped off"
	if err := client.UploadToSharedFolder(visitorH, link.Token, name, strings.NewReader(content), ""); err != nil {
		t.Fatalf("signed-in upload through the link: %v", err)
	}

	owner, err := client.GetProfile(ownerH)
	if err != nil {
		t.Fatalf("GetProfile(owner): %v", err)
	}
	visitor, err := client.GetProfile(visitorH)
	if err != nil {
		t.Fatalf("GetProfile(visitor): %v", err)
	}

	contents, err := client.GetSharedFolderContents(http.Header{}, link.Token)
	if err != nil {
		t.Fatalf("GetSharedFolderContents: %v", err)
	}
	idx := slices.IndexFunc(contents.Files, func(f sdk.File) bool { return f.Name == name })
	if idx < 0 {
		t.Fatalf("uploaded file %q missing from the shared folder: %+v", name, contents.Files)
	}
	if got := contents.Files[idx].CreatedBy; got != owner.ID {
		t.Errorf("created_by = %d, want the link owner %d (visitor is %d)", got, owner.ID, visitor.ID)
	}
	if owner.SpaceUsed != int64(len(content)) {
		t.Errorf("owner space used = %d, want %d", owner.SpaceUsed, len(content))
	}
	if visitor.SpaceUsed != 0 {
		t.Errorf("visitor space used = %d, want 0", visitor.SpaceUsed)
	}
}
