package handlers

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/binary141/avenue/audit"
	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/spf13/afero"
)

// blobFileMode is the permission for upload blobs opened for chunk writes.
const blobFileMode = 0o644

// maxOpenUploadSessions caps how many unfinished chunked uploads one user may
// have at once. The web UI runs at most 5 at a time, and interrupted uploads
// stay resumable until swept (UPLOAD_SESSION_RETENTION), so 20 leaves room for
// those. It bounds the disk unfinished uploads can take even for an owner with
// no quota: 20 x MAX_FILE_BYTE_SIZE (4 GiB at the default 200 MiB).
const maxOpenUploadSessions = 20

type initUploadResponse struct {
	UploadID       string          `json:"uploadId"`
	BytesReceived  int64           `json:"bytesReceived"`
	ReceivedRanges []db.ChunkRange `json:"receivedRanges,omitempty"`
}

// parseContentRange parses a "bytes start-end/total" Content-Range header
// value, as sent by the chunked upload client for each chunk it PUTs.
func parseContentRange(header string) (int64, int64, int64, error) {
	const prefix = "bytes "
	if !strings.HasPrefix(header, prefix) {
		return 0, 0, 0, fmt.Errorf("missing %q prefix", prefix)
	}
	var start, end, total int64
	n, err := fmt.Sscanf(header[len(prefix):], "%d-%d/%d", &start, &end, &total)
	if err != nil || n != 3 {
		return 0, 0, 0, fmt.Errorf("malformed Content-Range %q", header)
	}
	if start < 0 || end < start || total <= 0 {
		return 0, 0, 0, fmt.Errorf("invalid range values in %q", header)
	}
	return start, end, total, nil
}

// InitUpload starts a new chunked upload. It checks the size and quota up
// front, since the client is about to commit to sending the whole file, and
// reserves the size against the owner's quota until the upload finishes.
func (s *Server) InitUpload(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}
	userIDInt, err := strconv.ParseInt(userID, 10, 64)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	var req sdk.InitUploadRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "invalid request", err)
		return
	}
	if req.Size <= 0 {
		respond(c, http.StatusBadRequest, "size must be greater than zero", nil)
		return
	}

	// Uploading into a folder shared with the caller stores the file in the
	// folder owner's drive, so it's the owner's quota that applies. This also
	// checks the caller may upload to req.Parent at all.
	ownerID, err := resolveUploadOwner(userID, req.Parent)
	if err != nil {
		status, msg := accessStatus(err)
		respond(c, status, msg, err)
		return
	}

	envMaxFileSize := shared.GetEnvInt64(shared.ENVMAXFILEBYTESIZE, shared.DEFAULTMAXFILESIZE)
	if req.Size > envMaxFileSize {
		respond(c, http.StatusRequestEntityTooLarge, "", errFileTooLarge)
		return
	}

	filename := filepath.Base(req.Name)
	extension := strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), "."))

	// A clash is reported now, before the client sends any data. It is checked
	// again when the upload completes, since the name can be taken in between.
	if req.Conflict == sdk.ConflictFail {
		err := db.CheckFileNameFree(req.Parent, ownerID, filename)
		if respondNameConflict(c, err) {
			return
		}
		if err != nil {
			respond(c, http.StatusInternalServerError, "could not check file name", err)
			return
		}
	}

	session, err := db.CreateUploadSession(userIDInt, ownerID, filename, extension, req.Parent, req.Size, req.Conflict, maxOpenUploadSessions)
	switch {
	case errors.Is(err, db.ErrQuotaExceeded):
		msg := "max quota reached. Please delete files to be able to upload files"
		if ownerID != userIDInt {
			msg = "the storage quota of the drive this folder belongs to is full"
		}
		respond(c, http.StatusUnprocessableEntity, "", errors.New(msg))
		return
	case errors.Is(err, db.ErrUploadExceedsQuota):
		respond(c, http.StatusRequestEntityTooLarge, "", errFileTooLarge)
		return
	case errors.Is(err, db.ErrTooManyUploadSessions):
		respond(c, http.StatusTooManyRequests, "", fmt.Errorf("you have %d unfinished uploads; finish or cancel one first", maxOpenUploadSessions))
		return
	case err != nil:
		respond(c, http.StatusInternalServerError, "could not create upload session", err)
		return
	}

	if err := shared.EnsureBlobDir(s.fs, session.ID); err != nil {
		if delErr := db.DeleteUploadSession(session.ID, userIDInt); delErr != nil {
			logger.Errorf("init upload: delete session %s after blob dir failure: %v", session.ID, delErr)
		}
		respond(c, http.StatusInternalServerError, "could not ensure dir exists", err)
		return
	}
	// Pre-allocate the destination so chunks (which may arrive with gaps
	// resent out of order after a retry) can be written with WriteAt.
	dst, err := s.fs.Create(shared.BlobPath(session.ID))
	if err != nil {
		if delErr := db.DeleteUploadSession(session.ID, userIDInt); delErr != nil {
			logger.Errorf("init upload: delete session %s after blob create failure: %v", session.ID, delErr)
		}
		respond(c, http.StatusInternalServerError, "could not create file", err)
		return
	}
	if err := dst.Close(); err != nil {
		logger.Errorf("close new upload blob: %v", err)
	}

	c.JSON(http.StatusCreated, initUploadResponse{UploadID: session.ID, BytesReceived: 0})
}

// UploadStatus reports how many bytes of an upload session the server has
// already received, so a client that lost its in-memory state (e.g. a page
// reload) can resume from the right offset instead of restarting.
func (s *Server) UploadStatus(c *gin.Context) {
	userIDInt, session, ok := s.loadUploadSession(c)
	if !ok {
		return
	}
	ranges, err := db.ListUploadSessionChunks(session.ID, userIDInt)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not load upload progress", err)
		return
	}
	c.JSON(http.StatusOK, initUploadResponse{UploadID: session.ID, BytesReceived: session.BytesReceived, ReceivedRanges: ranges})
}

// loadUploadSession fetches the upload session named by the :uploadID param,
// scoped to the requesting user, writing a 400 for a malformed id or a 404
// and returning ok=false if it doesn't exist (already completed, expired and
// swept, or belongs to someone else).
func (s *Server) loadUploadSession(c *gin.Context) (int64, *db.UploadSession, bool) {
	userIDInt, err := requestUserIDInt(c)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return 0, nil, false
	}

	uploadID := c.Param("uploadID")
	if _, err := uuid.Parse(uploadID); err != nil {
		respond(c, http.StatusBadRequest, "invalid upload id", nil)
		return 0, nil, false
	}

	session, err := db.GetUploadSession(uploadID, userIDInt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "upload session not found", nil)
			return 0, nil, false
		}
		respond(c, http.StatusInternalServerError, "could not load upload session", err)
		return 0, nil, false
	}
	return userIDInt, session, true
}

// parseChunkChecksum extracts the hex sha256 digest from an
// sdk.ChunkChecksumHeader value. The header lets UploadChunk catch a
// corrupted chunk immediately (so the client can cheaply resend just that
// chunk) instead of only finding out via CompleteUpload's whole-file hash
// after every chunk has already landed.
func parseChunkChecksum(header string) (string, error) {
	if !strings.HasPrefix(header, sdk.ChunkChecksumPrefix) {
		return "", fmt.Errorf("missing or malformed %s header", sdk.ChunkChecksumHeader)
	}
	sum := strings.TrimPrefix(header, sdk.ChunkChecksumPrefix)
	if len(sum) != hex.EncodedLen(sha256.Size) {
		return "", fmt.Errorf("invalid checksum length in %s header", sdk.ChunkChecksumHeader)
	}
	if _, err := hex.DecodeString(sum); err != nil {
		return "", fmt.Errorf("invalid checksum encoding in %s header", sdk.ChunkChecksumHeader)
	}
	return sum, nil
}

// UploadChunk appends one chunk to an in-progress upload. The chunk's byte
// range is given by the Content-Range header (bytes start-end/total, as sent
// by the client). Chunks may arrive out of order and several may be in
// flight at once (the client sends a handful of chunks per file in
// parallel) — the destination file is written with WriteAt at the chunk's
// own offset, and db.RecordUploadChunk idempotently tracks which byte
// ranges have landed so a retried chunk can't be double-counted.
func (s *Server) UploadChunk(c *gin.Context) {
	userIDInt, session, ok := s.loadUploadSession(c)
	if !ok {
		return
	}

	start, end, total, err := parseContentRange(c.GetHeader("Content-Range"))
	if err != nil {
		respond(c, http.StatusBadRequest, "invalid Content-Range header", err)
		return
	}
	if total != session.TotalSize {
		respond(c, http.StatusBadRequest, "Content-Range total does not match upload size", nil)
		return
	}
	chunkLen := end - start + 1
	if end >= total || chunkLen <= 0 {
		respond(c, http.StatusBadRequest, "chunk out of range", nil)
		return
	}

	wantChecksum, err := parseChunkChecksum(c.GetHeader(sdk.ChunkChecksumHeader))
	if err != nil {
		respond(c, http.StatusBadRequest, "invalid chunk checksum header", err)
		return
	}

	// Nothing may touch the blob until the chunk is known to be acceptable:
	// an overlapping or corrupt chunk written in place would silently corrupt
	// ranges that were already recorded as good.
	state, err := db.CheckUploadChunk(session.ID, userIDInt, start, end+1)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "upload session not found", nil)
			return
		}
		if errors.Is(err, db.ErrOverlappingChunk) {
			respond(c, http.StatusBadRequest, "chunk overlaps a different previously received range", nil)
			return
		}
		respond(c, http.StatusInternalServerError, "could not check chunk progress", err)
		return
	}
	if state == db.UploadChunkDuplicate {
		// An exact retry: the recorded bytes stay as they are.
		c.JSON(http.StatusOK, initUploadResponse{UploadID: session.ID, BytesReceived: session.BytesReceived})
		return
	}

	// Spool the chunk (at most chunkLen, which is within the upload's total
	// size) to a temp file next to the blob so its checksum can be verified
	// before any byte lands in the blob.
	body := http.MaxBytesReader(c.Writer, c.Request.Body, chunkLen)
	spool, err := afero.TempFile(s.fs, filepath.Dir(shared.BlobPath(session.ID)), ".chunk-*")
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not spool chunk", err)
		return
	}
	spoolName := spool.Name()
	defer func() {
		_ = spool.Close()
		if err := s.fs.Remove(spoolName); err != nil && !errors.Is(err, afero.ErrFileNotFound) {
			logger.Warnf("remove chunk spool file %s: %v", spoolName, err)
		}
	}()

	hasher := sha256.New()
	if written, err := io.Copy(spool, io.TeeReader(body, hasher)); err != nil || written != chunkLen {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		respond(c, http.StatusBadRequest, "could not read chunk body", err)
		return
	}
	if gotChecksum := hex.EncodeToString(hasher.Sum(nil)); gotChecksum != wantChecksum {
		respond(c, http.StatusBadRequest, "chunk checksum mismatch", nil)
		return
	}
	if _, err := spool.Seek(0, io.SeekStart); err != nil {
		respond(c, http.StatusInternalServerError, "could not rewind spooled chunk", err)
		return
	}

	dst, err := s.fs.OpenFile(shared.BlobPath(session.ID), os.O_WRONLY, blobFileMode)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not open upload destination", err)
		return
	}
	if _, err := io.Copy(io.NewOffsetWriter(dst, start), spool); err != nil {
		_ = dst.Close()
		respond(c, http.StatusInternalServerError, "could not write chunk", err)
		return
	}
	// A failed close can mean the bytes never reached disk, so the chunk must
	// not be recorded as received.
	if err := dst.Close(); err != nil {
		respond(c, http.StatusInternalServerError, "could not finish writing chunk", err)
		return
	}

	newBytesReceived, err := db.RecordUploadChunk(session.ID, userIDInt, start, end+1)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "upload session not found", nil)
			return
		}
		if errors.Is(err, db.ErrOverlappingChunk) {
			respond(c, http.StatusBadRequest, "chunk overlaps a different previously received range", nil)
			return
		}
		respond(c, http.StatusInternalServerError, "could not record chunk progress", err)
		return
	}

	c.JSON(http.StatusOK, initUploadResponse{UploadID: session.ID, BytesReceived: newBytesReceived})
}

// CompleteUpload finalizes an upload session once every byte has arrived:
// it hashes the assembled blob, detects its content type, creates the file
// record (reusing the session's id as the file's UUID, since the blob is
// already sitting at that path), and drops the now-finished session row.
func (s *Server) CompleteUpload(c *gin.Context) {
	userIDInt, session, ok := s.loadUploadSession(c)
	if !ok {
		return
	}
	userID := strconv.FormatInt(userIDInt, 10)

	if session.BytesReceived != session.TotalSize {
		respond(c, http.StatusConflict, "upload is not complete", nil)
		return
	}

	// Re-check access rather than trusting what InitUpload saw: the share may
	// have been revoked while the upload was in flight.
	ownerID, err := resolveUploadOwner(userID, session.Parent)
	if err != nil {
		status, msg := accessStatus(err)
		respond(c, status, msg, err)
		return
	}

	blobPath := shared.BlobPath(session.ID)
	src, err := s.fs.Open(blobPath)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not open uploaded blob", err)
		return
	}
	defer func() { _ = src.Close() }() // read-only handle

	// Force the assembled blob to disk before we treat it as durable — chunk
	// writes may still be sitting in the OS page cache, and a crash before
	// they're flushed would silently lose bytes in a file we've already told
	// the client is complete.
	if err := src.Sync(); err != nil {
		respond(c, http.StatusInternalServerError, "could not sync uploaded blob", err)
		return
	}

	sniff := make([]byte, shared.CONTENTSNIFFLEN)
	n, err := io.ReadAtLeast(src, sniff, 1)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		respond(c, http.StatusInternalServerError, "could not read uploaded blob", err)
		return
	}
	contentType := http.DetectContentType(sniff[:n])

	hasher := sha256.New()
	hasher.Write(sniff[:n])
	if _, err := io.Copy(hasher, src); err != nil {
		respond(c, http.StatusInternalServerError, "could not checksum uploaded blob", err)
		return
	}
	checksum := hex.EncodeToString(hasher.Sum(nil))

	fileRecord := &sdk.File{
		UUID:      session.ID,
		Name:      session.Name,
		Extension: session.Extension,
		MimeType:  contentType,
		FileSize:  session.TotalSize,
		Parent:    session.Parent,
		CreatedBy: ownerID,
		Checksum:  checksum,
	}
	// One transaction creates the file (settling its name as the session's
	// conflict strategy says), applies its size to the owner's usage and deletes the session, after re-checking
	// the quota: usage may have grown since InitUpload approved this size.
	err = db.CompleteUploadSession(session.ID, userIDInt, fileRecord, session.Conflict)
	// A name conflict leaves the session in place, so the client can cancel it
	// or try again once the name is free.
	if respondNameConflict(c, err) {
		return
	}
	if errors.Is(err, db.ErrQuotaExceeded) {
		// The upload can never succeed now, so drop the blob and session.
		if rmErr := s.fs.Remove(blobPath); rmErr != nil && !errors.Is(rmErr, afero.ErrFileNotFound) {
			logger.Errorf("complete upload: remove blob %s after quota failure: %v", session.ID, rmErr)
		}
		if delErr := db.DeleteUploadSession(session.ID, userIDInt); delErr != nil {
			logger.Errorf("complete upload: delete session %s after quota failure: %v", session.ID, delErr)
		}
		respond(c, http.StatusUnprocessableEntity, "", errors.New("max quota reached. Please delete files to be able to upload files"))
		return
	}
	if errors.Is(err, db.ErrUploadIncomplete) {
		respond(c, http.StatusConflict, "upload is not complete", nil)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "upload session not found", nil)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not create file record", err)
		return
	}

	s.recordAudit(c, audit.FileUpload, map[string]any{"file_id": fileRecord.UUID, "parent_id": session.Parent, "size": fileRecord.FileSize})

	c.JSON(http.StatusCreated, fileRecord)
}

// CancelUpload aborts an in-progress upload session: its blob and DB row are
// removed so it doesn't linger as orphaned state or count toward quota (it
// never did, since usage is only applied on CompleteUpload).
func (s *Server) CancelUpload(c *gin.Context) {
	userIDInt, session, ok := s.loadUploadSession(c)
	if !ok {
		return
	}

	if err := s.fs.Remove(shared.BlobPath(session.ID)); err != nil && !errors.Is(err, afero.ErrFileNotFound) {
		logger.Errorf("cancel upload: remove blob %s: %v", session.ID, err)
	}
	if err := db.DeleteUploadSession(session.ID, userIDInt); err != nil {
		respond(c, http.StatusInternalServerError, "could not cancel upload", err)
		return
	}

	c.Status(http.StatusNoContent)
}
