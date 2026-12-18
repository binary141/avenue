package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/binary141/avenue/audit"
	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/gin-gonic/gin"
	"github.com/spf13/afero"
	"golang.org/x/crypto/bcrypt"
)

var (
	errSharePasswordRequired    = errors.New("this share link is password protected")
	errSharePasswordIncorrect   = errors.New("incorrect share link password")
	errSharePasswordRateLimited = errors.New("too many password attempts for this share link, try again later")
)

// checkSharePassword reports whether password opens a link whose stored hash
// is hash. An empty hash means the link has no password. Each attempt counts
// against the link's rate limit, and a match clears the count.
func checkSharePassword(token, hash, password string) error {
	if hash == "" {
		return nil
	}
	if password == "" {
		return errSharePasswordRequired
	}
	if !sharePasswordLimiter.allow(token) {
		return errSharePasswordRateLimited
	}
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return errSharePasswordIncorrect
	}
	if err != nil {
		return fmt.Errorf("compare share link password: %w", err)
	}
	sharePasswordLimiter.reset(token)
	return nil
}

// hashSharePassword returns the bcrypt hash to store for password, or an empty
// string when password is empty (no password).
func hashSharePassword(password string) (string, error) {
	if password == "" {
		return "", nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash share link password: %w", err)
	}
	return string(hash), nil
}

// sharePasswordStatus maps a checkSharePassword error to an HTTP status. A
// missing or wrong password is 403 rather than 401, since 401 means the caller
// must log in, which the frontend acts on.
func sharePasswordStatus(err error) int {
	switch {
	case errors.Is(err, errSharePasswordRateLimited):
		return http.StatusTooManyRequests
	case errors.Is(err, errSharePasswordRequired), errors.Is(err, errSharePasswordIncorrect):
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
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

	link, err := db.CreateShareLink(fileID, userID, req.ExpiresAt, req.RequireLogin, passwordHash, req.MaxDownloads)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	s.recordAudit(c, audit.ShareLinkCreate, map[string]any{"kind": "file", "file_id": fileID, "token_ref": shareTokenRef(link.Token)})

	c.JSON(http.StatusCreated, sdk.V1ShareLinkResponse{
		Token:     link.Token,
		ExpiresAt: link.ExpiresAt,
		CreatedAt: link.CreatedAt,
	})
}

// UpdateShareLink sets a file link's expiry and password. The body is required
// because an empty one would otherwise clear the expiry by accident.
func (s *Server) UpdateShareLink(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	var req sdk.UpdateShareLinkRequest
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

	if err := db.UpdateShareLink(c.Param("token"), userID, req.ExpiresAt, req.MaxDownloads, passwordHash, req.ClearPassword); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "share link not found", nil)
			return
		}
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	s.recordAudit(c, audit.ShareLinkUpdate, map[string]any{"kind": "file", "token_ref": shareTokenRef(c.Param("token"))})
	c.Status(http.StatusOK)
}

func (s *Server) GetShareLinkMeta(c *gin.Context) {
	token := c.Param("token")

	link, err := db.GetShareLink(token)
	if err != nil {
		respond(c, http.StatusNotFound, "share link not found, expired, or used up", nil)
		return
	}

	if link.RequireLogin && !s.isAuthenticated(c) {
		respond(c, http.StatusUnauthorized, "authentication required", nil)
		return
	}

	hash, err := db.GetShareLinkPasswordHash(token)
	if err != nil {
		respond(c, http.StatusNotFound, "share link not found, expired, or used up", nil)
		return
	}
	if err := checkSharePassword(token, hash, c.GetHeader(sdk.ShareLinkHeaderPassword)); err != nil {
		respond(c, sharePasswordStatus(err), "", err)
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
	links = nonNil(links)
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
	links = nonNil(links)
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
	links = nonNil(links)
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
	s.recordAudit(c, audit.ShareLinkRevoke, map[string]any{"kind": "file", "token_ref": shareTokenRef(token)})
	c.Status(http.StatusOK)
}

func (s *Server) DownloadSharedFile(c *gin.Context) {
	token := c.Param("token")

	link, err := db.GetShareLink(token)
	if err != nil {
		respond(c, http.StatusNotFound, "share link not found, expired, or used up", nil)
		return
	}

	if link.RequireLogin && !s.isAuthenticated(c) {
		respond(c, http.StatusUnauthorized, "authentication required", nil)
		return
	}

	hash, err := db.GetShareLinkPasswordHash(token)
	if err != nil {
		respond(c, http.StatusNotFound, "share link not found, expired, or used up", nil)
		return
	}
	if err := checkSharePassword(token, hash, c.GetHeader(sdk.ShareLinkHeaderPassword)); err != nil {
		respond(c, sharePasswordStatus(err), "", err)
		return
	}

	file, err := db.GetFileByIDPublic(link.FileID)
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
	defer func() {
		_ = fileData.Close()
	}()

	// Claimed once the file is open, so a missing blob isn't counted as a
	// download. The claim enforces max_downloads, so it must come before streaming.
	if err := db.ClaimShareLinkDownload(token); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusGone, "share link has reached its download limit", nil)
			return
		}
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	s.recordAudit(c, audit.ShareLinkAccess, map[string]any{"kind": "file", "file_id": file.UUID, "token_ref": shareTokenRef(token)})

	c.Header("Content-Type", file.MimeType)
	c.Header("Content-Disposition", contentDispositionAttachment(file.Name))
	c.Header("Cache-Control", "no-cache")
	c.Header("Content-Length", strconv.FormatInt(file.FileSize, 10))

	c.Writer.Flush()

	if _, err := io.Copy(c.Writer, fileData); err != nil {
		logger.Errorf("stream shared file to client: %v", err)
		c.Status(http.StatusInternalServerError)
		return
	}
}
