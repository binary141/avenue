package sdk

import "time"

// Client types a login can request. The type sets the session's lifetime and
// whether the server sets cookies.
const (
	LoginClientTypeWeb    = "web"
	LoginClientTypeMobile = "mobile"
	LoginClientTypeCLI    = "cli"
)

// LoginRequest signs a client in. ClientType is one of the LoginClientType
// values. Empty means web, so existing web clients need no change.
type LoginRequest struct {
	Email      string `json:"email" binding:"required,email,min=4,max=64"`
	Password   string `json:"password" binding:"required,min=8,max=128"`
	ClientType string `json:"clientType,omitempty" binding:"omitempty,oneof=web mobile cli"`
}

type RegisterRequest struct {
	Password  string `json:"password" binding:"required,min=8,max=128"`
	FirstName string `json:"firstName" binding:"max=64"`
	LastName  string `json:"lastName" binding:"max=64"`
	Email     string `json:"email" binding:"required,email,min=4,max=512"`
}

// UserPathRequest names the user in a route such as /v1/users/:userID. The
// route always supplies the ID.
type UserPathRequest struct {
	UserID int64 `uri:"userID" binding:"required,min=1"`
}

// ProfilePathRequest is the optional :userID of PATCH /v1/user/:userID. The
// PUT /v1/user/profile route has none, and means the caller's own profile.
type ProfilePathRequest struct {
	UserID int64 `uri:"userID" binding:"omitempty,min=1"`
}

// SessionPathRequest names the session in /v1/user/sessions/:sessionID.
type SessionPathRequest struct {
	SessionID int64 `uri:"sessionID" binding:"required,min=1"`
}

type CreateUserRequest struct {
	Email     string  `json:"email" binding:"required,email,min=4,max=512"`
	Password  *string `json:"password,omitempty" binding:"required_without=SendEmail,omitempty,min=8,max=128"`
	FirstName string  `json:"firstName" binding:"min=1,max=64"`
	LastName  string  `json:"lastName" binding:"min=1,max=64"`
	IsAdmin   bool    `json:"isAdmin"`
	SendEmail bool    `json:"sendEmail"`
}

type UpdateProfileRequest struct {
	ID              int64   `json:"id" binding:"required,min=1"`
	Email           *string `json:"email,omitempty" binding:"omitempty,email,min=4,max=512"`
	IsAdmin         *bool   `json:"isAdmin,omitempty"`
	Password        *string `json:"password,omitempty" binding:"omitempty,min=8,max=128"`
	CurrentPassword *string `json:"currentPassword,omitempty"`
	FirstName       *string `json:"firstName,omitempty" binding:"omitempty,max=64"`
	LastName        *string `json:"lastName,omitempty" binding:"omitempty,max=64"`
	Quota           *int64  `json:"quota,omitempty" binding:"omitempty,min=0"`
	// CanLogin enables or disables sign-in. Only admins may change it.
	CanLogin *bool `json:"canLogin,omitempty"`
}

type UpdatePasswordRequest struct {
	Password        string `json:"password" binding:"required,min=8,max=128"`
	CurrentPassword string `json:"currentPassword" binding:"required"`
}

type ForgotPasswordRequest struct {
	Email string `json:"email" binding:"required,email"`
}

type ResetPasswordRequest struct {
	Token       string `json:"token" binding:"required"`
	NewPassword string `json:"newPassword" binding:"required,min=8,max=128"`
}

// CreateFolderRequest names a new folder. Folder names become zip entry names
// and path components, so "/" and the dot names are rejected.
type CreateFolderRequest struct {
	Name   string `json:"name" binding:"required,excludes=/,ne=.,ne=.."`
	Parent string `json:"parent"`
}

type MoveFileRequest struct {
	Parent string `json:"parent"`
}

type BulkDeleteRequest struct {
	FileIDs   []string `json:"fileIds"`
	FolderIDs []string `json:"folderIds"`
}

type BulkRestoreRequest struct {
	FileIDs   []string `json:"fileIds"`
	FolderIDs []string `json:"folderIds"`
}

type BulkMoveRequest struct {
	FileIDs   []string `json:"fileIds"`
	FolderIDs []string `json:"folderIds"`
	Parent    string   `json:"parent"`
}

// BulkCopyRequest copies files and folders into Parent (a folder UUID, or ""
// for the caller's root). A folder is copied with everything inside it. The
// copies get new IDs and don't carry over share links or user shares. At least
// one of FileIDs and FolderIDs is required.
//
// The max in each binding tag is MaxBulkCopyIDs; struct tags can't reference
// constants, so keep them in sync.
type BulkCopyRequest struct {
	FileIDs   []string `json:"fileIds" binding:"required_without=FolderIDs,max=500,dive,uuid"`
	FolderIDs []string `json:"folderIds" binding:"required_without=FileIDs,max=500,dive,uuid"`
	Parent    string   `json:"parent"`
}

// MaxBulkCopyIDs caps how many files or folders one copy request may name.
const MaxBulkCopyIDs = 500

// DownloadFilesZipRequest selects what to bundle into a zip download. Either
// FileIDs or a single-entry FolderIDs may be set, but not both — a folder
// download walks its whole subtree and can't be combined with other items.
//
// The max in each binding tag is MaxZipDownloadIDs; struct tags can't
// reference constants, so keep them in sync.
type DownloadFilesZipRequest struct {
	FileIDs   []string `form:"ids" binding:"required_without=FolderIDs,max=500,dive,uuid"`
	FolderIDs []string `form:"folderIds" binding:"required_without=FileIDs,max=500,dive,uuid"`
}

// MaxZipDownloadIDs caps how many files or folders one zip download may name.
const MaxZipDownloadIDs = 500

// ShareLinkHeaderPassword is the request header that carries a share link's
// password to the public share endpoints. A header rather than a query
// parameter keeps the password out of URLs, logs, and browser history.
const ShareLinkHeaderPassword = "X-Share-Password"

// CreateShareLinkRequest creates a public link. An empty password means no
// password. Folder links accept the same fields as file links, except
// MaxDownloads, which only applies to file links.
type CreateShareLinkRequest struct {
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	RequireLogin bool       `json:"require_login"`
	AllowUpload  bool       `json:"allow_upload"`
	MaxFileSize  int64      `json:"max_file_size" binding:"min=0"`
	Password     string     `json:"password,omitempty" binding:"omitempty,min=4,max=128"`
	// MaxDownloads caps the number of downloads. 0 (or omitted) means no limit.
	MaxDownloads int64 `json:"max_downloads,omitempty" binding:"min=0"`
}

// UpdateShareLinkRequest changes a file share link. ExpiresAt and MaxDownloads
// are the link's full values, so omitting either removes the limit (the link
// never expires, or has no download cap). Password sets a new password,
// ClearPassword removes the current one, and sending neither keeps the current
// password. Setting both is rejected.
type UpdateShareLinkRequest struct {
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	MaxDownloads  int64      `json:"max_downloads,omitempty" binding:"min=0"`
	Password      string     `json:"password,omitempty" binding:"omitempty,min=4,max=128"`
	ClearPassword bool       `json:"clear_password"`
}

// UpdateShareFolderLinkRequest changes a folder share link. ExpiresAt is the
// link's full value, so omitting it removes the expiry. Password, ClearPassword
// and sending neither work as they do for UpdateShareLinkRequest. Folder links
// have no download limit, so MaxDownloads isn't accepted.
//
// RequireLogin, AllowUpload and MaxFileSize are optional: omitting one keeps
// the link's current value. They are pointers so that an omitted field isn't
// read as false or 0, which would silently turn uploads off. MaxFileSize of 0
// means the server default.
type UpdateShareFolderLinkRequest struct {
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	Password      string     `json:"password,omitempty" binding:"omitempty,min=4,max=128"`
	ClearPassword bool       `json:"clear_password"`
	RequireLogin  *bool      `json:"require_login,omitempty"`
	AllowUpload   *bool      `json:"allow_upload,omitempty"`
	MaxFileSize   *int64     `json:"max_file_size,omitempty" binding:"omitempty,min=0"`
}

// CreateUserShareRequest shares a file or folder with another user, found by
// email. Role is "viewer" (list, preview, download) or "editor" (also upload,
// create, rename, and trash or move things inside a shared folder). Sharing
// again with someone who already has access just changes their role.
type CreateUserShareRequest struct {
	Email string `json:"email" binding:"required"`
	Role  string `json:"role" binding:"required,oneof=viewer editor"`
}

// UpdateUserShareRequest changes the role of an existing user share.
type UpdateUserShareRequest struct {
	Role string `json:"role" binding:"required,oneof=viewer editor"`
}

// CreateAPITokenRequest creates a personal access token. ExpiresAt must be in
// the future; omit it for a token that never expires.
type CreateAPITokenRequest struct {
	Name      string     `json:"name" binding:"required,min=1,max=64"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// APITokenPathRequest names the token in /v1/user/tokens/:tokenID.
type APITokenPathRequest struct {
	TokenID int64 `uri:"tokenID" binding:"required,min=1"`
}
