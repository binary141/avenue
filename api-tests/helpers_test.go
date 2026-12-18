// Package apitests contains black-box integration tests for the Avenue HTTP
// API. They exercise a real, running server (and real database) over the
// network using the sdk.Client — the same client the CLI and any future
// tooling would use — rather than calling handlers/db functions directly.
//
// These tests need a live server to talk to. Bring one up with:
//
//	docker-compose up -d
//
// then run:
//
//	go test ./api-tests/... -v
//
// If no server is reachable at the configured base URL, every test skips
// itself (rather than failing) so `go test ./...` stays safe to run without
// one. See README.md in this directory for the full list of env vars.
package apitests

import (
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/binary141/avenue/sdk"
)

// uaPassword is the password every throwaway account is registered with.
const uaPassword = "Sup3rSecretPassw0rd!"

const (
	// authHeaderName and authScheme are how the server expects a session id to
	// be presented ("Authorization: Token <session id>").
	authHeaderName = "Authorization"
	authScheme     = "Token "
)

// authHeader builds the request header that authenticates as sessionID.
func authHeader(sessionID string) http.Header {
	return http.Header{authHeaderName: []string{authScheme + sessionID}}
}

// waitUntil polls cond every poll until it holds, failing the test if it
// doesn't within timeout.
func waitUntil(t *testing.T, timeout, poll time.Duration, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(poll)
	}
}

// isStatus reports whether err is an *sdk.APIError with the given status.
func isStatus(err error, status int) bool {
	var apiErr *sdk.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == status
}

// logout ends the session behind h, reporting failures on t. A 401 means the
// test already ended (or revoked) that session, which is what we want here.
func logout(t *testing.T, client *sdk.Client, h http.Header) {
	t.Helper()

	if _, err := client.Logout(h); err != nil && !isStatus(err, http.StatusUnauthorized) {
		t.Errorf("Logout (cleanup): %v", err)
	}
}

// logoutOnCleanup logs every session in hs out when the test finishes.
func logoutOnCleanup(t *testing.T, client *sdk.Client, hs ...http.Header) {
	t.Helper()

	t.Cleanup(func() {
		for _, h := range hs {
			logout(t, client, h)
		}
	})
}

// cleanupFile trashes and then permanently deletes a file when the test
// finishes. The test may already have trashed or purged the file, so a failed
// trash is only reported when the purge fails too (and a 404 purge, meaning it
// is already gone, is fine).
func cleanupFile(t *testing.T, client *sdk.Client, h http.Header, fileID string) {
	t.Helper()

	t.Cleanup(func() {
		deleteErr := client.DeleteFile(h, fileID)
		if err := client.PurgeFile(h, fileID); err != nil && !isStatus(err, http.StatusNotFound) {
			t.Errorf("PurgeFile %s (cleanup): %v (DeleteFile: %v)", fileID, err, deleteErr)
		}
	})
}

// cleanupFolder is cleanupFile for a folder and everything inside it.
func cleanupFolder(t *testing.T, client *sdk.Client, h http.Header, folderID string) {
	t.Helper()

	t.Cleanup(func() {
		_, deleteErr := client.DeleteFolder(h, folderID)
		if err := client.PurgeFolder(h, folderID); err != nil && !isStatus(err, http.StatusNotFound) {
			t.Errorf("PurgeFolder %s (cleanup): %v (DeleteFolder: %v)", folderID, err, deleteErr)
		}
	})
}

// cleanupUpload cancels an upload session when the test finishes. A 404 is
// tolerated because completing an upload removes its session.
func cleanupUpload(t *testing.T, client *sdk.Client, h http.Header, uploadID string) {
	t.Helper()

	t.Cleanup(func() {
		if err := client.CancelUpload(h, uploadID); err != nil && !isStatus(err, http.StatusNotFound) {
			t.Errorf("CancelUpload %s (cleanup): %v", uploadID, err)
		}
	})
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func baseURL() string {
	return getenv("AVENUE_TEST_BASE_URL", "http://localhost:8080")
}

// uniqueName returns a name unlikely to collide with anything already in the
// account being tested against (root/shared test accounts may accumulate
// leftovers across runs), so assertions can look for an exact name match
// without tripping over unrelated data.
func uniqueName(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), rand.Intn(1_000_000))
}

// testClient pings the configured server and skips the calling test if it's
// unreachable, so these tests don't fail (or hang) in environments without
// docker-compose running.
func testClient(t *testing.T) *sdk.Client {
	t.Helper()

	client := sdk.NewClient(baseURL())
	if _, err := client.Ping(http.Header{}); err != nil {
		t.Skipf("skipping: could not reach Avenue server at %s: %v", baseURL(), err)
	}
	return client
}

// authedClient returns a client plus the Authorization header for a logged
// in user, along with a t.Cleanup that logs the session out. It registers a
// fresh, randomly-named user for the run when the server has self
// registration enabled (as docker-compose's dev config does); otherwise it
// falls back to logging in with AVENUE_TEST_EMAIL / AVENUE_TEST_PASSWORD
// (defaulting to root@gmail.com / password, the APP_ENV=dev root defaults).
func authedClient(t *testing.T) (*sdk.Client, http.Header) {
	t.Helper()

	client, h, _ := authedUser(t)
	return client, h
}

// authedUser is authedClient that also returns the logged-in user's email,
// for tests that need to refer to the user (e.g. to share something with
// them). Call it more than once to get several distinct users, as long as the
// server has self registration enabled.
func authedUser(t *testing.T) (*sdk.Client, http.Header, string) {
	t.Helper()

	client, h, email := loginNewUser(t)
	logoutOnCleanup(t, client, h)
	return client, h, email
}

// loginNewUser is authedUser without the per-test logout, for users that are
// shared across several tests (see sharedUsers) and logged out once at the end
// of the run. By default the server rate limits logins per IP (20 a minute,
// see LOGIN_IP_MAX_ATTEMPTS), so a suite that logs in a fresh user in every
// test trips it unless the limit is raised.
func loginNewUser(t *testing.T) (*sdk.Client, http.Header, string) {
	t.Helper()

	client := testClient(t)

	meta, err := client.LoginMeta(http.Header{})
	if err != nil {
		t.Fatalf("LoginMeta: %v", err)
	}

	email := getenv("AVENUE_TEST_EMAIL", "")
	password := getenv("AVENUE_TEST_PASSWORD", "")

	if meta.RegistrationEnabled == "true" && email == "" {
		email = registerUser(t, client)
		password = uaPassword
	}

	if email == "" {
		email = "root@gmail.com"
	}
	if password == "" {
		password = "password"
	}

	login, err := client.Login(http.Header{}, sdk.LoginRequest{Email: email, Password: password})
	if err != nil {
		t.Skipf("skipping: could not log in as %s (set AVENUE_TEST_EMAIL/AVENUE_TEST_PASSWORD to match a real account): %v", email, err)
	}

	h := authHeader(login.SessionID)

	return client, h, email
}

// registerUser registers a throwaway account and returns its email.
func registerUser(t *testing.T, client *sdk.Client) string {
	t.Helper()

	email := uniqueName("apitest") + "@example.com"
	if _, err := client.Register(http.Header{}, sdk.RegisterRequest{
		Email:     email,
		Password:  uaPassword,
		FirstName: "API",
		LastName:  "Test",
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	return email
}

// findItem returns the item named name (of the given type) in items, or nil.
func findItem(items []sdk.FolderItem, itemType, name string) *sdk.FolderItem {
	for i := range items {
		if items[i].Type == itemType && items[i].Name == name {
			return &items[i]
		}
	}
	return nil
}

func listRoot(t *testing.T, client *sdk.Client, h http.Header) []sdk.FolderItem {
	t.Helper()
	return listFolder(t, client, h, "").Items
}

func listFolder(t *testing.T, client *sdk.Client, h http.Header, folderID string) sdk.V1FolderContentsResponse {
	t.Helper()

	contents, err := client.ListFolderContents(h, folderID, sdk.ListOptions{Page: 1, Limit: 200})
	if err != nil {
		t.Fatalf("ListFolderContents(%q): %v", folderID, err)
	}
	return contents
}

// mustCreateFolder creates a folder named name under parent ("" for the
// root), returns its id, and purges it when the test ends.
func mustCreateFolder(t *testing.T, client *sdk.Client, h http.Header, name, parent string) string {
	t.Helper()

	if err := client.CreateFolder(h, name, parent); err != nil {
		t.Fatalf("CreateFolder(%q): %v", name, err)
	}
	folder := findItem(listFolder(t, client, h, parent).Items, "folder", name)
	if folder == nil {
		t.Fatalf("created folder %q not found in %q", name, parent)
	}
	cleanupFolder(t, client, h, folder.UUID)
	return folder.UUID
}

// mustUpload uploads content in a single request.
func mustUpload(t *testing.T, client *sdk.Client, h http.Header, name, content, parent string) sdk.File {
	t.Helper()

	file, err := client.UploadFile(h, name, strings.NewReader(content), parent)
	if err != nil {
		t.Fatalf("UploadFile(%q): %v", name, err)
	}
	return file
}

// mustUploadChunked uploads content through an upload session and purges the
// file when the test ends. Unlike mustUpload it stores small bodies verbatim
// (see TestUploadSmallFileIsStoredVerbatim).
func mustUploadChunked(t *testing.T, client *sdk.Client, h http.Header, name, content, parent string) sdk.File {
	t.Helper()

	file, err := client.UploadFileChunked(h, name, strings.NewReader(content), int64(len(content)), parent)
	if err != nil {
		t.Fatalf("UploadFileChunked(%q): %v", name, err)
	}
	cleanupFile(t, client, h, file.UUID)
	return file
}

// readBody reads and closes resp's body.
func readBody(t *testing.T, resp *http.Response) []byte {
	t.Helper()

	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return body
}

// ptr returns a pointer to v, for optional request fields.
func ptr[T any](v T) *T { return &v }
