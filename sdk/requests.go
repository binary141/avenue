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

// ConflictStrategy says what to do when an item arrives in a folder that
// already holds an item of the same kind (file or folder) with the same name.
// Files and folders don't conflict with each other.
type ConflictStrategy string

const (
	// ConflictKeepBoth keeps the existing item and gives the new one the next
	// free name, "name (1)", "name (2)" and so on. It is the default.
	ConflictKeepBoth ConflictStrategy = "keep_both"
	// ConflictReplace moves the existing item to the trash and gives the new
	// one its name. The existing item can be restored from the trash.
	ConflictReplace ConflictStrategy = "replace"
	// ConflictSkip leaves the clashing item out and carries on with the rest.
	// The response lists what was skipped. Uploads, which carry one file, don't
	// accept it.
	ConflictSkip ConflictStrategy = "skip"
	// ConflictFail refuses the whole request with 409 and a list of the
	// clashing names, changing nothing. Use it to find out about conflicts
	// before asking the user what to do.
	ConflictFail ConflictStrategy = "fail"
)

// CreateFolderRequest names a new folder. Folder names become zip entry names
// and path components, so "/" and the dot names are rejected.
type CreateFolderRequest struct {
	Name   string `json:"name" binding:"required,excludes=/,ne=.,ne=.."`
	Parent string `json:"parent"`
}

// MoveFileRequest moves a file into Parent ("" for the root). Conflict says
// what to do if Parent already holds a file with the same name; it defaults to
// ConflictKeepBoth.
type MoveFileRequest struct {
	Parent   string           `json:"parent"`
	Conflict ConflictStrategy `json:"conflict,omitempty" binding:"omitempty,oneof=keep_both replace skip fail"`
}

type BulkDeleteRequest struct {
	FileIDs   []string `json:"fileIds"`
	FolderIDs []string `json:"folderIds"`
}

type BulkRestoreRequest struct {
	FileIDs   []string `json:"fileIds"`
	FolderIDs []string `json:"folderIds"`
}

// BulkMoveRequest moves files and folders into Parent ("" for the root).
// Conflict says what to do with items whose name is already taken in Parent; it
// defaults to ConflictKeepBoth. Items already in Parent stay where they are and
// never conflict with themselves.
type BulkMoveRequest struct {
	FileIDs   []string         `json:"fileIds"`
	FolderIDs []string         `json:"folderIds"`
	Parent    string           `json:"parent"`
	Conflict  ConflictStrategy `json:"conflict,omitempty" binding:"omitempty,oneof=keep_both replace skip fail"`
}

// UploadFileQuery holds the query parameters of the single-request upload
// (POST /v1/file). Conflict defaults to ConflictKeepBoth.
type UploadFileQuery struct {
	Conflict ConflictStrategy `form:"conflict" binding:"omitempty,oneof=keep_both replace fail"`
}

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
