package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/binary141/avenue/audit"
	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/gin-gonic/gin"
)

// CreateFileUserShare shares a file with another user. Only the file's owner
// may share it.
func (s *Server) CreateFileUserShare(c *gin.Context) {
	s.createUserShare(c, sdk.FolderItemTypeFile, c.Param("fileID"))
}

// CreateFolderUserShare shares a folder, and everything inside it, with
// another user. Only the folder's owner may share it.
func (s *Server) CreateFolderUserShare(c *gin.Context) {
	s.createUserShare(c, sdk.FolderItemTypeFolder, c.Param("folderID"))
}

func (s *Server) createUserShare(c *gin.Context, resourceType, resourceID string) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	if err := checkResourceAccess(resourceType, resourceID, userID, db.AccessOwner); err != nil {
		status, msg := accessStatus(err)
		respond(c, status, msg, err)
		return
	}

	var req sdk.CreateUserShareRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "could not marshal all data to json", err)
		return
	}

	// Once the caller has had too many misses, every lookup is refused, hits
	// included, so 201 vs 429 can't be used as the oracle instead.
	ip := c.ClientIP()
	if userShareMissUserLimiter.exhausted(userID) || userShareMissIPLimiter.exhausted(ip) {
		respond(c, http.StatusTooManyRequests, "", errors.New("too many shares with unknown emails, try again later"))
		return
	}

	grantee, err := db.GetUserByEmail(strings.TrimSpace(req.Email))
	isMissing := errors.Is(err, sql.ErrNoRows)
	if err != nil && !isMissing {
		respond(c, http.StatusInternalServerError, "could not look up user", err)
		return
	}
	if isMissing || !grantee.CanLogin {
		userShareMissUserLimiter.record(userID)
		userShareMissIPLimiter.record(ip)
		respond(c, http.StatusNotFound, "no user with that email", nil)
		return
	}

	sharedBy, err := strconv.ParseInt(userID, 10, 64)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if grantee.ID == sharedBy {
		respond(c, http.StatusBadRequest, "you can't share with yourself", nil)
		return
	}

	shareID, err := db.UpsertUserShare(resourceType, resourceID, sharedBy, grantee.ID, req.Role)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not create share", err)
		return
	}

	s.recordAudit(c, audit.UserShareCreate, map[string]any{"resource_type": resourceType, "resource_id": resourceID, "grantee_id": grantee.ID, "role": req.Role})

	c.JSON(http.StatusCreated, sdk.UserShare{
		ID:               shareID,
		ResourceType:     resourceType,
		ResourceID:       resourceID,
		GranteeID:        grantee.ID,
		GranteeEmail:     grantee.Email,
		GranteeFirstName: grantee.FirstName,
		GranteeLastName:  grantee.LastName,
		Role:             req.Role,
	})
}

// ListFileUserShares lists who a file is shared with. Owner only.
func (s *Server) ListFileUserShares(c *gin.Context) {
	s.listUserShares(c, sdk.FolderItemTypeFile, c.Param("fileID"))
}

// ListFolderUserShares lists who a folder is shared with. Owner only.
func (s *Server) ListFolderUserShares(c *gin.Context) {
	s.listUserShares(c, sdk.FolderItemTypeFolder, c.Param("folderID"))
}

func (s *Server) listUserShares(c *gin.Context, resourceType, resourceID string) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	if err := checkResourceAccess(resourceType, resourceID, userID, db.AccessOwner); err != nil {
		status, msg := accessStatus(err)
		respond(c, status, msg, err)
		return
	}

	var shares []sdk.UserShare
	if resourceType == sdk.FolderItemTypeFolder {
		shares, err = db.ListUserSharesForFolder(resourceID)
	} else {
		shares, err = db.ListUserSharesForFile(resourceID)
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not list shares", err)
		return
	}

	c.JSON(http.StatusOK, shares)
}

// checkResourceAccess is checkFolderAccess or checkFileAccess, by resourceType.
func checkResourceAccess(resourceType, resourceID, userID string, minAccess int) error {
	if resourceType == sdk.FolderItemTypeFolder {
		return checkFolderAccess(resourceID, userID, minAccess)
	}
	return checkFileAccess(resourceID, userID, minAccess)
}

// UpdateUserShare changes a grant's role. Only the shared item's owner may.
func (s *Server) UpdateUserShare(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	shareID, err := strconv.ParseInt(c.Param("shareID"), 10, 64)
	if err != nil {
		respond(c, http.StatusBadRequest, "invalid share id", err)
		return
	}

	var req sdk.UpdateUserShareRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "could not marshal all data to json", err)
		return
	}

	if err := db.UpdateUserShareRole(shareID, userID, req.Role); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "share not found", nil)
			return
		}
		respond(c, http.StatusInternalServerError, "could not update share", err)
		return
	}

	s.recordAudit(c, audit.UserShareUpdate, map[string]any{"share_id": shareID, "role": req.Role})
	c.Status(http.StatusOK)
}

// DeleteUserShare removes a grant: the shared item's owner revokes it, or the
// grantee leaves the share.
func (s *Server) DeleteUserShare(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	shareID, err := strconv.ParseInt(c.Param("shareID"), 10, 64)
	if err != nil {
		respond(c, http.StatusBadRequest, "invalid share id", err)
		return
	}

	if err := db.DeleteUserShare(shareID, userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "share not found", nil)
			return
		}
		respond(c, http.StatusInternalServerError, "could not delete share", err)
		return
	}

	s.recordAudit(c, audit.UserShareRevoke, map[string]any{"share_id": shareID})
	c.Status(http.StatusNoContent)
}

// ListSharedWithMe lists the files and folders other users have shared
// directly with the caller.
func (s *Server) ListSharedWithMe(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	items, err := db.ListSharedWithUser(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not list shared items", err)
		return
	}

	c.JSON(http.StatusOK, items)
}
