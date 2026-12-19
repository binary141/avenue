package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/binary141/avenue/audit"
	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/gin-gonic/gin"
)

// BulkCopy copies a batch of files and folders (folders with everything inside
// them) into a destination folder in a single request.
//
// The caller needs view access to what they copy and edit access to the
// destination. The copies belong to the destination's owner and count against
// their quota, so unlike a move this works across drives: it is how you take a
// copy of something out of a folder that was shared with you.
func (s *Server) BulkCopy(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	var req sdk.BulkCopyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "invalid request", err)
		return
	}
	// required_without lets an empty, non-nil list through.
	if len(req.FileIDs) == 0 && len(req.FolderIDs) == 0 {
		respond(c, http.StatusBadRequest, "no file or folder ids provided", nil)
		return
	}

	ownerID, ok := resolveUploadOwner(c, userID, req.Parent)
	if !ok {
		return
	}

	plan, err := db.LoadCopyPlan(req.FileIDs, req.FolderIDs, req.Parent, userID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		respond(c, http.StatusNotFound, "file or folder not found", nil)
		return
	case errors.Is(err, db.ErrCopyIntoSelf):
		respond(c, http.StatusUnprocessableEntity, "", err)
		return
	case err != nil:
		respond(c, http.StatusInternalServerError, "could not plan copy", err)
		return
	}

	// The blobs are copied before the database rows exist, so check the quota
	// first to avoid copying gigabytes only to refuse them. ApplyCopyPlan checks
	// it again as the usage is applied.
	if err := db.CheckQuotaRoom(ownerID, plan.TotalSize); err != nil {
		respondCopyError(c, err)
		return
	}

	if err := s.copyBlobs(plan.Files); err != nil {
		respond(c, http.StatusInternalServerError, "could not copy file data", err)
		return
	}

	if err := db.ApplyCopyPlan(plan, req.Parent, userID); err != nil {
		s.removeCopiedBlobs(plan.Files)
		respondCopyError(c, err)
		return
	}

	fileIDs, folderIDs := plan.TopLevelCopies()
	s.recordCopyAudits(c, plan, req.Parent)

	c.JSON(http.StatusCreated, sdk.BulkCopyResponse{
		Message:   "Items copied",
		FileIDs:   nonNil(fileIDs),
		FolderIDs: nonNil(folderIDs),
	})
}

// respondCopyError maps an ApplyCopyPlan or CheckQuotaRoom failure to a
// response: a missing destination is 404, a full quota 422, anything else 500.
func respondCopyError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		respond(c, http.StatusNotFound, "destination folder not found", nil)
	case errors.Is(err, db.ErrQuotaExceeded):
		respond(c, http.StatusUnprocessableEntity, "", errors.New("not enough storage quota left to copy these items"))
	default:
		respond(c, http.StatusInternalServerError, "could not copy items", err)
	}
}

// copyBlobs writes each file's data to the blob its copy will use. If any
// fails, the blobs already written are removed.
func (s *Server) copyBlobs(files []db.CopyFile) error {
	for i, f := range files {
		if err := s.copyBlob(f.SrcUUID, f.NewUUID); err != nil {
			s.removeCopiedBlobs(files[:i])
			return err
		}
	}
	return nil
}

// copyBlob copies the blob for srcUUID to a new blob for dstUUID, leaving
// nothing behind if it fails.
func (s *Server) copyBlob(srcUUID, dstUUID string) error {
	src, err := s.fs.Open(shared.BlobPath(srcUUID))
	if err != nil {
		return fmt.Errorf("unable to open blob '%s' to copy: %w", srcUUID, err)
	}
	defer func() { _ = src.Close() }() // read-only handle; a close error is not actionable

	if err := shared.EnsureBlobDir(s.fs, dstUUID); err != nil {
		return err
	}

	dstPath := shared.BlobPath(dstUUID)
	dst, err := s.fs.Create(dstPath)
	if err != nil {
		return fmt.Errorf("unable to create blob '%s' for copy of '%s': %w", dstUUID, srcUUID, err)
	}

	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = s.fs.Remove(dstPath)
		return fmt.Errorf("unable to copy blob '%s' to '%s': %w", srcUUID, dstUUID, err)
	}

	// Close can surface deferred write errors, so a failure means the copy may
	// be incomplete.
	if err := dst.Close(); err != nil {
		_ = s.fs.Remove(dstPath)
		return fmt.Errorf("unable to finish blob '%s' for copy of '%s': %w", dstUUID, srcUUID, err)
	}
	return nil
}

// removeCopiedBlobs deletes the blobs copyBlobs wrote for files, after the
// copy they belong to didn't go through.
func (s *Server) removeCopiedBlobs(files []db.CopyFile) {
	for _, f := range files {
		if err := s.fs.Remove(shared.BlobPath(f.NewUUID)); err != nil {
			logger.Errorf("copy rollback: remove blob '%s': %v", f.NewUUID, err)
		}
	}
}

// recordCopyAudits records one event per top-level copy, with the original it
// came from and the destination. Items nested in a copied folder are covered
// by the folder's event.
func (s *Server) recordCopyAudits(c *gin.Context, plan *db.CopyPlan, parent string) {
	var fileBodies, folderBodies []map[string]any
	for _, f := range plan.Files {
		if f.Folder == db.NoParent {
			fileBodies = append(fileBodies, map[string]any{"file_id": f.SrcUUID, "copy_id": f.NewUUID, "parent_id": parent})
		}
	}
	for _, f := range plan.Folders {
		if f.Parent == db.NoParent {
			folderBodies = append(folderBodies, map[string]any{"folder_id": f.SrcUUID, "copy_id": f.NewUUID, "parent_id": parent})
		}
	}
	s.recordAudit(c, audit.FileCopy, fileBodies...)
	s.recordAudit(c, audit.FolderCopy, folderBodies...)
}
