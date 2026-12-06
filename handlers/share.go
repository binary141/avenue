package handlers

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"avenue/backend/db"
	"avenue/backend/logger"
	"avenue/backend/sdk"
	"avenue/backend/shared"

	"github.com/gin-gonic/gin"
	"github.com/spf13/afero"
)

// bindShareLinkRequest reads the optional JSON body of a share link creation
// request (an empty body means defaults) and checks any expiry is in the
// future.
func bindShareLinkRequest(c *gin.Context) (sdk.CreateShareLinkRequest, error) {
	var req sdk.CreateShareLinkRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		return req, err
	}

	if req.ExpiresAt != nil && !req.ExpiresAt.After(time.Now()) {
		return req, errors.New("expires_at must be in the future")
	}
	return req, nil
}

func (s *Server) CreateShareLink(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	fileID := c.Param("fileID")

	if _, ok := fetchOwnedFile(c, fileID, userID); !ok {
		return
	}

	req, err := bindShareLinkRequest(c)
	if err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	link, err := db.CreateShareLink(fileID, userID, req.ExpiresAt, req.RequireLogin)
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

func (s *Server) GetShareLinkMeta(c *gin.Context) {
	link, ok := s.resolveShareLink(c)
	if !ok {
		return
	}

	file, err := db.GetFileByIDPublic(link.FileID)
	if err != nil {
		respond(c, http.StatusNotFound, "file not found", nil)
		return
	}

	c.JSON(http.StatusOK, sdk.V1ShareLinkMetaResponse{
		FileName:  file.Name,
		FileSize:  file.FileSize,
		MimeType:  file.MimeType,
		ExpiresAt: link.ExpiresAt,
		Token:     link.Token,
	})
}

func (s *Server) ListFileShares(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	fileID := c.Param("fileID")
	if _, ok := fetchOwnedFile(c, fileID, userID); !ok {
		return
	}

	links, err := db.ListSharesByFile(fileID, userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	c.JSON(http.StatusOK, links)
}

func (s *Server) ListUserShares(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	links, err := db.ListSharesByUser(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	c.JSON(http.StatusOK, links)
}

func (s *Server) ListExpiredUserShares(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	links, err := db.ListExpiredSharesByUser(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	c.JSON(http.StatusOK, links)
}

func (s *Server) RevokeShareLink(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	token := c.Param("token")
	if err := db.DeleteShareLink(token, userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "share link not found", nil)
			return
		}
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	c.Status(http.StatusOK)
}

func (s *Server) DownloadSharedFile(c *gin.Context) {
	link, ok := s.resolveShareLink(c)
	if !ok {
		return
	}

	file, err := db.GetFileByIDPublic(link.FileID)
	if err != nil {
		respond(c, http.StatusNotFound, "file not found", nil)
		return
	}

	s.streamFile(c, file)
}

// resolveShareLink fetches the share link named by the :token param, checks
// the caller may use it, and returns false (having written the response) on
// failure.
func (s *Server) resolveShareLink(c *gin.Context) (sdk.ShareLink, bool) {
	link, err := db.GetShareLink(c.Param("token"))
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "share link not found or expired", nil)
		return sdk.ShareLink{}, false
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return sdk.ShareLink{}, false
	}
	if link.RequireLogin && !s.isAuthenticated(c) {
		respond(c, http.StatusUnauthorized, "authentication required", nil)
		return sdk.ShareLink{}, false
	}
	return link, true
}

// streamFile sends file's blob as a download. A blob missing from disk is a
// 404; once streaming has begun a failure can only be logged, since the status
// is already sent.
func (s *Server) streamFile(c *gin.Context, file *sdk.File) {
	fileData, err := s.fs.Open(shared.BlobPath(file.UUID))
	if errors.Is(err, afero.ErrFileNotFound) {
		respond(c, http.StatusNotFound, "file not found on disk", nil)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	defer func() { _ = fileData.Close() }()

	c.Header("Content-Type", file.MimeType)
	c.Header("Content-Disposition", contentDispositionAttachment(file.Name))
	c.Header("Cache-Control", "no-cache")
	c.Header("Content-Length", strconv.FormatInt(file.FileSize, 10))
	c.Writer.Flush()

	if _, err := io.Copy(c.Writer, fileData); err != nil {
		logger.Errorf("stream file to client: %v", err)
	}
}
