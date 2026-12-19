package apitests

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/binary141/avenue/sdk"
)

func TestBulkDeleteLeavesLinksOfFilesTheCallerCannotTrash(t *testing.T) {
	t.Parallel()
	client, a, _, c := sharedUsers(t)
	alice, carol := a.h, c.h

	file := mustUploadChunked(t, client, alice, uniqueName("link")+".txt", "not carol's to delete", "")
	link, err := client.CreateShareLink(alice, file.UUID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "file sharing", err)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}

	// Carol has no access to the file, so the bulk delete skips it. It must
	// not take alice's public link down with it.
	if _, err := client.BulkDelete(carol, sdk.BulkDeleteRequest{FileIDs: []string{file.UUID}}); err != nil {
		t.Fatalf("BulkDelete: %v", err)
	}
	if _, err := client.GetShareLinkMeta(anon, link.Token); err != nil {
		t.Fatalf("link must survive a bulk delete by someone who can't trash the file: %v", err)
	}

	// Alice trashing her own file still revokes the link.
	if _, err := client.BulkDelete(alice, sdk.BulkDeleteRequest{FileIDs: []string{file.UUID}}); err != nil {
		t.Fatalf("owner BulkDelete: %v", err)
	}
	_, err = client.GetShareLinkMeta(anon, link.Token)
	wantStatus(t, "meta after the owner trashed the file", err, http.StatusNotFound)
}

func TestRevokeUnknownShareLinkIsNotFound(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)

	err := client.RevokeShareLink(a.h, "no-such-token")
	skipIfSharingDisabled(t, "file sharing", err)
	wantStatus(t, "revoke unknown file link", err, http.StatusNotFound)

	err = client.RevokeShareFolderLink(a.h, "no-such-token")
	skipIfSharingDisabled(t, "folder sharing", err)
	wantStatus(t, "revoke unknown folder link", err, http.StatusNotFound)
}

func TestFolderLinkDoesNotServeTrashedSubfolder(t *testing.T) {
	t.Parallel()
	f := newFolderLinkFixture(t)

	link, err := f.client.CreateFolderShareLink(f.alice, f.folderID, sdk.CreateShareLinkRequest{})
	skipIfSharingDisabled(t, "folder sharing", err)
	if err != nil {
		t.Fatalf("CreateFolderShareLink: %v", err)
	}
	if _, err := f.client.BrowseSharedSubFolder(anon, link.Token, f.subID); err != nil {
		t.Fatalf("browse subfolder before trashing: %v", err)
	}

	if _, err := f.client.DeleteFolder(f.alice, f.subID); err != nil {
		t.Fatalf("DeleteFolder: %v", err)
	}

	_, err = f.client.BrowseSharedSubFolder(anon, link.Token, f.subID)
	wantStatus(t, "browse trashed subfolder", err, http.StatusNotFound)
	_, err = f.client.DownloadSharedFolderFile(anon, link.Token, f.subFile.UUID)
	wantStatus(t, "download file in trashed subfolder", err, http.StatusNotFound)
}

func TestShareLinkCreateValidation(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	file := mustUploadChunked(t, client, a.h, uniqueName("link")+".txt", "validation", "")

	past := time.Now().Add(-time.Hour)
	_, err := client.CreateShareLink(a.h, file.UUID, sdk.CreateShareLinkRequest{ExpiresAt: &past})
	skipIfSharingDisabled(t, "file sharing", err)
	wantStatus(t, "link that already expired", err, http.StatusBadRequest)

	folderID := mustCreateFolder(t, client, a.h, uniqueName("linkdir"), "")
	_, err = client.CreateFolderShareLink(a.h, folderID, sdk.CreateShareLinkRequest{ExpiresAt: &past})
	skipIfSharingDisabled(t, "folder sharing", err)
	wantStatus(t, "folder link that already expired", err, http.StatusBadRequest)

	_, err = client.CreateFolderShareLink(a.h, folderID, sdk.CreateShareLinkRequest{MaxFileSize: -1})
	wantStatus(t, "folder link with a negative max file size", err, http.StatusBadRequest)
}

func TestUserShareRejectsUnknownRole(t *testing.T) {
	t.Parallel()
	f := newShareFixture(t, "viewer")

	_, err := f.client.CreateFolderUserShare(f.alice, f.folderID, sdk.CreateUserShareRequest{Email: f.bobMail, Role: "owner"})
	wantStatus(t, "share with role owner", err, http.StatusBadRequest)

	err = f.client.UpdateUserShare(f.alice, f.shareID, sdk.UpdateUserShareRequest{Role: "admin"})
	wantStatus(t, "update to role admin", err, http.StatusBadRequest)
}

func TestFolderNamesCannotContainSlashes(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)

	for _, name := range []string{"a/b", "..", "."} {
		wantStatus(t, "CreateFolder("+name+")", client.CreateFolder(a.h, name, ""), http.StatusBadRequest)
	}
}

func TestRenameRecomputesExtension(t *testing.T) {
	t.Parallel()
	client, a, _, _ := sharedUsers(t)
	file := mustUploadChunked(t, client, a.h, uniqueName("link")+".txt", "plain text", "")

	newName := uniqueName("renamed") + ".md"
	if err := client.UpdateFileName(a.h, file.UUID, newName); err != nil {
		t.Fatalf("UpdateFileName: %v", err)
	}
	got := findItem(listRoot(t, client, a.h), "file", newName)
	if got == nil {
		t.Fatalf("renamed file %q not found in the root listing", newName)
	}
	if got.Extension != "md" {
		t.Errorf("Extension = %q, want %q", got.Extension, "md")
	}
}

// A rejected chunk must not leave its bytes in the blob: the garbage below
// overlaps a range that was already accepted, and the finished file has to
// match what the honest chunks said.
func TestRejectedChunkDoesNotCorruptRecordedBytes(t *testing.T) {
	t.Parallel()
	client, h := uploadUser(t)

	data := []byte("0123456789abcdefghij")
	size := int64(len(data))
	session := initUpload(t, client, h, uniqueName("corrupt")+".txt", size, "")

	if _, err := client.UploadChunk(h, session.UploadID, 0, 10, size, bytes.NewReader(data[0:10])); err != nil {
		t.Fatalf("first chunk: %v", err)
	}
	garbage := bytes.Repeat([]byte("X"), 10)
	_, err := client.UploadChunk(h, session.UploadID, 5, 15, size, bytes.NewReader(garbage))
	wantStatus(t, "overlapping garbage chunk", err, http.StatusBadRequest)

	// The same range resent with different bytes is an idempotent retry as
	// far as the server is concerned and must not rewrite the recorded data.
	if _, err := client.UploadChunk(h, session.UploadID, 0, 10, size, bytes.NewReader(garbage)); err != nil {
		t.Fatalf("resent first chunk: %v", err)
	}

	if _, err := client.UploadChunk(h, session.UploadID, 10, 20, size, bytes.NewReader(data[10:20])); err != nil {
		t.Fatalf("second chunk: %v", err)
	}
	file, err := client.CompleteUpload(h, session.UploadID)
	if err != nil {
		t.Fatalf("CompleteUpload: %v", err)
	}
	cleanupFile(t, client, h, file.UUID)
	if got := downloadBytes(t, client, h, file.UUID); !bytes.Equal(got, data) {
		t.Errorf("downloaded %q, want %q", got, data)
	}
}

func TestCompleteUploadRechecksQuota(t *testing.T) {
	t.Parallel()
	client, h, _ := authedUser(t)
	adminH := uaAdmin(t, client)

	profile, err := client.GetProfile(h)
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	const quota = int64(10)
	quotaValue := quota
	update := sdk.UpdateProfileRequest{ID: profile.ID, Quota: &quotaValue}
	if _, err := client.UpdateProfileByID(adminH, strconv.FormatInt(profile.ID, 10), update); err != nil {
		t.Skipf("skipping: admin could not set the user's quota: %v", err)
	}

	// Both sessions pass the quota check at init, since neither has used any.
	data := bytes.Repeat([]byte("q"), int(quota))
	var sessions [2]sdk.UploadSessionStatus
	for i := range sessions {
		sessions[i] = initUpload(t, client, h, uniqueName("quota-complete")+".bin", quota, "")
		if _, err := client.UploadChunk(h, sessions[i].UploadID, 0, quota, quota, bytes.NewReader(data)); err != nil {
			t.Fatalf("upload chunk %d: %v", i, err)
		}
	}

	first, err := client.CompleteUpload(h, sessions[0].UploadID)
	if err != nil {
		t.Fatalf("first CompleteUpload: %v", err)
	}
	cleanupFile(t, client, h, first.UUID)

	_, err = client.CompleteUpload(h, sessions[1].UploadID)
	wantStatus(t, "second CompleteUpload past the quota", err, http.StatusUnprocessableEntity)

	// The refused upload's session is gone along with its blob.
	_, err = client.GetUploadStatus(h, sessions[1].UploadID)
	wantStatus(t, "status of the refused upload", err, http.StatusNotFound)
}

func TestUpdateProfileTargetMustMatchPath(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	adminH := uaAdmin(t, client)

	email := uaRegister(t, client)
	other := uaRegister(t, client)
	login, h := uaLogin(t, client, email, uaPassword, false)
	otherLogin, otherH := uaLogin(t, client, other, uaPassword, false)
	logoutOnCleanup(t, client, h, otherH)

	name := "Renamed"

	// The path names one user and the body another: reject rather than pick.
	_, err := client.UpdateProfileByID(adminH, strconv.FormatInt(otherLogin.UserID, 10), sdk.UpdateProfileRequest{ID: login.UserID, FirstName: &name})
	wantStatus(t, "path and body disagree", err, http.StatusBadRequest)

	// A non-admin can't use someone else's id in the path either.
	_, err = client.UpdateProfileByID(h, strconv.FormatInt(otherLogin.UserID, 10), sdk.UpdateProfileRequest{ID: otherLogin.UserID, FirstName: &name})
	wantStatus(t, "non-admin editing another user by path", err, http.StatusForbidden)

	// Editing yourself through the path still works.
	updated, err := client.UpdateProfileByID(h, strconv.FormatInt(login.UserID, 10), sdk.UpdateProfileRequest{ID: login.UserID, FirstName: &name})
	if err != nil {
		t.Fatalf("self edit by path: %v", err)
	}
	if updated.FirstName != name {
		t.Errorf("FirstName = %q, want %q", updated.FirstName, name)
	}
}

func TestEmailsAreComparedCaseInsensitively(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	email := uaRegister(t, client)

	// Registering the same address in another case is a duplicate.
	_, err := client.Register(http.Header{}, sdk.RegisterRequest{
		Email: strings.ToUpper(email), Password: uaPassword, FirstName: "Dup", LastName: "Licate",
	})
	wantStatus(t, "register with different email case", err, http.StatusConflict)

	// And so is signing in with it.
	_, h := uaLogin(t, client, strings.ToUpper(email), uaPassword, false)
	logout(t, client, h)
}

// The caller's access to the upload's parent folder is checked when the file
// part arrives. A parent field sent after the file must not be able to move
// the new file into a folder the caller can't write to.
func TestUploadRejectsParentAfterFile(t *testing.T) {
	t.Parallel()
	client, a, _, c := sharedUsers(t)
	alice, carol := a.h, c.h

	victimFolder := mustCreateFolder(t, client, alice, uniqueName("victim"), "")
	t.Cleanup(func() { cleanupFolder(t, client, alice, victimFolder) })
	name := uniqueName("planted") + ".txt"

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write([]byte("not alice's")); err != nil {
		t.Fatalf("write file part: %v", err)
	}
	if err := mw.WriteField("parent", victimFolder); err != nil {
		t.Fatalf("WriteField: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, baseURL()+"/v1/file", &body)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	for k, v := range carol {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/file: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })

	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("upload with parent after file status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
	}
	if item := findItem(listFolder(t, client, alice, victimFolder).Items, sdk.FolderItemTypeFile, name); item != nil {
		cleanupFile(t, client, alice, item.UUID)
		t.Errorf("file %q was planted in a folder the uploader can't write to", name)
	}
	if item := findItem(listRoot(t, client, carol), sdk.FolderItemTypeFile, name); item != nil {
		cleanupFile(t, client, carol, item.UUID)
		t.Errorf("rejected upload %q was left behind in the uploader's root", name)
	}
}
