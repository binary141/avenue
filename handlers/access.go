package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/sdk"

	"github.com/gin-gonic/gin"
)

// accessError reports that a user lacks the access an action on a folder or
// file needs. visible is false when the user has no access at all, which
// includes an item that doesn't exist, so the handler answers 404 and ids
// can't be probed. A user who can see the item but not do this to it gets a
// 403.
type accessError struct {
	kind    string // "folder" or "file"
	visible bool
}

func (e *accessError) Error() string {
	if !e.visible {
		return e.kind + " not found"
	}
	return "you don't have permission to do that to this " + e.kind
}

// checkFolderAccess returns an *accessError if userID has less than minAccess
// on the folder (see db.FolderAccess), or a wrapped error if the check fails.
func checkFolderAccess(folderID, userID string, minAccess int) error {
	level, err := db.FolderAccess(folderID, userID)
	if err != nil {
		return fmt.Errorf("unable to check access to folder '%s' for user '%s': %w", folderID, userID, err)
	}
	return accessLevelError(level, minAccess, "folder")
}

// checkFileAccess is checkFolderAccess for a file.
func checkFileAccess(fileID, userID string, minAccess int) error {
	level, err := db.FileAccess(fileID, userID)
	if err != nil {
		return fmt.Errorf("unable to check access to file '%s' for user '%s': %w", fileID, userID, err)
	}
	return accessLevelError(level, minAccess, "file")
}

// accessLevelError returns an *accessError if level is below minAccess. No
// access at all is never enough, even when minAccess is db.AccessNone.
func accessLevelError(level, minAccess int, kind string) error {
	switch {
	case level == db.AccessNone:
		return &accessError{kind: kind}
	case level < minAccess:
		return &accessError{kind: kind, visible: true}
	}
	return nil
}

// accessStatus is the status and message a handler responds with for an
// error from an access check: 404 or 403 for an *accessError, and 500 for
// anything else (the check itself failed).
func accessStatus(err error) (int, string) {
	var ae *accessError
	if !errors.As(err, &ae) {
		return http.StatusInternalServerError, "could not check access"
	}
	if !ae.visible {
		return http.StatusNotFound, ae.Error()
	}
	return http.StatusForbidden, ae.Error()
}

// resolveUploadOwner works out who owns a new file being uploaded into
// parent (a folder UUID, or "" for the caller's own root) and checks the
// caller is allowed to put it there: they need edit access to the folder.
//
// The owner is the caller for their own drive, and the folder's owner for a
// folder shared with the caller — the file lives in the owner's tree, so it's
// recorded as theirs and counts against their quota, not the uploader's.
// A caller without that access gets an *accessError; respond with
// accessStatus.
func resolveUploadOwner(userID, parent string) (int64, error) {
	if parent == "" {
		id, err := strconv.ParseInt(userID, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("unable to parse user id '%s': %w", userID, err)
		}
		return id, nil
	}

	if err := checkFolderAccess(parent, userID, db.AccessEditor); err != nil {
		return 0, err
	}

	ownerID, err := db.FolderOwnerID(parent)
	if err != nil {
		return 0, fmt.Errorf("unable to get owner of folder '%s': %w", parent, err)
	}
	return ownerID, nil
}

// respondNameConflict writes the response for a name conflict and reports
// whether err was one: a request that must not clash with existing names gets a
// 409 listing what clashed, and a replace that would trash something the
// caller may not delete gets a 403. Any other error is left for the caller.
func respondNameConflict(c *gin.Context, err error) bool {
	var conflict *db.NameConflictError
	switch {
	case errors.As(err, &conflict):
		c.AbortWithStatusJSON(http.StatusConflict, sdk.ConflictResponse{
			MessageResponse: sdk.MessageResponse{Message: "name conflict", Error: err.Error()},
			Conflicts:       conflict.Conflicts,
		})
		return true
	case errors.Is(err, db.ErrReplaceForbidden):
		respond(c, http.StatusForbidden, "", err)
		return true
	}
	return false
}

// respondMoveError maps a db.BulkMove failure to a response: a name conflict
// is 409 (see respondNameConflict), a missing destination 404, a cross-owner
// move 403, a folder moved into itself 422, anything else 500. kind names what was moved, for the messages.
func respondMoveError(c *gin.Context, err error, kind string) {
	if respondNameConflict(c, err) {
		return
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		respond(c, http.StatusNotFound, "destination folder not found", err)
	case errors.Is(err, db.ErrCrossOwnerMove):
		respond(c, http.StatusForbidden, kind+" can't be moved between different owners' drives", err)
	case errors.Is(err, db.ErrMoveIntoSelf):
		respond(c, http.StatusUnprocessableEntity, "", err)
	default:
		respond(c, http.StatusInternalServerError, "could not move "+kind, err)
	}
}

// requireRestructure checks that userID may trash or move the file or folder
// (see db.CanRestructureFile), on top of whatever access check the caller
// already made. Editors can restructure things inside a shared folder, but
// not the shared item itself, which stays the owner's to trash or move.
func requireRestructure(c *gin.Context, can func(id, userID string) (bool, error), id, userID, kind string) bool {
	ok, err := can(id, userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not check "+kind+" access", err)
		return false
	}
	if !ok {
		respond(c, http.StatusForbidden, "only the owner can move or delete a "+kind+" that was shared with you directly", nil)
		return false
	}
	return true
}
