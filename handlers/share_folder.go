package handlers

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/binary141/avenue/audit"
	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/gin-gonic/gin"
	"github.com/spf13/afero"
)

// CreateFolderShareLink — POST /v1/folder/:folderID/share
func (s *Server) CreateFolderShareLink(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	folderID := c.Param("folderID")
	if _, ok := fetchOwnedFolder(c, folderID, userID); !ok {
		return
	}

	var req sdk.CreateShareLinkRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	if req.ExpiresAt != nil && !req.ExpiresAt.After(time.Now()) {
		respond(c, http.StatusBadRequest, "", errors.New("expires_at must be in the future"))
		return
	}

	passwordHash, err := hashSharePassword(req.Password)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	link, err := db.CreateShareFolderLink(folderID, userID, req.ExpiresAt, req.RequireLogin, req.AllowUpload, req.MaxFileSize, passwordHash)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	s.recordAudit(c, audit.ShareLinkCreate, map[string]any{"kind": "folder", "folder_id": folderID, "token_ref": shareTokenRef(link.Token)})

	c.JSON(http.StatusCreated, sdk.V1ShareLinkResponse{
		Token:     link.Token,
		ExpiresAt: link.ExpiresAt,
		CreatedAt: link.CreatedAt,
	})
}

// UpdateFolderShareLink — PATCH /v1/share/folder/:token
// Sets a folder link's expiry, password, login requirement, upload permission,
// and upload size cap. The body is required because an empty one would
// otherwise clear the expiry by accident.
func (s *Server) UpdateFolderShareLink(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	var req sdk.UpdateShareFolderLinkRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	if req.Password != "" && req.ClearPassword {
		respond(c, http.StatusBadRequest, "", errors.New("password and clear_password cannot both be set"))
		return
	}

	if req.ExpiresAt != nil && !req.ExpiresAt.After(time.Now()) {
		respond(c, http.StatusBadRequest, "", errors.New("expires_at must be in the future"))
		return
	}

	passwordHash, err := hashSharePassword(req.Password)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	update := db.ShareFolderLinkUpdate{
		ExpiresAt:     req.ExpiresAt,
		PasswordHash:  passwordHash,
		ClearPassword: req.ClearPassword,
		RequireLogin:  req.RequireLogin,
		AllowUpload:   req.AllowUpload,
		MaxFileSize:   req.MaxFileSize,
	}
	if err := db.UpdateShareFolderLink(c.Param("token"), userID, update); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "share link not found", nil)
			return
		}
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	s.recordAudit(c, audit.ShareLinkUpdate, map[string]any{"kind": "folder", "token_ref": shareTokenRef(c.Param("token"))})
	c.Status(http.StatusOK)
}

// ListFolderShares — GET /v1/folder/:folderID/shares
func (s *Server) ListFolderShares(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	folderID := c.Param("folderID")
	if _, ok := fetchOwnedFolder(c, folderID, userID); !ok {
		return
	}

	links, err := db.ListShareFoldersByFolder(folderID, userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	links = nonNil(links)
	c.JSON(http.StatusOK, links)
}

// ListUserFolderShares — GET /v1/folder-shares
func (s *Server) ListUserFolderShares(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	links, err := db.ListShareFoldersByUser(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	links = nonNil(links)
	c.JSON(http.StatusOK, links)
}

// ListExpiredUserFolderShares — GET /v1/folder-shares/expired
func (s *Server) ListExpiredUserFolderShares(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	links, err := db.ListExpiredShareFoldersByUser(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	links = nonNil(links)
	c.JSON(http.StatusOK, links)
}

// RevokeShareFolderLink — DELETE /v1/share/folder/:token
func (s *Server) RevokeShareFolderLink(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	token := c.Param("token")
	if err := db.DeleteShareFolderLink(token, userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "share link not found", nil)
			return
		}
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	s.recordAudit(c, audit.ShareLinkRevoke, map[string]any{"kind": "folder", "token_ref": shareTokenRef(token)})
	c.Status(http.StatusOK)
}

// GetSharedFolderContents — GET /share/folder/:token
func (s *Server) GetSharedFolderContents(c *gin.Context) {
	link, ok := s.resolveShareFolderLink(c)
	if !ok {
		return
	}

	files, err := db.ListChildFilePublic(link.FolderUUID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	ownerID := fmt.Sprint(link.CreatedBy)
	folders, err := db.ListChildFolder(link.FolderUUID, ownerID, sdk.SortAsc, shared.MAXPAGELIMIT, 0)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	files = nonNil(files)
	folders = nonNil(folders)

	c.JSON(http.StatusOK, sdk.V1SharedFolderContentsResponse{
		FolderName:  link.FolderName,
		FolderUUID:  link.FolderUUID,
		Files:       files,
		Folders:     folders,
		AllowUpload: link.AllowUpload,
		MaxFileSize: uploadLimitForLink(link),
	})
}

// BrowseSharedSubFolder — GET /share/folder/:token/browse/:subFolderUUID
func (s *Server) BrowseSharedSubFolder(c *gin.Context) {
	link, ok := s.resolveShareFolderLink(c)
	if !ok {
		return
	}

	subFolderUUID := c.Param("subFolderUUID")
	inTree, err := db.IsFolderInSubtree(link.FolderIntID, subFolderUUID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if !inTree {
		respond(c, http.StatusNotFound, "folder not found in shared tree", nil)
		return
	}

	ownerID := fmt.Sprint(link.CreatedBy)
	subFolder, err := db.GetFolder(subFolderUUID, ownerID)
	if err != nil {
		respond(c, http.StatusNotFound, "folder not found", nil)
		return
	}

	files, err := db.ListChildFilePublic(subFolderUUID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	folders, err := db.ListChildFolder(subFolderUUID, ownerID, sdk.SortAsc, shared.MAXPAGELIMIT, 0)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	files = nonNil(files)
	folders = nonNil(folders)

	c.JSON(http.StatusOK, sdk.V1SharedFolderContentsResponse{
		FolderName:  subFolder.Name,
		FolderUUID:  subFolder.UUID,
		Files:       files,
		Folders:     folders,
		AllowUpload: link.AllowUpload,
		MaxFileSize: uploadLimitForLink(link),
	})
}

// UploadToSharedFolder — POST /share/folder/:token/upload
func (s *Server) UploadToSharedFolder(c *gin.Context) {
	link, ok := s.resolveShareFolderLink(c)
	if !ok {
		return
	}

	if !link.AllowUpload {
		respond(c, http.StatusForbidden, "uploads are not allowed for this share link", nil)
		return
	}

	// The file always belongs to the link's owner, even when the visitor is
	// signed in: every item in a tree has the tree's owner, and the upload
	// counts against the owner's quota. The audit event records the visitor.
	creatorID := link.CreatedBy
	creatorIDStr := fmt.Sprint(creatorID)

	creator, err := db.GetUserByIDStr(creatorIDStr)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	maxFileSize := effectiveMaxFileSize(link.MaxFileSize)

	if creator.Quota != 0 {
		totalUsed, err := db.GetUserUsage(creatorID)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", err)
			return
		}
		if totalUsed >= creator.Quota {
			respond(c, http.StatusUnprocessableEntity, "", errors.New("creator quota reached"))
			return
		}
		remaining := creator.Quota - totalUsed
		if remaining < maxFileSize {
			maxFileSize = remaining
		}
	}

	// Determine target folder (query param ?folder=<uuid>, must be in shared subtree)
	targetFolderUUID := link.FolderUUID
	if requested := c.Query("folder"); requested != "" {
		inTree, err := db.IsFolderInSubtree(link.FolderIntID, requested)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", err)
			return
		}
		if !inTree {
			respond(c, http.StatusNotFound, "target folder not found in shared tree", nil)
			return
		}
		targetFolderUUID = requested
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxFileSize+multipartOverheadBytes)

	mr, err := c.Request.MultipartReader()
	if err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	var fileID string
	var filename, extension string
	var total int64
	var checksum string
	contentType := "application/octet-stream"

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			respond(c, http.StatusBadRequest, "", err)
			return
		}

		if part.FormName() == "file" {
			filename = filepath.Base(part.FileName())
			extension = strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), "."))

			buf := make([]byte, shared.CONTENTSNIFFLEN)
			n, err := io.ReadFull(part, buf)
			if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				respond(c, readFailureStatus(err), "", err)
				return
			}
			contentType = http.DetectContentType(buf[:n])

			fileID, err = db.CreateFile(&sdk.File{
				Name:      filename,
				Extension: extension,
				MimeType:  contentType,
				Parent:    targetFolderUUID,
				CreatedBy: creatorID,
			})
			if err != nil {
				respond(c, http.StatusInternalServerError, "", err)
				return
			}

			if err := shared.EnsureBlobDir(s.fs, fileID); err != nil {
				_ = db.DeleteFile(fileID, creatorIDStr)
				respond(c, http.StatusInternalServerError, "", err)
				return
			}

			dst, err := s.fs.Create(shared.BlobPath(fileID))
			if err != nil {
				_ = db.DeleteFile(fileID, creatorIDStr)
				respond(c, http.StatusInternalServerError, "", err)
				return
			}

			hasher := sha256.New()
			mw := io.MultiWriter(dst, hasher)

			written, err := io.Copy(mw, bytes.NewReader(buf[:n]))
			if err != nil {
				_ = db.DeleteFile(fileID, creatorIDStr)
				respond(c, http.StatusInternalServerError, "", err)
				return
			}
			total += written

			written, err = copyAtMost(mw, part, maxFileSize-total)
			_ = dst.Close()
			if err != nil {
				_ = s.fs.Remove(shared.BlobPath(fileID))
				_ = db.DeleteFile(fileID, creatorIDStr)
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) || errors.Is(err, errFileTooLarge) || errors.Is(err, http.ErrBodyReadAfterClose) {
					respond(c, http.StatusRequestEntityTooLarge, "", errors.New("file too large"))
					return
				}
				respond(c, http.StatusInternalServerError, "", err)
				return
			}
			total += written
			checksum = hex.EncodeToString(hasher.Sum(nil))
		}

		_ = part.Close()
	}

	if fileID == "" {
		respond(c, http.StatusBadRequest, "no file provided", nil)
		return
	}

	if err := db.UpdateFile(sdk.File{
		UUID:      fileID,
		FileSize:  total,
		Checksum:  checksum,
		Extension: extension,
		Name:      filename,
		MimeType:  contentType,
		Parent:    targetFolderUUID,
	}, creatorIDStr); err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	// The quota is checked again as the usage is applied: concurrent uploads
	// each passed the earlier check on their own.
	if err := db.AddUsageWithinQuota(creatorID, total); err != nil {
		if rollbackErr := s.abortUpload(nil, shared.BlobPath(fileID), fileID, creatorIDStr); rollbackErr != nil {
			logger.Errorf("shared folder upload rollback after usage update failure: %v", rollbackErr)
		}
		if errors.Is(err, db.ErrQuotaExceeded) {
			respond(c, http.StatusUnprocessableEntity, "", errors.New("creator quota reached"))
			return
		}
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	// The uploader is the signed-in visitor, or 0 when anonymous. The link
	// owner is not the uploader.
	s.recordAudit(c, audit.FileUpload, map[string]any{"file_id": fileID, "parent_id": targetFolderUUID, "size": total, "via_share_link": true, "token_ref": shareTokenRef(link.Token)})

	c.Status(http.StatusCreated)
}

// DownloadSharedFolderFile — GET /share/folder/:token/file/:fileUUID
func (s *Server) DownloadSharedFolderFile(c *gin.Context) {
	link, ok := s.resolveShareFolderLink(c)
	if !ok {
		return
	}

	fileUUID := c.Param("fileUUID")
	inTree, err := db.IsFileInSubtree(link.FolderIntID, fileUUID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if !inTree {
		respond(c, http.StatusNotFound, "file not found in shared folder", nil)
		return
	}

	file, err := db.GetFileByIDPublic(fileUUID)
	if err != nil {
		respond(c, http.StatusNotFound, "file not found", nil)
		return
	}

	path := shared.BlobPath(file.UUID)
	fileData, err := s.fs.Open(path)
	if err != nil {
		if errors.Is(err, afero.ErrFileNotFound) {
			respond(c, http.StatusNotFound, "file not found on disk", nil)
			return
		}
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	defer func() { _ = fileData.Close() }()

	s.recordAudit(c, audit.ShareLinkAccess, map[string]any{"kind": "folder", "folder_id": link.FolderUUID, "file_id": file.UUID, "token_ref": shareTokenRef(link.Token)})

	c.Header("Content-Type", file.MimeType)
	c.Header("Content-Disposition", contentDispositionAttachment(file.Name))
	c.Header("Cache-Control", "no-cache")
	c.Header("Content-Length", strconv.FormatInt(file.FileSize, 10))
	c.Writer.Flush()

	if _, err := io.Copy(c.Writer, fileData); err != nil {
		c.Status(http.StatusInternalServerError)
	}
}

// DownloadSharedFolderZip — GET /api/share/folder/:token/zip[?folder=<uuid>]
// Streams the shared folder as a zip, or the subfolder named by ?folder= when
// it is inside the shared tree.
func (s *Server) DownloadSharedFolderZip(c *gin.Context) {
	link, ok := s.resolveShareFolderLink(c)
	if !ok {
		return
	}

	folderUUID := link.FolderUUID
	if requested := c.Query("folder"); requested != "" {
		inTree, err := db.IsFolderInSubtree(link.FolderIntID, requested)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", err)
			return
		}
		if !inTree {
			respond(c, http.StatusNotFound, "folder not found in shared tree", nil)
			return
		}
		folderUUID = requested
	}

	folder, err := db.GetFolder(folderUUID, fmt.Sprint(link.CreatedBy))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "folder not found", err)
			return
		}
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	entries, err := db.ListFolderTreeFilesForZip(folder.ID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not list folder contents", err)
		return
	}

	s.recordAudit(c, audit.ShareLinkAccess, map[string]any{"kind": "folder", "folder_id": folderUUID, "token_ref": shareTokenRef(link.Token)})

	s.streamFolderZip(c, folder.Name, entries)
}

// effectiveMaxFileSize returns linkMax if it is non-zero, otherwise the server default.
func effectiveMaxFileSize(linkMax int64) int64 {
	if linkMax > 0 {
		return linkMax
	}
	return shared.GetEnvInt64(shared.ENVMAXFILEBYTESIZE, shared.DEFAULTMAXFILESIZE)
}

// uploadLimitForLink returns the smallest of: the link's configured max (or server
// default) and the folder owner's remaining quota. Falls back to effectiveMaxFileSize
// if quota information cannot be retrieved.
func uploadLimitForLink(link sdk.ShareFolderLink) int64 {
	limit := effectiveMaxFileSize(link.MaxFileSize)

	owner, err := db.GetUserByIDStr(fmt.Sprint(link.CreatedBy))
	if err != nil {
		logger.Errorf("get share link owner: %v", err)
		return limit
	}
	if owner.Quota == 0 {
		return limit
	}

	used, err := db.GetUserUsage(link.CreatedBy)
	if err != nil {
		logger.Errorf("get share link owner usage: %v", err)
		return limit
	}

	remaining := owner.Quota - used
	if remaining <= 0 {
		return 0
	}
	if remaining < limit {
		return remaining
	}
	return limit
}

// resolveShareFolderLink is a helper that fetches the share folder link, handles
// not-found and auth checks, and returns false (having written the response) on failure.
func (s *Server) resolveShareFolderLink(c *gin.Context) (sdk.ShareFolderLink, bool) {
	token := c.Param("token")
	link, err := db.GetShareFolderLink(token)
	if err != nil {
		respond(c, http.StatusNotFound, "share link not found or expired", nil)
		return sdk.ShareFolderLink{}, false
	}
	if link.RequireLogin && !s.isAuthenticated(c) {
		respond(c, http.StatusUnauthorized, "authentication required", nil)
		return sdk.ShareFolderLink{}, false
	}

	// Every public folder route, including upload and zip, goes through here,
	// so the password gate covers all of them.
	hash, err := db.GetShareFolderLinkPasswordHash(token)
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "share link not found or expired", nil)
		return sdk.ShareFolderLink{}, false
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return sdk.ShareFolderLink{}, false
	}
	if err := checkSharePassword(token, hash, c.GetHeader(sdk.ShareLinkHeaderPassword)); err != nil {
		respond(c, sharePasswordStatus(err), "", err)
		return sdk.ShareFolderLink{}, false
	}
	return link, true
}
