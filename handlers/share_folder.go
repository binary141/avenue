package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"

	"avenue/backend/db"
	"avenue/backend/logger"
	"avenue/backend/sdk"
	"avenue/backend/shared"

	"github.com/gin-gonic/gin"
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

	req, err := bindShareLinkRequest(c)
	if err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	link, err := db.CreateShareFolderLink(folderID, userID, req.ExpiresAt, req.RequireLogin, req.AllowUpload, req.MaxFileSize)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	c.JSON(http.StatusCreated, sdk.V1ShareLinkResponse{
		Token:     link.Token,
		ExpiresAt: link.ExpiresAt,
		CreatedAt: link.CreatedAt,
	})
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
	c.Status(http.StatusOK)
}

// GetSharedFolderContents — GET /share/folder/:token
func (s *Server) GetSharedFolderContents(c *gin.Context) {
	link, ok := s.resolveShareFolderLink(c)
	if !ok {
		return
	}

	contents, err := sharedFolderContents(link, link.FolderUUID, link.FolderName)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	c.JSON(http.StatusOK, contents)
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

	subFolder, err := db.GetFolder(subFolderUUID, fmt.Sprint(link.CreatedBy))
	if err != nil {
		respond(c, http.StatusNotFound, "folder not found", nil)
		return
	}

	contents, err := sharedFolderContents(link, subFolder.UUID, subFolder.Name)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	c.JSON(http.StatusOK, contents)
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

	// Determine creator: authenticated user or folder owner
	creatorID, authed := s.getAuthenticatedUserID(c)
	if !authed {
		creatorID = link.CreatedBy
	}

	creator, err := db.GetUserByID(creatorID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	maxFileSize, overQuota, err := userUploadLimit(creator, effectiveMaxFileSize(link.MaxFileSize))
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if overQuota {
		respond(c, http.StatusUnprocessableEntity, "", errors.New("creator quota reached"))
		return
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

	fileStored := false
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			respond(c, readFailureStatus(err), "", err)
			return
		}

		if part.FormName() == "file" {
			if _, err := s.storeFilePart(part, creatorID, targetFolderUUID, maxFileSize); err != nil {
				respond(c, uploadFailureStatus(err), "", err)
				return
			}
			fileStored = true
		}

		if err := part.Close(); err != nil {
			logger.Errorf("close shared upload part: %v", err)
		}
	}

	if !fileStored {
		respond(c, http.StatusBadRequest, "no file provided", nil)
		return
	}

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

	s.streamFile(c, file)
}

// sharedFolderContents lists what a share link shows of the folder folderUUID
// (the shared folder itself or one beneath it): the files and subfolders the
// link owner has there, plus how large an upload the link allows.
func sharedFolderContents(link sdk.ShareFolderLink, folderUUID, folderName string) (sdk.V1SharedFolderContentsResponse, error) {
	// The db folder lookups take the user id as a string.
	ownerID := fmt.Sprint(link.CreatedBy)

	files, err := db.ListChildFilePublic(folderUUID)
	if err != nil {
		return sdk.V1SharedFolderContentsResponse{}, err
	}
	folders, err := db.ListChildFolder(folderUUID, ownerID, sdk.SortAsc, shared.MAXPAGELIMIT, 0)
	if err != nil {
		return sdk.V1SharedFolderContentsResponse{}, err
	}

	return sdk.V1SharedFolderContentsResponse{
		FolderName:  folderName,
		FolderUUID:  folderUUID,
		Files:       nonNil(files),
		Folders:     nonNil(folders),
		AllowUpload: link.AllowUpload,
		MaxFileSize: uploadLimitForLink(link),
	}, nil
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

	owner, err := db.GetUserByID(link.CreatedBy)
	if err != nil {
		logger.Errorf("get share link owner: %v", err)
		return limit
	}

	// An owner over quota gets a limit of 0, so over-quota needs no handling.
	ownerLimit, _, err := userUploadLimit(owner, limit)
	if err != nil {
		logger.Errorf("get share link owner usage: %v", err)
		return limit
	}
	return ownerLimit
}

// resolveShareFolderLink fetches the share folder link named by the :token
// param, checks the caller may use it, and returns false (having written the
// response) on failure.
func (s *Server) resolveShareFolderLink(c *gin.Context) (sdk.ShareFolderLink, bool) {
	link, err := db.GetShareFolderLink(c.Param("token"))
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "share link not found or expired", nil)
		return sdk.ShareFolderLink{}, false
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return sdk.ShareFolderLink{}, false
	}
	if link.RequireLogin && !s.isAuthenticated(c) {
		respond(c, http.StatusUnauthorized, "authentication required", nil)
		return sdk.ShareFolderLink{}, false
	}
	return link, true
}
