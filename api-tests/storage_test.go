package apitests

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

// TestStorageBreakdown builds a drive with a known layout and checks every
// part of the storage summary against it. Both users are fresh, so their
// drives hold exactly what the test puts there.
func TestStorageBreakdown(t *testing.T) {
	t.Parallel()
	client, owner, _ := authedUser(t)
	_, editor, editorEmail := authedUser(t)

	photos := mustCreateFolder(t, client, owner, uniqueName("photos"), "")
	trip := mustCreateFolder(t, client, owner, "trip", photos)
	docs := mustCreateFolder(t, client, owner, uniqueName("docs"), "")

	mustUploadChunked(t, client, owner, "root.txt", strings.Repeat("r", 10), "")
	mustUploadChunked(t, client, owner, "big.jpg", strings.Repeat("b", 100), trip)
	mustUploadChunked(t, client, owner, "cover.jpg", strings.Repeat("c", 50), photos)
	mustUploadChunked(t, client, owner, "report.pdf", strings.Repeat("d", 30), docs)
	trashed := mustUploadChunked(t, client, owner, "old.txt", strings.Repeat("o", 7), "")
	if err := client.DeleteFile(owner, trashed.UUID); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}

	// A file another user uploads into the owner's shared folder counts
	// against the owner's drive, not the uploader's.
	if _, err := client.CreateFolderUserShare(owner, docs, sdk.CreateUserShareRequest{Email: editorEmail, Role: sdk.UserShareRoleEditor}); err != nil {
		t.Fatalf("CreateFolderUserShare: %v", err)
	}
	mustUploadChunked(t, client, editor, "notes.bin", strings.Repeat("n", 20), docs)

	got, err := client.GetStorage(owner)
	if err != nil {
		t.Fatalf("GetStorage: %v", err)
	}

	t.Run("totals", func(t *testing.T) {
		t.Parallel()
		if want := (sdk.StorageUsage{FileCount: 5, Bytes: 210}); got.Active != want {
			t.Errorf("Active = %+v, want %+v", got.Active, want)
		}
		if want := (sdk.StorageUsage{FileCount: 1, Bytes: 7}); got.Trash != want {
			t.Errorf("Trash = %+v, want %+v", got.Trash, want)
		}
		if want := (sdk.StorageUsage{FileCount: 1, Bytes: 10}); got.RootFiles != want {
			t.Errorf("RootFiles = %+v, want %+v", got.RootFiles, want)
		}
	})

	t.Run("by type", func(t *testing.T) {
		t.Parallel()
		want := []sdk.StorageTypeUsage{
			{Extension: "jpg", StorageUsage: sdk.StorageUsage{FileCount: 2, Bytes: 150}},
			{Extension: "pdf", StorageUsage: sdk.StorageUsage{FileCount: 1, Bytes: 30}},
			{Extension: "bin", StorageUsage: sdk.StorageUsage{FileCount: 1, Bytes: 20}},
			{Extension: "txt", StorageUsage: sdk.StorageUsage{FileCount: 1, Bytes: 10}},
		}
		if fmt.Sprint(got.ByType) != fmt.Sprint(want) {
			t.Errorf("ByType = %+v, want %+v", got.ByType, want)
		}
	})

	t.Run("by folder", func(t *testing.T) {
		t.Parallel()
		if len(got.ByFolder) != 2 {
			t.Fatalf("ByFolder has %d entries, want 2: %+v", len(got.ByFolder), got.ByFolder)
		}
		// Photos counts the file in its subfolder too.
		if f := got.ByFolder[0]; f.FolderID != photos || f.FileCount != 2 || f.Bytes != 150 {
			t.Errorf("ByFolder[0] = %+v, want photos (%s) with 2 files, 150 bytes", f, photos)
		}
		if f := got.ByFolder[1]; f.FolderID != docs || f.FileCount != 2 || f.Bytes != 50 {
			t.Errorf("ByFolder[1] = %+v, want docs (%s) with 2 files, 50 bytes", f, docs)
		}
	})

	t.Run("largest files", func(t *testing.T) {
		t.Parallel()
		names := make([]string, 0, len(got.LargestFiles))
		for _, f := range got.LargestFiles {
			names = append(names, f.Name)
		}
		if want := "big.jpg,cover.jpg,report.pdf,notes.bin,root.txt"; strings.Join(names, ",") != want {
			t.Fatalf("LargestFiles = %s, want %s (trashed files left out)", strings.Join(names, ","), want)
		}
		if f := got.LargestFiles[0]; f.Parent != trip || f.FolderName != "trip" {
			t.Errorf("LargestFiles[0] is in %q (%s), want trip (%s)", f.FolderName, f.Parent, trip)
		}
		if f := got.LargestFiles[4]; f.Parent != "" || f.FolderName != "" {
			t.Errorf("root file reports folder %q (%s), want none", f.FolderName, f.Parent)
		}
	})

	t.Run("uploader is not charged", func(t *testing.T) {
		t.Parallel()
		mine, err := client.GetStorage(editor)
		if err != nil {
			t.Fatalf("GetStorage (editor): %v", err)
		}
		if mine.Active.FileCount != 0 || len(mine.LargestFiles) != 0 || len(mine.ByType) != 0 {
			t.Errorf("editor's storage = %+v, want empty", mine)
		}
	})
}

// TestStorageCapsTypeGroups checks that the type breakdown stops at
// sdk.StorageMaxTypes groups, keeping the largest.
func TestStorageCapsTypeGroups(t *testing.T) {
	t.Parallel()
	client, h := authedClient(t)

	for i := range sdk.StorageMaxTypes + 1 {
		// Sizes grow with i, so ext0 is the one left out.
		mustUploadChunked(t, client, h, fmt.Sprintf("f.ext%d", i), strings.Repeat("x", i+1), "")
	}

	got, err := client.GetStorage(h)
	if err != nil {
		t.Fatalf("GetStorage: %v", err)
	}
	if len(got.ByType) != sdk.StorageMaxTypes {
		t.Fatalf("ByType has %d groups, want %d", len(got.ByType), sdk.StorageMaxTypes)
	}
	for _, g := range got.ByType {
		if g.Extension == "ext0" {
			t.Errorf("smallest type ext0 listed; want the %d largest", sdk.StorageMaxTypes)
		}
	}
	if got.Active.FileCount != int64(sdk.StorageMaxTypes+1) {
		t.Errorf("Active.FileCount = %d, want %d (the cap only limits the groups)", got.Active.FileCount, sdk.StorageMaxTypes+1)
	}
	if len(got.LargestFiles) != sdk.StorageMaxLargestFiles {
		t.Errorf("LargestFiles has %d entries, want %d", len(got.LargestFiles), sdk.StorageMaxLargestFiles)
	}
}

func TestStorageRequiresSession(t *testing.T) {
	t.Parallel()
	client := testClient(t)

	if _, err := client.GetStorage(http.Header{}); !isStatus(err, http.StatusUnauthorized) {
		t.Errorf("GetStorage without a session: got %v, want 401", err)
	}
}
