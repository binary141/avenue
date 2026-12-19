package apitests

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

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

// mustCopy copies the items into parent and registers the new top-level copies
// for cleanup.
func mustCopy(t *testing.T, client *sdk.Client, h http.Header, req sdk.BulkCopyRequest) sdk.BulkCopyResponse {
	t.Helper()

	resp, err := client.BulkCopy(h, req)
	if err != nil {
		t.Fatalf("BulkCopy: %v", err)
	}
	for _, id := range resp.FileIDs {
		cleanupFile(t, client, h, id)
	}
	for _, id := range resp.FolderIDs {
		cleanupFolder(t, client, h, id)
	}
	return resp
}

func TestCopyFile(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	dest := mustCreateFolder(t, client, h, uniqueName("copy-dest"), "")
	name := uniqueName("copy-file") + ".txt"
	file := mustUploadChunked(t, client, h, name, "original contents", "")

	resp := mustCopy(t, client, h, sdk.BulkCopyRequest{FileIDs: []string{file.UUID}, Parent: dest})
	if len(resp.FileIDs) != 1 || len(resp.FolderIDs) != 0 {
		t.Fatalf("copy response = %+v, want one file id and no folder ids", resp)
	}
	if resp.FileIDs[0] == file.UUID {
		t.Fatalf("the copy reuses the original's id %s", file.UUID)
	}

	if got := itemNames(t, client, h, dest, "file"); !slices.Equal(got, []string{name}) {
		t.Fatalf("files in destination = %v, want [%s]", got, name)
	}
	if got := downloadString(t, client, h, resp.FileIDs[0]); got != "original contents" {
		t.Fatalf("copy contents = %q, want the original's", got)
	}
	if got := downloadString(t, client, h, file.UUID); got != "original contents" {
		t.Fatalf("original contents after copy = %q, want them unchanged", got)
	}

	// The copy is independent of the original: it survives the original being
	// deleted for good.
	if err := client.DeleteFile(h, file.UUID); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if err := client.PurgeFile(h, file.UUID); err != nil {
		t.Fatalf("PurgeFile: %v", err)
	}
	if got := downloadString(t, client, h, resp.FileIDs[0]); got != "original contents" {
		t.Fatalf("copy contents after the original was purged = %q, want them intact", got)
	}
}

func TestCopyFileIntoItsOwnFolderKeepsBoth(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	base := uniqueName("dup")
	file := mustUploadChunked(t, client, h, base+".txt", "dup me", "")

	first := mustCopy(t, client, h, sdk.BulkCopyRequest{FileIDs: []string{file.UUID}})
	second := mustCopy(t, client, h, sdk.BulkCopyRequest{FileIDs: []string{file.UUID}})
	if len(first.FileIDs) != 1 || len(second.FileIDs) != 1 {
		t.Fatalf("copy responses = %+v and %+v, want one file id each", first, second)
	}

	root := listRoot(t, client, h)
	for _, want := range []string{base + ".txt", base + " (1).txt", base + " (2).txt"} {
		if findItem(root, "file", want) == nil {
			t.Errorf("root has no file %q after copying twice into the same folder", want)
		}
	}
}

func TestCopyFolderTree(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	dest := mustCreateFolder(t, client, h, uniqueName("copy-dest"), "")
	src := mustCreateFolder(t, client, h, uniqueName("copy-src"), "")
	srcName := findFolderName(t, client, h, "", src)
	sub := mustCreateFolder(t, client, h, "sub", src)
	mustCreateFolder(t, client, h, "empty", src)
	mustUploadChunked(t, client, h, "top.txt", "top", src)
	mustUploadChunked(t, client, h, "deep.txt", "deep", sub)

	resp := mustCopy(t, client, h, sdk.BulkCopyRequest{FolderIDs: []string{src}, Parent: dest})
	if len(resp.FolderIDs) != 1 || len(resp.FileIDs) != 0 {
		t.Fatalf("copy response = %+v, want one folder id and no file ids", resp)
	}
	copyID := resp.FolderIDs[0]
	if copyID == src {
		t.Fatalf("the copy reuses the original's id %s", src)
	}

	if got := itemNames(t, client, h, dest, "folder"); !slices.Equal(got, []string{srcName}) {
		t.Fatalf("folders in destination = %v, want [%s]", got, srcName)
	}
	if got := itemNames(t, client, h, copyID, "folder"); !slices.Equal(got, []string{"empty", "sub"}) {
		t.Fatalf("subfolders of the copy = %v, want [empty sub]", got)
	}
	topFiles := listFolder(t, client, h, copyID).Items
	top := findItem(topFiles, "file", "top.txt")
	if top == nil {
		t.Fatalf("copy has no top.txt, items = %+v", topFiles)
	}
	if got := downloadString(t, client, h, top.UUID); got != "top" {
		t.Fatalf("top.txt in the copy = %q, want %q", got, "top")
	}

	copiedSub := findItem(topFiles, "folder", "sub")
	if copiedSub == nil || copiedSub.UUID == sub {
		t.Fatalf("copy's sub folder = %+v, want a new folder distinct from the original %s", copiedSub, sub)
	}
	deep := findItem(listFolder(t, client, h, copiedSub.UUID).Items, "file", "deep.txt")
	if deep == nil {
		t.Fatalf("copy has no sub/deep.txt")
	}
	if got := downloadString(t, client, h, deep.UUID); got != "deep" {
		t.Fatalf("sub/deep.txt in the copy = %q, want %q", got, "deep")
	}

	// Trashing the original must leave the copy alone.
	if _, err := client.DeleteFolder(h, src); err != nil {
		t.Fatalf("DeleteFolder: %v", err)
	}
	if got := downloadString(t, client, h, deep.UUID); got != "deep" {
		t.Fatalf("copied deep.txt after the original was trashed = %q, want it intact", got)
	}
}

// findFolderName returns the name of the folder id inside parent.
func findFolderName(t *testing.T, client *sdk.Client, h http.Header, parent, id string) string {
	t.Helper()

	for _, item := range listFolder(t, client, h, parent).Items {
		if item.Type == "folder" && item.UUID == id {
			return item.Name
		}
	}
	t.Fatalf("folder %s not found in %q", id, parent)
	return ""
}

func TestCopyFolderKeepsBothNames(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	src := mustCreateFolder(t, client, h, uniqueName("copy-name"), "")
	srcName := findFolderName(t, client, h, "", src)

	mustCopy(t, client, h, sdk.BulkCopyRequest{FolderIDs: []string{src}})

	root := listRoot(t, client, h)
	if findItem(root, "folder", srcName) == nil || findItem(root, "folder", srcName+" (1)") == nil {
		t.Fatalf("root is missing %q or %q after copying a folder into its own parent", srcName, srcName+" (1)")
	}
}

func TestCopyFileAndFolderTogetherKeepsRequestOrder(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	dest := mustCreateFolder(t, client, h, uniqueName("copy-dest"), "")
	folderA := mustCreateFolder(t, client, h, uniqueName("copy-a"), "")
	folderB := mustCreateFolder(t, client, h, uniqueName("copy-b"), "")
	file1 := mustUploadChunked(t, client, h, uniqueName("one")+".txt", "1", "")
	file2 := mustUploadChunked(t, client, h, uniqueName("two")+".txt", "2", "")

	// The same id twice must not produce two copies.
	resp := mustCopy(t, client, h, sdk.BulkCopyRequest{
		FileIDs:   []string{file2.UUID, file1.UUID, file2.UUID},
		FolderIDs: []string{folderB, folderA},
		Parent:    dest,
	})
	if len(resp.FileIDs) != 2 || len(resp.FolderIDs) != 2 {
		t.Fatalf("copy response = %+v, want two file ids and two folder ids", resp)
	}

	if got := downloadString(t, client, h, resp.FileIDs[0]); got != "2" {
		t.Errorf("first copied file = %q, want the first requested file (%q)", got, "2")
	}
	if got := downloadString(t, client, h, resp.FileIDs[1]); got != "1" {
		t.Errorf("second copied file = %q, want the second requested file (%q)", got, "1")
	}

	contents := listFolder(t, client, h, dest).Items
	if got := len(contents); got != 4 {
		t.Fatalf("destination holds %d items, want 4 (2 files, 2 folders)", got)
	}
	nameB := findFolderName(t, client, h, "", folderB)
	if copied := findItem(contents, "folder", nameB); copied == nil || copied.UUID != resp.FolderIDs[0] {
		t.Errorf("first copied folder id = %s, want the copy of the first requested folder", resp.FolderIDs[0])
	}
}

func TestCopyFolderIntoItselfIsRefused(t *testing.T) {
	t.Parallel()
	client, alice, _, _ := sharedUsers(t)
	h := alice.h

	outer := mustCreateFolder(t, client, h, uniqueName("copy-outer"), "")
	inner := mustCreateFolder(t, client, h, "inner", outer)

	_, err := client.BulkCopy(h, sdk.BulkCopyRequest{FolderIDs: []string{outer}, Parent: outer})
	wantStatus(t, "copy a folder into itself", err, http.StatusUnprocessableEntity)

	_, err = client.BulkCopy(h, sdk.BulkCopyRequest{FolderIDs: []string{outer}, Parent: inner})
	wantStatus(t, "copy a folder into its own subfolder", err, http.StatusUnprocessableEntity)

	if got := itemNames(t, client, h, outer, "folder"); !slices.Equal(got, []string{"inner"}) {
		t.Fatalf("subfolders of the source after refused copies = %v, want only [inner]", got)
	}
}

func TestCopyValidation(t *testing.T) {
	t.Parallel()
	client, alice, bob, _ := sharedUsers(t)
	h := alice.h

	file := mustUploadChunked(t, client, h, uniqueName("valid")+".txt", "x", "")
	const unknownID = "00000000-0000-4000-8000-000000000000"

	_, err := client.BulkCopy(h, sdk.BulkCopyRequest{})
	wantStatus(t, "copy nothing", err, http.StatusBadRequest)

	_, err = client.BulkCopy(h, sdk.BulkCopyRequest{FileIDs: []string{"not-a-uuid"}})
	wantStatus(t, "copy a malformed id", err, http.StatusBadRequest)

	_, err = client.BulkCopy(h, sdk.BulkCopyRequest{FileIDs: []string{unknownID}})
	wantStatus(t, "copy an unknown file", err, http.StatusNotFound)

	_, err = client.BulkCopy(h, sdk.BulkCopyRequest{FolderIDs: []string{unknownID}})
	wantStatus(t, "copy an unknown folder", err, http.StatusNotFound)

	_, err = client.BulkCopy(h, sdk.BulkCopyRequest{FileIDs: []string{file.UUID}, Parent: unknownID})
	wantStatus(t, "copy into an unknown folder", err, http.StatusNotFound)

	// One bad id refuses the whole request; the good file isn't copied.
	dest := mustCreateFolder(t, client, h, uniqueName("copy-dest"), "")
	_, err = client.BulkCopy(h, sdk.BulkCopyRequest{FileIDs: []string{file.UUID, unknownID}, Parent: dest})
	wantStatus(t, "copy a mix of real and unknown files", err, http.StatusNotFound)
	if got := len(listFolder(t, client, h, dest).Items); got != 0 {
		t.Fatalf("destination holds %d items after a refused copy, want 0", got)
	}

	// Someone else's file looks like it doesn't exist.
	_, err = client.BulkCopy(bob.h, sdk.BulkCopyRequest{FileIDs: []string{file.UUID}})
	wantStatus(t, "copy a stranger's file", err, http.StatusNotFound)
}

func TestCopyOutOfAndIntoSharedFolders(t *testing.T) {
	t.Parallel()
	f := newShareFixture(t, "viewer")

	// A viewer can take a copy of what they can see into their own drive, and
	// the copy is theirs.
	resp := mustCopy(t, f.client, f.bob, sdk.BulkCopyRequest{FileIDs: []string{f.fileID}})
	if len(resp.FileIDs) != 1 {
		t.Fatalf("copy response = %+v, want one file id", resp)
	}
	if got := downloadString(t, f.client, f.bob, resp.FileIDs[0]); got != "alice's file" {
		t.Fatalf("bob's copy = %q, want alice's contents", got)
	}
	if got := downloadString(t, f.client, f.alice, f.fileID); got != "alice's file" {
		t.Fatalf("alice's original after bob's copy = %q, want it unchanged", got)
	}

	// Alice can't see bob's copy, and the copy isn't in her shared folder.
	if _, err := f.client.DownloadFile(f.alice, resp.FileIDs[0]); !isStatus(err, http.StatusNotFound) {
		t.Fatalf("alice downloading bob's copy: err = %v, want 404", err)
	}

	// A viewer can't put anything into the shared folder.
	_, err := f.client.BulkCopy(f.bob, sdk.BulkCopyRequest{FileIDs: resp.FileIDs, Parent: f.folderID})
	wantStatus(t, "viewer copying into the shared folder", err, http.StatusForbidden)

	// Someone with no access can't copy out of it at all.
	_, err = f.client.BulkCopy(f.carol, sdk.BulkCopyRequest{FileIDs: []string{f.fileID}})
	wantStatus(t, "stranger copying out of the shared folder", err, http.StatusNotFound)
}

func TestCopyIntoEditableSharedFolderBelongsToOwner(t *testing.T) {
	t.Parallel()
	f := newShareFixture(t, "editor")

	name := uniqueName("bobs") + ".txt"
	bobsFile := mustUploadChunked(t, f.client, f.bob, name, "from bob", "")

	// The copy lands in alice's drive, so she can read it.
	resp := mustCopy(t, f.client, f.bob, sdk.BulkCopyRequest{FileIDs: []string{bobsFile.UUID}, Parent: f.folderID})
	if len(resp.FileIDs) != 1 {
		t.Fatalf("copy response = %+v, want one file id", resp)
	}
	if got := downloadString(t, f.client, f.alice, resp.FileIDs[0]); got != "from bob" {
		t.Fatalf("alice reading the copy in her shared folder = %q, want %q", got, "from bob")
	}
}

func TestCopyIsRefusedOverQuota(t *testing.T) {
	t.Parallel()
	client, h, _ := authedUser(t)
	setQuota(t, client, h, 10)

	file := mustUploadChunked(t, client, h, uniqueName("quota")+".bin", "123456", "")

	_, err := client.BulkCopy(h, sdk.BulkCopyRequest{FileIDs: []string{file.UUID}})
	wantStatus(t, "copy that would pass the quota", err, http.StatusUnprocessableEntity)

	if got := len(itemNames(t, client, h, "", "file")); got != 1 {
		t.Fatalf("root holds %d files after a refused copy, want 1", got)
	}

	// Usage was untouched by the refused copy, so a smaller upload still fits.
	mustUploadChunked(t, client, h, uniqueName("fits")+".bin", "1234", "")
}

func TestCopyFolderRefusedOverQuotaCopiesNothing(t *testing.T) {
	t.Parallel()
	client, h, _ := authedUser(t)
	setQuota(t, client, h, 10)

	src := mustCreateFolder(t, client, h, uniqueName("quota-folder"), "")
	mustUploadChunked(t, client, h, "a.bin", strings.Repeat("a", 4), src)
	mustUploadChunked(t, client, h, "b.bin", strings.Repeat("b", 4), src)

	_, err := client.BulkCopy(h, sdk.BulkCopyRequest{FolderIDs: []string{src}})
	wantStatus(t, "copy of a folder that would pass the quota", err, http.StatusUnprocessableEntity)

	if got := len(itemNames(t, client, h, "", "folder")); got != 1 {
		t.Fatalf("root holds %d folders after a refused copy, want 1", got)
	}
}

func spaceUsed(t *testing.T, client *sdk.Client, h http.Header) int64 {
	t.Helper()

	profile, err := client.GetProfile(h)
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	return profile.SpaceUsed
}

// A copy takes real space, so it counts against the quota until it is purged.
func TestCopyCountsTowardsUsage(t *testing.T) {
	t.Parallel()
	client, h, _ := authedUser(t)

	src := mustCreateFolder(t, client, h, uniqueName("usage"), "")
	mustUploadChunked(t, client, h, "a.bin", strings.Repeat("a", 7), src)
	mustUploadChunked(t, client, h, "b.bin", strings.Repeat("b", 5), src)
	before := spaceUsed(t, client, h)
	if before != 12 {
		t.Fatalf("usage before copying = %d, want 12", before)
	}

	resp, err := client.BulkCopy(h, sdk.BulkCopyRequest{FolderIDs: []string{src}})
	if err != nil {
		t.Fatalf("BulkCopy: %v", err)
	}
	if got := spaceUsed(t, client, h); got != 24 {
		t.Fatalf("usage after copying 12 bytes = %d, want 24", got)
	}

	if _, err := client.DeleteFolder(h, resp.FolderIDs[0]); err != nil {
		t.Fatalf("DeleteFolder: %v", err)
	}
	if err := client.PurgeFolder(h, resp.FolderIDs[0]); err != nil {
		t.Fatalf("PurgeFolder: %v", err)
	}
	if got := spaceUsed(t, client, h); got != 12 {
		t.Fatalf("usage after purging the copy = %d, want 12", got)
	}
}
