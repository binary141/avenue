package sdk

import "net/http"

// Caps on the lists in V1StorageResponse. Groups past the cap aren't listed;
// the client can show what's left of Active as "other".
const (
	StorageMaxTypes        = 20
	StorageMaxFolders      = 20
	StorageMaxLargestFiles = 10
)

// StorageUsage is how many files a group holds and their total size.
type StorageUsage struct {
	FileCount int64 `json:"fileCount"`
	Bytes     int64 `json:"bytes"`
}

// StorageTypeUsage is the usage of the files with one extension. Extension is
// lowercase without the dot, and "" for files that have none.
type StorageTypeUsage struct {
	Extension string `json:"extension"`
	StorageUsage
}

// StorageFolderUsage is the usage of one folder in the root of the drive,
// counting everything inside it.
type StorageFolderUsage struct {
	FolderID string `json:"folderId"`
	Name     string `json:"name"`
	StorageUsage
}

// StorageFile is a file in the largest-files list. Parent is its folder's
// UUID and FolderName that folder's name, both "" for a file in the root.
type StorageFile struct {
	File
	FolderName string `json:"folder_name"`
}

// V1StorageResponse breaks down the storage the caller's drive uses. Every
// file the drive owns counts, including files other users uploaded into its
// shared folders, since they count against its quota.
type V1StorageResponse struct {
	// Quota is the drive's quota in bytes, 0 for no limit.
	Quota int64 `json:"quota"`
	// Active is every file not in the trash, and Trash every file in it.
	// Trashed files count against the quota until they are purged.
	Active StorageUsage `json:"active"`
	Trash  StorageUsage `json:"trash"`
	// RootFiles is the files that sit directly in the root of the drive,
	// which ByFolder doesn't cover.
	RootFiles StorageUsage `json:"rootFiles"`
	// ByType groups the active files by extension, largest first, up to
	// StorageMaxTypes groups.
	ByType []StorageTypeUsage `json:"byType"`
	// ByFolder groups the active files by the root folder they are under,
	// largest first, up to StorageMaxFolders folders. Folders holding no
	// files are left out.
	ByFolder []StorageFolderUsage `json:"byFolder"`
	// LargestFiles is the largest active files, up to StorageMaxLargestFiles.
	LargestFiles []StorageFile `json:"largestFiles"`
}

// GetStorage returns a breakdown of the storage the caller's drive uses: by
// file type, by root folder, and its largest files.
func (c *Client) GetStorage(h http.Header) (V1StorageResponse, error) {
	var out V1StorageResponse
	err := c.request(h, http.MethodGet, "/v1/storage", nil, &out)
	return out, err
}
