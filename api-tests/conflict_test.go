package apitests

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

// wantConflicts fails the test unless err is a 409 whose conflicts are exactly
// the given names (in any order), and returns them.
func wantConflicts(t *testing.T, what string, err error, names ...string) []sdk.ConflictItem {
	t.Helper()

	wantStatus(t, what, err, http.StatusConflict)
	var apiErr *sdk.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("%s: err = %v, want an *sdk.APIError", what, err)
	}

	got := make([]string, 0, len(apiErr.Conflicts))
	for _, c := range apiErr.Conflicts {
		got = append(got, c.Name)
	}
	slices.Sort(got)
	want := slices.Clone(names)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("%s: conflicts = %v, want %v", what, got, want)
	}
	return apiErr.Conflicts
}

// itemNames returns the names of the items of one type directly inside parent
// ("" for the root), sorted.
func itemNames(t *testing.T, client *sdk.Client, h http.Header, parent, itemType string) []string {
	t.Helper()

	var names []string
	for _, item := range listFolder(t, client, h, parent).Items {
		if item.Type == itemType {
			names = append(names, item.Name)
		}
	}
	slices.Sort(names)
	return names
}

// downloadString downloads a file and returns its contents.
func downloadString(t *testing.T, client *sdk.Client, h http.Header, fileID string) string {
	t.Helper()

	resp, err := client.DownloadFile(h, fileID)
	if err != nil {
		t.Fatalf("DownloadFile(%s): %v", fileID, err)
	}
	return string(readBody(t, resp))
}

// inTrash reports whether the user's trash lists an item with this id.
func inTrash(t *testing.T, client *sdk.Client, h http.Header, itemType, id string) bool {
	t.Helper()

	trash, err := client.ListTrash(h, sdk.ListOptions{Page: 1, Limit: 200})
	if err != nil {
		t.Fatalf("ListTrash: %v", err)
	}
	for _, item := range trash.Items {
		if item.Type == itemType && item.UUID == id {
			return true
		}
	}
	return false
}

// idOf returns the id of the item of one type named name inside parent.
func idOf(t *testing.T, client *sdk.Client, h http.Header, parent, itemType, name string) string {
	t.Helper()

	item := findItem(listFolder(t, client, h, parent).Items, itemType, name)
	if item == nil {
		t.Fatalf("no %s named %q in %q", itemType, name, parent)
	}
	return item.UUID
}

func TestCreateFolderRefusesATakenName(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	parent := mustCreateFolder(t, client, h, uniqueName("names"), "")
	other := mustCreateFolder(t, client, h, uniqueName("names-other"), "")
	mustCreateFolder(t, client, h, "docs", parent)

	err := client.CreateFolder(h, "docs", parent)
	wantConflicts(t, "create a folder with a taken name", err, "docs")

	// The same name is fine in another folder, and as a file next to the folder.
	if err := client.CreateFolder(h, "docs", other); err != nil {
		t.Fatalf("create the same name in another folder: %v", err)
	}
	mustUploadChunked(t, client, h, "docs", "a file called docs", parent)

	// A trashed folder doesn't hold its name.
	if _, err := client.DeleteFolder(h, idOf(t, client, h, parent, "folder", "docs")); err != nil {
		t.Fatalf("DeleteFolder: %v", err)
	}
	if err := client.CreateFolder(h, "docs", parent); err != nil {
		t.Fatalf("create a folder with the name of a trashed one: %v", err)
	}

	if got := itemNames(t, client, h, parent, "folder"); !slices.Equal(got, []string{"docs"}) {
		t.Fatalf("folders in parent = %v, want exactly one docs", got)
	}
}

func TestRenameRefusesATakenName(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	parent := mustCreateFolder(t, client, h, uniqueName("rename"), "")
	a := mustUploadChunked(t, client, h, "a.txt", "a", parent)
	mustUploadChunked(t, client, h, "b.txt", "b", parent)
	mustCreateFolder(t, client, h, "one", parent)
	two := mustCreateFolder(t, client, h, "two", parent)

	wantConflicts(t, "rename a file to a taken name", client.UpdateFileName(h, a.UUID, "b.txt"), "b.txt")
	wantConflicts(t, "rename a folder to a taken name", client.UpdateFolderName(h, two, "one"), "one")

	// Its own name, another case of it, and a name only a file of the other
	// kind has are all free.
	if err := client.UpdateFileName(h, a.UUID, "a.txt"); err != nil {
		t.Errorf("rename a file to its own name: %v", err)
	}
	if err := client.UpdateFileName(h, a.UUID, "A.txt"); err != nil {
		t.Errorf("rename a file to another case of its name: %v", err)
	}
	if err := client.UpdateFolderName(h, two, "b.txt"); err != nil {
		t.Errorf("rename a folder to the name of a file: %v", err)
	}
	if got := itemNames(t, client, h, parent, "file"); !slices.Equal(got, []string{"A.txt", "b.txt"}) {
		t.Fatalf("files after the renames = %v, want [A.txt b.txt]", got)
	}
}

// A move used to leave two items with the same name next to each other.
func TestMoveKeepsBothByDefault(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	src := mustCreateFolder(t, client, h, uniqueName("move-src"), "")
	dest := mustCreateFolder(t, client, h, uniqueName("move-dest"), "")
	moving := mustUploadChunked(t, client, h, "same.txt", "moving", src)
	mustUploadChunked(t, client, h, "same.txt", "existing", dest)
	mustCreateFolder(t, client, h, "dir", dest)
	movingDir := mustCreateFolder(t, client, h, "dir", src)

	if err := client.MoveFile(h, moving.UUID, dest); err != nil {
		t.Fatalf("MoveFile: %v", err)
	}
	if _, err := client.BulkMove(h, sdk.BulkMoveRequest{FolderIDs: []string{movingDir}, Parent: dest}); err != nil {
		t.Fatalf("BulkMove: %v", err)
	}

	if got := itemNames(t, client, h, dest, "file"); !slices.Equal(got, []string{"same (1).txt", "same.txt"}) {
		t.Fatalf("files in destination = %v, want [same (1).txt same.txt]", got)
	}
	if got := itemNames(t, client, h, dest, "folder"); !slices.Equal(got, []string{"dir", "dir (1)"}) {
		t.Fatalf("folders in destination = %v, want [dir dir (1)]", got)
	}
	if got := downloadString(t, client, h, idOf(t, client, h, dest, "file", "same (1).txt")); got != "moving" {
		t.Fatalf("the moved file = %q, want its own contents", got)
	}
}

func TestMoveFailRefusesAndChangesNothing(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	src := mustCreateFolder(t, client, h, uniqueName("move-src"), "")
	dest := mustCreateFolder(t, client, h, uniqueName("move-dest"), "")
	clash := mustUploadChunked(t, client, h, "clash.txt", "src", src)
	free := mustUploadChunked(t, client, h, "free.txt", "src", src)
	mustUploadChunked(t, client, h, "clash.txt", "dest", dest)

	_, err := client.BulkMove(h, sdk.BulkMoveRequest{FileIDs: []string{clash.UUID, free.UUID}, Parent: dest, Conflict: sdk.ConflictFail})
	conflicts := wantConflicts(t, "move with a clash under fail", err, "clash.txt")
	if conflicts[0].Type != "file" || conflicts[0].ID != clash.UUID {
		t.Fatalf("conflict = %+v, want the file %s being moved", conflicts[0], clash.UUID)
	}

	if got := itemNames(t, client, h, src, "file"); !slices.Equal(got, []string{"clash.txt", "free.txt"}) {
		t.Fatalf("source after the refused move = %v, want both files still there", got)
	}
	if got := itemNames(t, client, h, dest, "file"); !slices.Equal(got, []string{"clash.txt"}) {
		t.Fatalf("destination after the refused move = %v, want only its own file", got)
	}

	// Without a clash, fail moves everything.
	if _, err := client.BulkMove(h, sdk.BulkMoveRequest{FileIDs: []string{free.UUID}, Parent: dest, Conflict: sdk.ConflictFail}); err != nil {
		t.Fatalf("move without a clash under fail: %v", err)
	}
}

func TestMoveSkipLeavesTheClashingItemBehind(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	src := mustCreateFolder(t, client, h, uniqueName("move-src"), "")
	dest := mustCreateFolder(t, client, h, uniqueName("move-dest"), "")
	clash := mustUploadChunked(t, client, h, "clash.txt", "src", src)
	free := mustUploadChunked(t, client, h, "free.txt", "src", src)
	mustUploadChunked(t, client, h, "clash.txt", "dest", dest)

	resp, err := client.BulkMove(h, sdk.BulkMoveRequest{FileIDs: []string{clash.UUID, free.UUID}, Parent: dest, Conflict: sdk.ConflictSkip})
	if err != nil {
		t.Fatalf("BulkMove: %v", err)
	}
	if len(resp.Skipped) != 1 || resp.Skipped[0].ID != clash.UUID || resp.Skipped[0].Name != "clash.txt" {
		t.Fatalf("skipped = %+v, want just clash.txt (%s)", resp.Skipped, clash.UUID)
	}

	if got := itemNames(t, client, h, src, "file"); !slices.Equal(got, []string{"clash.txt"}) {
		t.Fatalf("source after the move = %v, want only the skipped file", got)
	}
	if got := itemNames(t, client, h, dest, "file"); !slices.Equal(got, []string{"clash.txt", "free.txt"}) {
		t.Fatalf("destination after the move = %v, want its own file and the one that moved", got)
	}
	if got := downloadString(t, client, h, idOf(t, client, h, dest, "file", "clash.txt")); got != "dest" {
		t.Fatalf("clash.txt in the destination = %q, want its own contents", got)
	}
}

func TestMoveReplaceTrashesTheExistingItem(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	src := mustCreateFolder(t, client, h, uniqueName("move-src"), "")
	dest := mustCreateFolder(t, client, h, uniqueName("move-dest"), "")
	moving := mustUploadChunked(t, client, h, "doc.txt", "new", src)
	old := mustUploadChunked(t, client, h, "doc.txt", "old", dest)
	movingDir := mustCreateFolder(t, client, h, "dir", src)
	oldDir := mustCreateFolder(t, client, h, "dir", dest)
	mustUploadChunked(t, client, h, "inside.txt", "inside", oldDir)

	resp, err := client.BulkMove(h, sdk.BulkMoveRequest{
		FileIDs: []string{moving.UUID}, FolderIDs: []string{movingDir}, Parent: dest, Conflict: sdk.ConflictReplace,
	})
	if err != nil {
		t.Fatalf("BulkMove: %v", err)
	}
	if len(resp.Skipped) != 0 {
		t.Fatalf("skipped = %+v, want nothing", resp.Skipped)
	}

	if got := itemNames(t, client, h, dest, "file"); !slices.Equal(got, []string{"doc.txt"}) {
		t.Fatalf("files in destination = %v, want a single doc.txt", got)
	}
	if got := idOf(t, client, h, dest, "file", "doc.txt"); got != moving.UUID {
		t.Fatalf("doc.txt in the destination is %s, want the moved file %s", got, moving.UUID)
	}
	if got := idOf(t, client, h, dest, "folder", "dir"); got != movingDir {
		t.Fatalf("dir in the destination is %s, want the moved folder %s", got, movingDir)
	}
	if !inTrash(t, client, h, "file", old.UUID) || !inTrash(t, client, h, "folder", oldDir) {
		t.Fatalf("the replaced file and folder aren't both in the trash")
	}

	// A replaced item is recoverable.
	if err := client.RestoreFile(h, old.UUID); err != nil {
		t.Fatalf("RestoreFile: %v", err)
	}
	if got := downloadString(t, client, h, old.UUID); got != "old" {
		t.Fatalf("restored file = %q, want its old contents", got)
	}
}

// Replacing a folder that holds the item being moved must not take the item
// along into the trash.
func TestMoveReplaceKeepsAnItemInsideTheReplacedFolder(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	dest := mustCreateFolder(t, client, h, uniqueName("move-dest"), "")
	outer := mustCreateFolder(t, client, h, "n", dest)
	inner := mustCreateFolder(t, client, h, "n", outer)
	mustUploadChunked(t, client, h, "keep.txt", "keep me", inner)

	if _, err := client.BulkMove(h, sdk.BulkMoveRequest{FolderIDs: []string{inner}, Parent: dest, Conflict: sdk.ConflictReplace}); err != nil {
		t.Fatalf("BulkMove: %v", err)
	}

	if got := idOf(t, client, h, dest, "folder", "n"); got != inner {
		t.Fatalf("n in the destination is %s, want the moved folder %s", got, inner)
	}
	if got := downloadString(t, client, h, idOf(t, client, h, inner, "file", "keep.txt")); got != "keep me" {
		t.Fatalf("keep.txt in the moved folder = %q, want it intact", got)
	}
	if !inTrash(t, client, h, "folder", outer) {
		t.Fatalf("the replaced folder %s isn't in the trash", outer)
	}
}

// An item that is already where it is being moved doesn't clash with itself.
func TestMoveIntoItsOwnFolderIsNotAConflict(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	folder := mustCreateFolder(t, client, h, uniqueName("move-same"), "")
	file := mustUploadChunked(t, client, h, "stay.txt", "stay", folder)

	resp, err := client.BulkMove(h, sdk.BulkMoveRequest{FileIDs: []string{file.UUID}, Parent: folder, Conflict: sdk.ConflictFail})
	if err != nil {
		t.Fatalf("BulkMove into its own folder under fail: %v", err)
	}
	if len(resp.Skipped) != 0 {
		t.Fatalf("skipped = %+v, want nothing", resp.Skipped)
	}
	if got := itemNames(t, client, h, folder, "file"); !slices.Equal(got, []string{"stay.txt"}) {
		t.Fatalf("files in the folder = %v, want [stay.txt]", got)
	}
}

func TestUploadConflictStrategies(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	folder := mustCreateFolder(t, client, h, uniqueName("upload"), "")
	existing := mustUploadChunked(t, client, h, "doc.txt", "old", folder)

	// The default keeps both.
	kept, err := client.UploadFile(h, "doc.txt", strings.NewReader("kept"), folder)
	if err != nil {
		t.Fatalf("UploadFile: %v", err)
	}
	cleanupFile(t, client, h, kept.UUID)
	if kept.Name != "doc (1).txt" {
		t.Fatalf("name of a clashing upload = %q, want %q", kept.Name, "doc (1).txt")
	}

	// fail is refused before the file is stored.
	_, err = client.UploadFileWithConflict(h, "doc.txt", strings.NewReader("refused"), folder, sdk.ConflictFail)
	wantConflicts(t, "upload under fail", err, "doc.txt")
	if got := itemNames(t, client, h, folder, "file"); !slices.Equal(got, []string{"doc (1).txt", "doc.txt"}) {
		t.Fatalf("files after the refused upload = %v, want no new file", got)
	}

	// replace takes the name and trashes the old file.
	replacement, err := client.UploadFileWithConflict(h, "doc.txt", strings.NewReader("replacement"), folder, sdk.ConflictReplace)
	if err != nil {
		t.Fatalf("UploadFileWithConflict(replace): %v", err)
	}
	cleanupFile(t, client, h, replacement.UUID)
	if replacement.Name != "doc.txt" {
		t.Fatalf("name of the replacing upload = %q, want %q", replacement.Name, "doc.txt")
	}
	if got := idOf(t, client, h, folder, "file", "doc.txt"); got != replacement.UUID {
		t.Fatalf("doc.txt is %s, want the replacement %s", got, replacement.UUID)
	}
	if !inTrash(t, client, h, "file", existing.UUID) {
		t.Fatalf("the replaced file isn't in the trash")
	}

	// With nothing to replace, replace and fail simply upload.
	for _, strategy := range []sdk.ConflictStrategy{sdk.ConflictReplace, sdk.ConflictFail} {
		name := uniqueName(string(strategy)) + ".txt"
		file, err := client.UploadFileWithConflict(h, name, strings.NewReader("fresh"), folder, strategy)
		if err != nil {
			t.Fatalf("UploadFileWithConflict(%s) without a clash: %v", strategy, err)
		}
		cleanupFile(t, client, h, file.UUID)
		if file.Name != name {
			t.Errorf("name under %s without a clash = %q, want %q", strategy, file.Name, name)
		}
	}

	// A single upload has nothing to skip.
	_, err = client.UploadFileWithConflict(h, "doc.txt", strings.NewReader("x"), folder, sdk.ConflictSkip)
	wantStatus(t, "upload under skip", err, http.StatusBadRequest)
}

// A refused replace must leave the file it would have replaced alone.
func TestUploadReplaceOverQuotaKeepsTheExistingFile(t *testing.T) {
	t.Parallel()
	client, h, _ := authedUser(t)
	setQuota(t, client, h, 10)

	folder := mustCreateFolder(t, client, h, "f", "")
	existing := mustUploadChunked(t, client, h, "doc.txt", "12345", folder)

	_, err := client.UploadFileWithConflict(h, "doc.txt", strings.NewReader("1234567890123"), folder, sdk.ConflictReplace)
	if err == nil {
		t.Fatalf("a replacing upload over the quota was accepted")
	}

	if inTrash(t, client, h, "file", existing.UUID) {
		t.Fatalf("the existing file was trashed by an upload that failed")
	}
	if got := downloadString(t, client, h, existing.UUID); got != "12345" {
		t.Fatalf("existing file = %q, want it unchanged", got)
	}
}

// sendChunked runs the three steps of a chunked upload by hand, so a test can
// act between them.
func sendChunked(t *testing.T, client *sdk.Client, h http.Header, name, content, parent string, conflict sdk.ConflictStrategy) (string, error) {
	t.Helper()

	session, err := client.InitUpload(h, sdk.InitUploadRequest{Name: name, Size: int64(len(content)), Parent: parent, Conflict: conflict})
	if err != nil {
		return "", err
	}
	cleanupUpload(t, client, h, session.UploadID)

	if _, err := client.UploadChunk(h, session.UploadID, 0, int64(len(content)), int64(len(content)), bytes.NewReader([]byte(content))); err != nil {
		t.Fatalf("UploadChunk: %v", err)
	}
	return session.UploadID, nil
}

func TestChunkedUploadConflictStrategies(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	folder := mustCreateFolder(t, client, h, uniqueName("chunked"), "")
	existing := mustUploadChunked(t, client, h, "doc.txt", "old", folder)

	// fail is reported at init, before any data is sent.
	_, err := client.InitUpload(h, sdk.InitUploadRequest{Name: "doc.txt", Size: 3, Parent: folder, Conflict: sdk.ConflictFail})
	wantConflicts(t, "init under fail", err, "doc.txt")

	// A single upload has nothing to skip.
	_, err = client.InitUpload(h, sdk.InitUploadRequest{Name: "doc.txt", Size: 3, Parent: folder, Conflict: sdk.ConflictSkip})
	wantStatus(t, "init under skip", err, http.StatusBadRequest)

	// replace takes effect when the upload completes.
	id, err := sendChunked(t, client, h, "doc.txt", "replacement", folder, sdk.ConflictReplace)
	if err != nil {
		t.Fatalf("init under replace: %v", err)
	}
	if got := itemNames(t, client, h, folder, "file"); !slices.Equal(got, []string{"doc.txt"}) || inTrash(t, client, h, "file", existing.UUID) {
		t.Fatalf("an unfinished replacing upload already changed the folder: files %v", got)
	}
	file, err := client.CompleteUpload(h, id)
	if err != nil {
		t.Fatalf("CompleteUpload: %v", err)
	}
	cleanupFile(t, client, h, file.UUID)
	if file.Name != "doc.txt" || idOf(t, client, h, folder, "file", "doc.txt") != file.UUID {
		t.Fatalf("completed file = %+v, want it to hold the name doc.txt", file)
	}
	if !inTrash(t, client, h, "file", existing.UUID) {
		t.Fatalf("the replaced file isn't in the trash")
	}
}

// Under fail the name is checked again when the upload completes, since it can
// be taken in the meantime. The upload then waits for the name to be freed.
func TestChunkedUploadFailRechecksOnComplete(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	folder := mustCreateFolder(t, client, h, uniqueName("chunked-fail"), "")

	id, err := sendChunked(t, client, h, "doc.txt", "mine", folder, sdk.ConflictFail)
	if err != nil {
		t.Fatalf("init under fail with the name free: %v", err)
	}
	taker := mustUploadChunked(t, client, h, "doc.txt", "theirs", folder)

	_, err = client.CompleteUpload(h, id)
	wantConflicts(t, "complete once the name was taken", err, "doc.txt")

	if err := client.DeleteFile(h, taker.UUID); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	file, err := client.CompleteUpload(h, id)
	if err != nil {
		t.Fatalf("CompleteUpload once the name was free again: %v", err)
	}
	cleanupFile(t, client, h, file.UUID)
	if file.Name != "doc.txt" {
		t.Fatalf("completed file = %q, want doc.txt", file.Name)
	}
}

func TestEditorCanReplaceInASharedFolderButViewerCannot(t *testing.T) {
	t.Parallel()
	editor := newShareFixture(t, "editor")

	name := uniqueName("clash") + ".txt"
	old := mustUploadChunked(t, editor.client, editor.alice, name, "alice's", editor.folderID)

	// The editor may delete things in the folder, so they may replace them.
	id, err := sendChunked(t, editor.client, editor.bob, name, "bob's", editor.folderID, sdk.ConflictReplace)
	if err != nil {
		t.Fatalf("editor init under replace: %v", err)
	}
	file, err := editor.client.CompleteUpload(editor.bob, id)
	if err != nil {
		t.Fatalf("editor CompleteUpload under replace: %v", err)
	}
	cleanupFile(t, editor.client, editor.alice, file.UUID)

	if got := idOf(t, editor.client, editor.alice, editor.folderID, "file", name); got != file.UUID {
		t.Fatalf("%s in the shared folder is %s, want the editor's upload %s", name, got, file.UUID)
	}
	if !inTrash(t, editor.client, editor.alice, "file", old.UUID) {
		t.Fatalf("alice's replaced file isn't in her trash")
	}

	// A viewer can't put anything in the folder, replacing or not.
	viewer := newShareFixture(t, "viewer")
	_, err = viewer.client.InitUpload(viewer.bob, sdk.InitUploadRequest{Name: "x.txt", Size: 1, Parent: viewer.folderID, Conflict: sdk.ConflictReplace})
	wantStatus(t, "viewer uploading with replace", err, http.StatusForbidden)
}
