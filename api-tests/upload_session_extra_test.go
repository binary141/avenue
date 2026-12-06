package apitests

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"avenue/backend/sdk"
)

const (
	// sweepPoll and sweepTimeout bound the wait for the server's upload
	// session sweeper to reap an abandoned session.
	sweepPoll    = 500 * time.Millisecond
	sweepTimeout = 15 * time.Second
)

// unknownUploadID is a well formed UUID that no session will ever have.
const unknownUploadID = "00000000-0000-4000-8000-000000000000"

// uploadUser returns the shared sharing-test user alice rather than
// registering a fresh user per test, which would exceed the server's login
// rate limit across this many tests.
func uploadUser(t *testing.T) (*sdk.Client, http.Header) {
	t.Helper()
	client, alice, _, _ := sharedUsers(t)
	return client, alice.h
}

func initUpload(t *testing.T, client *sdk.Client, h http.Header, name string, size int64, parent string) sdk.UploadSessionStatus {
	t.Helper()
	session, err := client.InitUpload(h, sdk.InitUploadRequest{Name: name, Size: size, Parent: parent})
	if err != nil {
		t.Fatalf("InitUpload: %v", err)
	}
	cleanupUpload(t, client, h, session.UploadID)
	return session
}

func downloadBytes(t *testing.T, client *sdk.Client, h http.Header, id string) []byte {
	t.Helper()
	resp, err := client.DownloadFile(h, id)
	if err != nil {
		t.Fatalf("DownloadFile: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read download: %v", err)
	}
	return body
}

func TestInitUploadValidation(t *testing.T) {
	t.Parallel()
	client, h := uploadUser(t)

	tests := []struct {
		name       string
		req        sdk.InitUploadRequest
		wantStatus int
	}{
		{name: "zero size", req: sdk.InitUploadRequest{Name: "a.bin", Size: 0}, wantStatus: http.StatusBadRequest},
		{name: "negative size", req: sdk.InitUploadRequest{Name: "a.bin", Size: -1}, wantStatus: http.StatusBadRequest},
		{name: "empty name", req: sdk.InitUploadRequest{Name: "", Size: 10}, wantStatus: http.StatusBadRequest},
		{name: "larger than max file size", req: sdk.InitUploadRequest{Name: "a.bin", Size: 1 << 50}, wantStatus: http.StatusRequestEntityTooLarge},
		{name: "parent folder that does not exist", req: sdk.InitUploadRequest{Name: "a.bin", Size: 10, Parent: unknownUploadID}, wantStatus: http.StatusNotFound},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			session, err := client.InitUpload(h, tc.req)
			if err == nil {
				cleanupUpload(t, client, h, session.UploadID)
			}
			wantStatus(t, "InitUpload", err, tc.wantStatus)
		})
	}
}

func TestUploadSessionUnknownID(t *testing.T) {
	t.Parallel()
	client, h := uploadUser(t)

	_, err := client.GetUploadStatus(h, unknownUploadID)
	wantStatus(t, "status", err, http.StatusNotFound)
	_, err = client.UploadChunk(h, unknownUploadID, 0, 3, 3, strings.NewReader("abc"))
	wantStatus(t, "chunk", err, http.StatusNotFound)
	_, err = client.CompleteUpload(h, unknownUploadID)
	wantStatus(t, "complete", err, http.StatusNotFound)
	wantStatus(t, "cancel", client.CancelUpload(h, unknownUploadID), http.StatusNotFound)
}

// An upload session belongs to the user who started it: anyone else sees it
// as nonexistent, and can't push bytes into it or finish it.
func TestUploadSessionIsPrivateToOwner(t *testing.T) {
	t.Parallel()
	client, alice, bob, _ := sharedUsers(t)

	data := []byte("alice's private upload")
	session := initUpload(t, client, alice.h, uniqueName("private")+".txt", int64(len(data)), "")

	_, err := client.GetUploadStatus(bob.h, session.UploadID)
	wantStatus(t, "other user status", err, http.StatusNotFound)
	_, err = client.UploadChunk(bob.h, session.UploadID, 0, int64(len(data)), int64(len(data)), bytes.NewReader(data))
	wantStatus(t, "other user chunk", err, http.StatusNotFound)
	_, err = client.CompleteUpload(bob.h, session.UploadID)
	wantStatus(t, "other user complete", err, http.StatusNotFound)
	wantStatus(t, "other user cancel", client.CancelUpload(bob.h, session.UploadID), http.StatusNotFound)

	// Bob's attempts must not have disturbed alice's session.
	status, err := client.GetUploadStatus(alice.h, session.UploadID)
	if err != nil {
		t.Fatalf("owner status: %v", err)
	}
	if status.BytesReceived != 0 {
		t.Errorf("BytesReceived = %d, want 0 after the other user's rejected chunk", status.BytesReceived)
	}
}

func TestUploadChunkValidation(t *testing.T) {
	t.Parallel()
	client, h := uploadUser(t)

	const size = int64(10)
	session := initUpload(t, client, h, uniqueName("badchunk")+".bin", size, "")

	tests := []struct {
		name       string
		start, end int64
		total      int64
		data       string
	}{
		{name: "total does not match the session", start: 0, end: 5, total: size + 1, data: "abcde"},
		{name: "range runs past the end of the file", start: 5, end: 11, total: size, data: "abcdef"},
		{name: "body shorter than the range", start: 0, end: 5, total: size, data: "abc"},
		{name: "body longer than the range", start: 0, end: 5, total: size, data: "abcdefgh"},
	}

	// Grouped so the parallel subtests have all finished before the checks
	// below look at the session they were hammering.
	t.Run("rejected chunks", func(t *testing.T) {
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				_, err := client.UploadChunk(h, session.UploadID, tc.start, tc.end, tc.total, strings.NewReader(tc.data))
				wantStatus(t, "UploadChunk", err, http.StatusBadRequest)
			})
		}
	})

	status, err := client.GetUploadStatus(h, session.UploadID)
	if err != nil {
		t.Fatalf("GetUploadStatus: %v", err)
	}
	if status.BytesReceived != 0 {
		t.Errorf("BytesReceived = %d, want 0 after only rejected chunks", status.BytesReceived)
	}
	_, err = client.CompleteUpload(h, session.UploadID)
	wantStatus(t, "complete with nothing received", err, http.StatusConflict)
}

// Chunks may land in any order (the web client sends several at once), and a
// resent chunk must not be counted twice.
func TestUploadChunksOutOfOrder(t *testing.T) {
	t.Parallel()
	client, h := uploadUser(t)

	data := []byte("0123456789abcdefghijABCDEFGHIJ")
	size := int64(len(data))
	name := uniqueName("ooo") + ".txt"
	session := initUpload(t, client, h, name, size, "")

	steps := []struct {
		label      string
		start, end int64
		wantTotal  int64
	}{
		{label: "last chunk first", start: 20, end: 30, wantTotal: 10},
		{label: "first chunk", start: 0, end: 10, wantTotal: 20},
		{label: "resend of the last chunk", start: 20, end: 30, wantTotal: 20},
		{label: "middle chunk", start: 10, end: 20, wantTotal: 30},
	}
	for _, step := range steps {
		got, err := client.UploadChunk(h, session.UploadID, step.start, step.end, size, bytes.NewReader(data[step.start:step.end]))
		if err != nil {
			t.Fatalf("%s: UploadChunk: %v", step.label, err)
		}
		if got.BytesReceived != step.wantTotal {
			t.Fatalf("%s: BytesReceived = %d, want %d", step.label, got.BytesReceived, step.wantTotal)
		}
	}

	status, err := client.GetUploadStatus(h, session.UploadID)
	if err != nil {
		t.Fatalf("GetUploadStatus: %v", err)
	}
	if status.BytesReceived != size {
		t.Errorf("status BytesReceived = %d, want %d", status.BytesReceived, size)
	}

	file, err := client.CompleteUpload(h, session.UploadID)
	if err != nil {
		t.Fatalf("CompleteUpload: %v", err)
	}
	cleanupFile(t, client, h, file.UUID)

	sum := sha256.Sum256(data)
	if file.Checksum != hex.EncodeToString(sum[:]) {
		t.Errorf("Checksum = %q, want sha256 of the original data", file.Checksum)
	}
	if file.FileSize != size {
		t.Errorf("FileSize = %d, want %d", file.FileSize, size)
	}
	if file.Name != name {
		t.Errorf("Name = %q, want %q", file.Name, name)
	}
	if file.Extension != "txt" {
		t.Errorf("Extension = %q, want txt", file.Extension)
	}
	if !strings.HasPrefix(file.MimeType, "text/plain") {
		t.Errorf("MimeType = %q, want text/plain", file.MimeType)
	}
	if got := downloadBytes(t, client, h, file.UUID); !bytes.Equal(got, data) {
		t.Errorf("downloaded %q, want %q", got, data)
	}

	// The session is consumed by completing it.
	_, err = client.CompleteUpload(h, session.UploadID)
	wantStatus(t, "second complete", err, http.StatusNotFound)
	_, err = client.GetUploadStatus(h, session.UploadID)
	wantStatus(t, "status after complete", err, http.StatusNotFound)
}

// A range that partly overlaps a different received range is refused, since
// otherwise two such ranges could add up to the full size with a hole left.
func TestUploadOverlappingChunkRejected(t *testing.T) {
	t.Parallel()
	client, h := uploadUser(t)

	data := []byte("0123456789abcdefghij")
	size := int64(len(data))
	session := initUpload(t, client, h, uniqueName("overlap")+".txt", size, "")

	if _, err := client.UploadChunk(h, session.UploadID, 0, 10, size, bytes.NewReader(data[0:10])); err != nil {
		t.Fatalf("first chunk: %v", err)
	}
	_, err := client.UploadChunk(h, session.UploadID, 5, 15, size, bytes.NewReader(data[5:15]))
	wantStatus(t, "overlapping chunk", err, http.StatusBadRequest)

	status, err := client.GetUploadStatus(h, session.UploadID)
	if err != nil {
		t.Fatalf("GetUploadStatus: %v", err)
	}
	if status.BytesReceived != 10 {
		t.Errorf("BytesReceived = %d, want 10 (overlap must not be recorded)", status.BytesReceived)
	}

	// Honest continuation still works, and the finished file is intact.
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

func TestCompleteUploadBeforeAllBytesReceived(t *testing.T) {
	t.Parallel()
	client, h := uploadUser(t)

	data := []byte("0123456789")
	size := int64(len(data))
	session := initUpload(t, client, h, uniqueName("partial")+".txt", size, "")

	if _, err := client.UploadChunk(h, session.UploadID, 0, 4, size, bytes.NewReader(data[:4])); err != nil {
		t.Fatalf("UploadChunk: %v", err)
	}
	_, err := client.CompleteUpload(h, session.UploadID)
	wantStatus(t, "complete with a gap", err, http.StatusConflict)

	// The session survives the refused complete and can be finished.
	if _, err := client.UploadChunk(h, session.UploadID, 4, size, size, bytes.NewReader(data[4:])); err != nil {
		t.Fatalf("UploadChunk (rest): %v", err)
	}
	file, err := client.CompleteUpload(h, session.UploadID)
	if err != nil {
		t.Fatalf("CompleteUpload: %v", err)
	}
	cleanupFile(t, client, h, file.UUID)
}

func TestCancelUploadDiscardsSession(t *testing.T) {
	t.Parallel()
	client, h := uploadUser(t)

	data := []byte("cancel me")
	size := int64(len(data))
	session := initUpload(t, client, h, uniqueName("cancel")+".txt", size, "")
	if _, err := client.UploadChunk(h, session.UploadID, 0, size, size, bytes.NewReader(data)); err != nil {
		t.Fatalf("UploadChunk: %v", err)
	}

	if err := client.CancelUpload(h, session.UploadID); err != nil {
		t.Fatalf("CancelUpload: %v", err)
	}

	_, err := client.GetUploadStatus(h, session.UploadID)
	wantStatus(t, "status after cancel", err, http.StatusNotFound)
	_, err = client.UploadChunk(h, session.UploadID, 0, size, size, bytes.NewReader(data))
	wantStatus(t, "chunk after cancel", err, http.StatusNotFound)
	_, err = client.CompleteUpload(h, session.UploadID)
	wantStatus(t, "complete after cancel", err, http.StatusNotFound)
	wantStatus(t, "second cancel", client.CancelUpload(h, session.UploadID), http.StatusNotFound)
}

func TestUploadFileNaming(t *testing.T) {
	t.Parallel()
	client, h := uploadUser(t)

	stem := uniqueName("naming")
	tests := []struct {
		label         string
		upload        string
		wantName      string
		wantExtension string
	}{
		{label: "path components are stripped", upload: "../../" + stem + "-evil.txt", wantName: stem + "-evil.txt", wantExtension: "txt"},
		{label: "extension is lowercased but the name is kept", upload: stem + "-photo.PNG", wantName: stem + "-photo.PNG", wantExtension: "png"},
		{label: "no extension", upload: stem + "-README", wantName: stem + "-README", wantExtension: ""},
	}

	for _, tc := range tests {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			file, err := client.UploadFileChunked(h, tc.upload, strings.NewReader("x"), 1, "")
			if err != nil {
				t.Fatalf("UploadFileChunked: %v", err)
			}
			cleanupFile(t, client, h, file.UUID)

			if file.Name != tc.wantName || file.Extension != tc.wantExtension {
				t.Errorf("stored as name=%q extension=%q, want name=%q extension=%q", file.Name, file.Extension, tc.wantName, tc.wantExtension)
			}
		})
	}
}

func TestUploadDuplicateNameIsDeduplicated(t *testing.T) {
	t.Parallel()
	client, h := uploadUser(t)

	upload := uniqueName("dup") + ".txt"
	first, err := client.UploadFileChunked(h, upload, strings.NewReader("one"), 3, "")
	if err != nil {
		t.Fatalf("first upload: %v", err)
	}
	cleanupFile(t, client, h, first.UUID)
	second, err := client.UploadFileChunked(h, upload, strings.NewReader("two"), 3, "")
	if err != nil {
		t.Fatalf("second upload: %v", err)
	}
	cleanupFile(t, client, h, second.UUID)

	if first.Name == second.Name {
		t.Errorf("both uploads stored as %q, want the second renamed", first.Name)
	}
	if got := string(downloadBytes(t, client, h, first.UUID)); got != "one" {
		t.Errorf("first file content = %q, want one", got)
	}
	if got := string(downloadBytes(t, client, h, second.UUID)); got != "two" {
		t.Errorf("second file content = %q, want two", got)
	}
}

func TestUploadIntoFolder(t *testing.T) {
	t.Parallel()
	client, h := uploadUser(t)

	folderName := uniqueName("upfolder")
	if err := client.CreateFolder(h, folderName, ""); err != nil {
		t.Fatalf("CreateFolder: %v", err)
	}
	folder := findItem(listRoot(t, client, h), "folder", folderName)
	if folder == nil {
		t.Fatalf("folder %q not found", folderName)
	}
	cleanupFolder(t, client, h, folder.UUID)

	name := uniqueName("child") + ".txt"
	file, err := client.UploadFileChunked(h, name, strings.NewReader("in a folder"), int64(len("in a folder")), folder.UUID)
	if err != nil {
		t.Fatalf("UploadFileChunked: %v", err)
	}
	cleanupFile(t, client, h, file.UUID)

	contents, err := client.ListFolderContents(h, folder.UUID, sdk.ListOptions{Page: 1, Limit: 200})
	if err != nil {
		t.Fatalf("ListFolderContents: %v", err)
	}
	if findItem(contents.Items, "file", name) == nil {
		t.Errorf("uploaded file not listed inside the target folder: %+v", contents.Items)
	}
	if findItem(listRoot(t, client, h), "file", name) != nil {
		t.Errorf("uploaded file leaked into the root listing")
	}
}

// CompleteUpload re-checks access: a share revoked while the upload was in
// flight must stop it from landing in the owner's drive.
func TestCompleteUploadAfterShareRevoked(t *testing.T) {
	t.Parallel()
	f := newShareFixture(t, "editor")

	data := []byte("revoked mid upload")
	size := int64(len(data))
	session := initUpload(t, f.client, f.bob, uniqueName("revoked")+".txt", size, f.folderID)
	if _, err := f.client.UploadChunk(f.bob, session.UploadID, 0, size, size, bytes.NewReader(data)); err != nil {
		t.Fatalf("UploadChunk: %v", err)
	}

	if err := f.client.DeleteUserShare(f.alice, f.shareID); err != nil {
		t.Fatalf("revoke share: %v", err)
	}

	_, err := f.client.CompleteUpload(f.bob, session.UploadID)
	wantStatus(t, "complete after revoke", err, http.StatusNotFound)
}

// A viewer downgrade between init and complete is refused with 403 rather
// than 404, since the folder is still visible to them.
func TestCompleteUploadAfterDowngradeToViewer(t *testing.T) {
	t.Parallel()
	f := newShareFixture(t, "editor")

	data := []byte("downgraded mid upload")
	size := int64(len(data))
	session := initUpload(t, f.client, f.bob, uniqueName("downgraded")+".txt", size, f.folderID)
	if _, err := f.client.UploadChunk(f.bob, session.UploadID, 0, size, size, bytes.NewReader(data)); err != nil {
		t.Fatalf("UploadChunk: %v", err)
	}

	if err := f.client.UpdateUserShare(f.alice, f.shareID, sdk.UpdateUserShareRequest{Role: "viewer"}); err != nil {
		t.Fatalf("downgrade share: %v", err)
	}

	_, err := f.client.CompleteUpload(f.bob, session.UploadID)
	wantStatus(t, "complete after downgrade", err, http.StatusForbidden)
}

// The upload session sweeper purges sessions that stopped receiving chunks.
// Its default retention is 48h, so this only runs against a server started
// with a short UPLOAD_SESSION_RETENTION (e.g. 3s) and UPLOAD_SESSION_SWEEP_INTERVAL
// (e.g. 1s), signalled by AVENUE_TEST_UPLOAD_SWEEP=1. Don't run the rest of the
// suite against such a server: it would reap other tests' sessions mid-upload.
func TestUploadSessionSweeperRemovesAbandonedSession(t *testing.T) {
	t.Parallel()
	if getenv("AVENUE_TEST_UPLOAD_SWEEP", "") != "1" {
		t.Skip("skipping: set AVENUE_TEST_UPLOAD_SWEEP=1 against a server with a short UPLOAD_SESSION_RETENTION")
	}
	client, h := uploadUser(t)

	session := initUpload(t, client, h, uniqueName("abandoned")+".bin", 10, "")
	if _, err := client.GetUploadStatus(h, session.UploadID); err != nil {
		t.Fatalf("GetUploadStatus right after init: %v", err)
	}

	deadline := time.Now().Add(sweepTimeout)
	for {
		_, err := client.GetUploadStatus(h, session.UploadID)
		if err != nil {
			wantStatus(t, "status of swept session", err, http.StatusNotFound)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for the sweeper to remove the abandoned upload session", sweepTimeout)
		}
		time.Sleep(sweepPoll)
	}
}

// Quota is enforced when the upload starts, against the remaining space, and
// usage only grows once the upload completes. Needs an admin to set the
// quota, so it skips unless the admin account can log in.
func TestInitUploadEnforcesQuota(t *testing.T) {
	t.Parallel()
	client, h, _ := authedUser(t)

	login, err := client.Login(http.Header{}, sdk.LoginRequest{
		Email:    getenv("AVENUE_TEST_ADMIN_EMAIL", "root@gmail.com"),
		Password: getenv("AVENUE_TEST_ADMIN_PASSWORD", "password"),
	})
	if err != nil {
		t.Skipf("skipping: could not log in as admin to set a quota: %v", err)
	}
	adminH := authHeader(login.SessionID)
	logoutOnCleanup(t, client, adminH)

	profile, err := client.GetProfile(h)
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	const quota = int64(10)
	quotaValue := quota
	update := sdk.UpdateProfileRequest{ID: profile.ID, FirstName: &profile.FirstName, LastName: &profile.LastName, Quota: &quotaValue}
	if _, err := client.UpdateProfileByID(adminH, strconv.FormatInt(profile.ID, 10), update); err != nil {
		t.Skipf("skipping: admin could not set the user's quota: %v", err)
	}

	_, err = client.InitUpload(h, sdk.InitUploadRequest{Name: "too-big.bin", Size: quota + 1})
	wantStatus(t, "init larger than the quota", err, http.StatusRequestEntityTooLarge)

	// A session that is only started does not use up quota.
	pending := initUpload(t, client, h, uniqueName("quota-pending")+".bin", quota, "")
	if err := client.CancelUpload(h, pending.UploadID); err != nil {
		t.Fatalf("CancelUpload: %v", err)
	}

	file, err := client.UploadFileChunked(h, uniqueName("quota-fill")+".bin", bytes.NewReader(testData(quota)), quota, "")
	if err != nil {
		t.Fatalf("upload that exactly fills the quota: %v", err)
	}
	cleanupFile(t, client, h, file.UUID)

	_, err = client.InitUpload(h, sdk.InitUploadRequest{Name: "one-more.bin", Size: 1})
	wantStatus(t, "init once the quota is full", err, http.StatusUnprocessableEntity)
}
