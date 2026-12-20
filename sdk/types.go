package sdk

import "time"

// These mirror the JSON shapes returned by the db package's types
// (db.File, db.Folder, db.User, db.ShareLink, ...) so this package has no
// dependency on the server's db/sqlx internals.

type File struct {
	ID        int64      `json:"id"`
	UUID      string     `json:"uuid"`
	Name      string     `json:"name"`
	Extension string     `json:"extension"`
	MimeType  string     `json:"mimeType"`
	FileSize  int64      `json:"file_size"`
	Checksum  string     `json:"checksum,omitempty"`
	Parent    string     `json:"parent"`
	CreatedBy int64      `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

type Folder struct {
	ID        int64      `json:"id"`
	UUID      string     `json:"uuid"`
	Name      string     `json:"name"`
	ParentID  int64      `json:"parent_id"`
	OwnerID   int64      `json:"owner_id"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

// FolderItem is a single row from a unified folder+file listing query —
// used wherever folders and files must be paginated together as one
// deterministically-ordered set (drive listings, trash listings) instead of
// as two separately-paginated result sets. Type is either "folder" or
// "file"; fields that don't apply to a folder row (Extension, MimeType,
// Checksum, CreatedBy) are simply left zero-valued.
type FolderItem struct {
	Type      string     `json:"type"`
	ID        int64      `json:"id"`
	UUID      string     `json:"uuid"`
	Name      string     `json:"name"`
	Extension string     `json:"extension,omitempty"`
	MimeType  string     `json:"mimeType,omitempty"`
	FileSize  int64      `json:"file_size"`
	Checksum  string     `json:"checksum,omitempty"`
	ParentID  int64      `json:"parent_id,omitempty"`
	OwnerID   int64      `json:"owner_id,omitempty"`
	CreatedBy int64      `json:"created_by,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

const (
	FolderItemTypeFolder = "folder"
	FolderItemTypeFile   = "file"
)

type User struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	FirstName string    `json:"firstName"`
	LastName  string    `json:"lastName"`
	Password  string    `json:"-"` // server-only: bcrypt hash, never sent to clients
	CanLogin  bool      `json:"canLogin"`
	IsAdmin   bool      `json:"isAdmin"`
	Quota     int64     `json:"quota"`
	SpaceUsed int64     `json:"spaceUsed"`
	CreatedAt time.Time `json:"createdAt"`
	// DeletedAt is set while the account is soft-deleted and awaiting purge.
	// Nil means the account is live.
	DeletedAt *time.Time `json:"deletedAt"`
}

// DownloadLink is a single-use link that downloads one file without a
// session, for clients that can only start a download by navigating to a URL.
// GET /api/download/{Token} serves the file once, if started before ExpiresAt.
type DownloadLink struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// ShareLink is a file share link as listed to its creator. The password itself
// is never included, only whether one is set.
type ShareLink struct {
	ID            int64      `json:"id"`
	Token         string     `json:"token"`
	FileID        string     `json:"file_id"`
	CreatedBy     int64      `json:"created_by"`
	ExpiresAt     *time.Time `json:"expires_at"`
	CreatedAt     time.Time  `json:"created_at"`
	RequireLogin  bool       `json:"require_login"`
	LastAccessed  *time.Time `json:"last_accessed"`
	HasPassword   bool       `json:"has_password"`
	DownloadCount int64      `json:"download_count"`
	MaxDownloads  int64      `json:"max_downloads"`
}

type ShareLinkWithFileName struct {
	ID            int64      `json:"id"`
	Token         string     `json:"token"`
	FileID        string     `json:"file_id"`
	FileName      string     `json:"file_name"`
	CreatedBy     int64      `json:"created_by"`
	ExpiresAt     *time.Time `json:"expires_at"`
	CreatedAt     time.Time  `json:"created_at"`
	RequireLogin  bool       `json:"require_login"`
	LastAccessed  *time.Time `json:"last_accessed"`
	HasPassword   bool       `json:"has_password"`
	DownloadCount int64      `json:"download_count"`
	MaxDownloads  int64      `json:"max_downloads"`
}

type ShareFolderLink struct {
	ID           int64      `json:"id"`
	Token        string     `json:"token"`
	FolderUUID   string     `json:"folder_uuid"`
	FolderName   string     `json:"folder_name"`
	FolderIntID  int64      `json:"-"` // server-only: integer FK used for subtree checks
	CreatedBy    int64      `json:"created_by"`
	ExpiresAt    *time.Time `json:"expires_at"`
	CreatedAt    time.Time  `json:"created_at"`
	RequireLogin bool       `json:"require_login"`
	AllowUpload  bool       `json:"allow_upload"`
	MaxFileSize  int64      `json:"max_file_size"`
	LastAccessed *time.Time `json:"last_accessed"`
	// HasPassword reports whether a password is set. The password itself is
	// never included.
	HasPassword bool `json:"has_password"`
}

type SessionInfo struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	UserAgent string    `json:"userAgent"`
	IPAddress string    `json:"ipAddress"`
	IsCurrent bool      `json:"isCurrent"`
	// ClientType is "web", "mobile" or "cli" (db.ClientTypeWeb, db.ClientTypeMobile, db.ClientTypeCLI).
	ClientType string `json:"clientType"`
}

type Breadcrumb struct {
	Label    string `json:"label"`
	FolderID string `json:"folder_id"`
}

// -- endpoint-specific response types --

type V1LoginResponse struct {
	Message   string `json:"Message"`
	UserID    int64  `json:"User-Id"`
	SessionID string `json:"session_id"`
	UserData  User   `json:"user_data"`
}

type V1LoginMetaResponse struct {
	RegistrationEnabled string `json:"registration_enabled"`
}

type V1DashboardResponse struct {
	MaxFileSize          int64 `json:"maxFileSize"`
	UploadChunkSize      int64 `json:"uploadChunkSize"`
	FileSharingEnabled   bool  `json:"fileSharingEnabled"`
	FolderSharingEnabled bool  `json:"folderSharingEnabled"`
}

// V1FolderContentsResponse lists the contents of a folder as a single,
// unified, already-paginated Items list (folders and files interleaved by
// the requested sort), so the caller doesn't need to reconcile two
// separately-paginated result sets to know what page it's on.
type V1FolderContentsResponse struct {
	Items       []FolderItem `json:"items"`
	BreadCrumbs []Breadcrumb `json:"breadcrumbs"`
	Page        int          `json:"page"`
	Limit       int          `json:"limit"`
	Total       int          `json:"total"`
	// Access is the caller's role on this folder: "owner" for their own
	// drive, or "editor"/"viewer" for a folder shared with them.
	Access string `json:"access"`
}

// V1TrashResponse lists the top-level trashed items for a user, i.e. the
// files and folders the user explicitly trashed, as a single unified,
// already-paginated Items list. Items that are only in the trash because an
// ancestor folder was trashed are not listed separately — they come back
// along with their parent on restore.
type V1TrashResponse struct {
	Items []FolderItem `json:"items"`
	// RetentionDays is how many days an item sits in the trash before the
	// sweeper permanently deletes it.
	RetentionDays int `json:"retentionDays"`
	Page          int `json:"page"`
	Limit         int `json:"limit"`
	Total         int `json:"total"`
}

// V1RestoreResponse is returned by the file/folder restore endpoints
// (single and bulk) so the UI can refresh its trash pagination totals
// without re-fetching the whole list.
type V1RestoreResponse struct {
	Message string `json:"message"`
	Total   int    `json:"total"`
}

type V1ShareLinkResponse struct {
	Token     string     `json:"token"`
	ExpiresAt *time.Time `json:"expires_at"`
	CreatedAt time.Time  `json:"created_at"`
}

type V1ShareLinkMetaResponse struct {
	FileName  string     `json:"file_name"`
	FileSize  int64      `json:"file_size"`
	MimeType  string     `json:"mime_type"`
	ExpiresAt *time.Time `json:"expires_at"`
	Token     string     `json:"token"`
}

type V1SharedFolderContentsResponse struct {
	FolderName  string   `json:"folder_name"`
	FolderUUID  string   `json:"folder_uuid"`
	Files       []File   `json:"files"`
	Folders     []Folder `json:"folders"`
	AllowUpload bool     `json:"allow_upload"`
	MaxFileSize int64    `json:"max_file_size"`
}

// MessageResponse is the generic {message, error} envelope used by several
// endpoints (handlers.Response).
type MessageResponse struct {
	Message string `json:"message"`
	Error   string `json:"error"`
}

// BulkCopyResponse is the result of a copy (POST /v1/files/bulk-copy). FileIDs
// and FolderIDs hold the IDs of the new top-level copies, in the order the
// originals were requested. Items nested inside a copied folder are copies
// too but aren't listed.
type BulkCopyResponse struct {
	Message   string   `json:"message"`
	FileIDs   []string `json:"fileIds"`
	FolderIDs []string `json:"folderIds"`
}

// InitUploadRequest starts a chunked upload session (POST /v1/upload).
// Parent is the destination folder's UUID, or "" for the root folder.
type InitUploadRequest struct {
	Name   string `json:"name" binding:"required"`
	Size   int64  `json:"size" binding:"required"`
	Parent string `json:"parent,omitempty"`
}

// UploadChunkRange is a byte range [Start, End) of a file the server has
// already received for an upload session.
type UploadChunkRange struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

// UploadSessionStatus reports how many bytes of a chunked upload session the
// server has received so far. It's returned by InitUpload, GetUploadStatus,
// and UploadChunk. ReceivedRanges lists the distinct byte ranges received,
// so a client resuming after a failure can resend only what's missing.
type UploadSessionStatus struct {
	UploadID       string             `json:"uploadId"`
	BytesReceived  int64              `json:"bytesReceived"`
	ReceivedRanges []UploadChunkRange `json:"receivedRanges,omitempty"`
}

// Roles a file or folder can be shared with another user under. They are
// also the values the API reports as a caller's role on a resource.
const (
	UserShareRoleViewer = "viewer"
	UserShareRoleEditor = "editor"
)

// UserShare is one user-to-user grant on a file or folder: GranteeID can act
// on the resource with the given Role ("viewer" or "editor"). ResourceType is
// FolderItemTypeFolder or FolderItemTypeFile, and ResourceID is its UUID.
type UserShare struct {
	ID               int64     `json:"id"`
	ResourceType     string    `json:"resource_type"`
	ResourceID       string    `json:"resource_id"`
	GranteeID        int64     `json:"grantee_id"`
	GranteeEmail     string    `json:"grantee_email"`
	GranteeFirstName string    `json:"grantee_first_name"`
	GranteeLastName  string    `json:"grantee_last_name"`
	Role             string    `json:"role"`
	CreatedAt        time.Time `json:"created_at"`
}

// SharedWithMeItem is a file or folder another user shared directly with the
// caller. ShareID identifies the grant, which the caller can delete to leave
// the share.
type SharedWithMeItem struct {
	ShareID       int64     `json:"share_id"`
	Type          string    `json:"type"`
	UUID          string    `json:"uuid"`
	Name          string    `json:"name"`
	Extension     string    `json:"extension,omitempty"`
	MimeType      string    `json:"mimeType,omitempty"`
	FileSize      int64     `json:"file_size"`
	Role          string    `json:"role"`
	SharedByID    int64     `json:"shared_by_id"`
	SharedByEmail string    `json:"shared_by_email"`
	SharedAt      time.Time `json:"shared_at"`
}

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
