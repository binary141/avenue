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

	"avenue/backend/db"
	"avenue/backend/logger"
	"avenue/backend/sdk"
	"avenue/backend/shared"
	"avenue/backend/sweeper"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/spf13/afero"
)

// blobFileMode is the permission for upload blobs opened for chunk writes.
const blobFileMode = 0o644

// errBadChunk marks a chunk the client sent wrongly (short, corrupt or over
// length), as opposed to a failure on our side.
var errBadChunk = errors.New("bad chunk")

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

// InitUpload starts a new chunked upload. It performs the same quota/size
// checks the single-shot upload does, up front, since the client is about to
// commit to sending the whole file.
func (s *Server) InitUpload(c *gin.Context) {
	userID, err := requestUserIDInt(c)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	var req sdk.InitUploadRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "invalid request", err)
		return
	}

	// Uploading into a folder shared with the caller stores the file in the
	// folder owner's drive, so it's the owner's quota that applies. This also
	// checks the caller may upload to req.Parent at all.
	ownerID, ok := resolveUploadOwner(c, strconv.FormatInt(userID, 10), req.Parent)
	if !ok {
		return
	}

	owner, err := db.GetUserByID(ownerID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	envMaxFileSize := shared.GetEnvInt64(shared.ENVMAXFILEBYTESIZE, shared.DEFAULTMAXFILESIZE)
	maxFileSize, overQuota, err := userUploadLimit(owner, envMaxFileSize)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if overQuota {
		msg := "max quota reached. Please delete files to be able to upload files"
		if ownerID != userID {
			msg = "the storage quota of the drive this folder belongs to is full"
		}
		respond(c, http.StatusUnprocessableEntity, "", errors.New(msg))
		return
	}
	if req.Size > maxFileSize {
		respond(c, http.StatusRequestEntityTooLarge, "", errFileTooLarge)
		return
	}

	filename, extension := splitFileName(req.Name)
	session, err := db.CreateUploadSession(userID, filename, extension, req.Parent, req.Size)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not create upload session", err)
		return
	}

	// Pre-allocate the destination so chunks (which may arrive with gaps
	// resent out of order after a retry) can be written with WriteAt.
	dst, err := s.createBlob(session.ID)
	if err != nil {
		if delErr := db.DeleteUploadSession(session.ID, userID); delErr != nil {
			logger.Errorf("init upload: delete session %s after blob failure: %v", session.ID, delErr)
		}
		respond(c, http.StatusInternalServerError, "could not create file", err)
		return
	}
	if err := dst.Close(); err != nil {
		logger.Errorf("close new upload blob: %v", err)
	}

	c.JSON(http.StatusCreated, sdk.UploadSessionStatus{UploadID: session.ID})
}

// UploadStatus reports how many bytes of an upload session the server has
// already received, so a client that lost its in-memory state (e.g. a page
// reload) can resume from the right offset instead of restarting.
func (s *Server) UploadStatus(c *gin.Context) {
	session, ok := s.loadUploadSession(c)
	if !ok {
		return
	}
	ranges, err := db.ListUploadSessionChunks(session.ID, session.UserID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not load upload progress", err)
		return
	}
	c.JSON(http.StatusOK, sdk.UploadSessionStatus{UploadID: session.ID, BytesReceived: session.BytesReceived, ReceivedRanges: ranges})
}

// loadUploadSession fetches the upload session named by the :uploadID param,
// scoped to the requesting user, writing a 400 for a malformed id or a 404
// and returning ok=false if it doesn't exist (already completed, expired and
// swept, or belongs to someone else).
func (s *Server) loadUploadSession(c *gin.Context) (db.UploadSession, bool) {
	userID, err := requestUserIDInt(c)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return db.UploadSession{}, false
	}

	uploadID := c.Param("uploadID")
	if _, err := uuid.Parse(uploadID); err != nil {
		respond(c, http.StatusBadRequest, "invalid upload id", nil)
		return db.UploadSession{}, false
	}

	session, err := db.GetUploadSession(uploadID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "upload session not found", nil)
		return db.UploadSession{}, false
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not load upload session", err)
		return db.UploadSession{}, false
	}
	return session, true
}

// respondChunkError maps a failure of the db chunk bookkeeping calls to a
// response: a vanished session is 404, an overlapping chunk 400, anything else
// 500 with the given message.
func respondChunkError(c *gin.Context, err error, message string) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		respond(c, http.StatusNotFound, "upload session not found", nil)
	case errors.Is(err, db.ErrOverlappingChunk):
		respond(c, http.StatusBadRequest, "chunk overlaps a different previously received range", nil)
	default:
		respond(c, http.StatusInternalServerError, message, err)
	}
}

// UploadChunk appends one chunk to an in-progress upload. The chunk's byte
// range is given by the Content-Range header (bytes start-end/total, as sent
// by the client). Chunks may arrive out of order and several may be in
// flight at once (the client sends a handful of chunks per file in
// parallel) — the destination file is written with WriteAt at the chunk's
// own offset, and db.RecordUploadChunk idempotently tracks which byte
// ranges have landed so a retried chunk can't be double-counted.
//
// A chunk overlapping a different received range is answered 400, not 409:
// sdk.UploadChunk treats 409 as success.
func (s *Server) UploadChunk(c *gin.Context) {
	session, ok := s.loadUploadSession(c)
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
	duplicate, err := db.CheckUploadChunk(session.ID, session.UserID, start, end+1)
	if err != nil {
		respondChunkError(c, err, "could not check chunk progress")
		return
	}
	if duplicate {
		// An exact retry: the recorded bytes stay as they are.
		c.JSON(http.StatusOK, sdk.UploadSessionStatus{UploadID: session.ID, BytesReceived: session.BytesReceived})
		return
	}

	// The body is at most chunkLen, which is within the upload's total size.
	body := http.MaxBytesReader(c.Writer, c.Request.Body, chunkLen)
	spool, err := s.spoolChunk(body, session.ID, chunkLen, wantChecksum)
	if errors.Is(err, errBadChunk) {
		respond(c, http.StatusBadRequest, "invalid chunk", err)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not spool chunk", err)
		return
	}
	defer s.removeSpool(spool)

	if err := s.writeChunk(session.ID, start, spool); err != nil {
		respond(c, http.StatusInternalServerError, "could not write chunk", err)
		return
	}

	newBytesReceived, err := db.RecordUploadChunk(session.ID, session.UserID, start, end+1)
	if err != nil {
		respondChunkError(c, err, "could not record chunk progress")
		return
	}

	c.JSON(http.StatusOK, sdk.UploadSessionStatus{UploadID: session.ID, BytesReceived: newBytesReceived})
}

// spoolChunk copies a chunk body to a temp file next to the session's blob and
// verifies its length and checksum, so a bad chunk is caught before any byte
// lands in the blob. Client mistakes are reported as errBadChunk. On success
// the file is rewound and the caller must removeSpool it.
func (s *Server) spoolChunk(body io.Reader, sessionID string, chunkLen int64, wantChecksum string) (afero.File, error) {
	spool, err := afero.TempFile(s.fs, filepath.Dir(shared.BlobPath(sessionID)), ".chunk-*")
	if err != nil {
		return nil, fmt.Errorf("unable to create chunk spool file: %w", err)
	}

	hasher := sha256.New()
	written, err := io.Copy(spool, io.TeeReader(body, hasher))
	switch {
	case err != nil:
		err = fmt.Errorf("%w: could not read chunk body: %w", errBadChunk, err)
	case written != chunkLen:
		err = fmt.Errorf("%w: chunk body is %d bytes, Content-Range says %d", errBadChunk, written, chunkLen)
	case hex.EncodeToString(hasher.Sum(nil)) != wantChecksum:
		err = fmt.Errorf("%w: chunk checksum mismatch", errBadChunk)
	default:
		// Rewind to send the verified bytes on to the blob.
		_, err = spool.Seek(0, io.SeekStart)
	}
	if err != nil {
		s.removeSpool(spool)
		return nil, err
	}
	return spool, nil
}

// removeSpool closes and deletes a chunk spool file.
func (s *Server) removeSpool(spool afero.File) {
	name := spool.Name()
	_ = spool.Close()
	if err := s.fs.Remove(name); err != nil && !errors.Is(err, afero.ErrFileNotFound) {
		logger.Warnf("remove chunk spool file %s: %v", name, err)
	}
}

// writeChunk writes src into the session's blob at offset.
func (s *Server) writeChunk(sessionID string, offset int64, src io.Reader) error {
	dst, err := s.fs.OpenFile(shared.BlobPath(sessionID), os.O_WRONLY, blobFileMode)
	if err != nil {
		return fmt.Errorf("unable to open upload destination '%s': %w", sessionID, err)
	}
	if _, err := io.Copy(io.NewOffsetWriter(dst, offset), src); err != nil {
		_ = dst.Close()
		return fmt.Errorf("unable to write chunk to '%s': %w", sessionID, err)
	}
	// A failed close can mean the bytes never reached disk, so the chunk must
	// not be recorded as received.
	if err := dst.Close(); err != nil {
		return fmt.Errorf("unable to finish writing chunk to '%s': %w", sessionID, err)
	}
	return nil
}

// CompleteUpload finalizes an upload session once every byte has arrived:
// it hashes the assembled blob, detects its content type, creates the file
// record (reusing the session's id as the file's UUID, since the blob is
// already sitting at that path), and drops the now-finished session row.
func (s *Server) CompleteUpload(c *gin.Context) {
	session, ok := s.loadUploadSession(c)
	if !ok {
		return
	}

	if session.BytesReceived != session.TotalSize {
		respond(c, http.StatusConflict, "upload is not complete", nil)
		return
	}

	// Re-check access rather than trusting what InitUpload saw: the share may
	// have been revoked while the upload was in flight.
	ownerID, ok := resolveUploadOwner(c, strconv.FormatInt(session.UserID, 10), session.Parent)
	if !ok {
		return
	}

	contentType, checksum, err := s.hashBlob(session.ID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not read uploaded blob", err)
		return
	}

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
	// One transaction creates the file (de-duplicating its name), applies its
	// size to the owner's usage and deletes the session, after re-checking
	// the quota: usage may have grown since InitUpload approved this size.
	err = db.CompleteUploadSession(session.ID, session.UserID, fileRecord)
	switch {
	case err == nil:
		c.JSON(http.StatusCreated, fileRecord)
	case errors.Is(err, db.ErrQuotaExceeded):
		// The upload can never succeed now, so drop the blob and session.
		if rmErr := sweeper.RemoveUploadSession(s.fs, session.ID, session.UserID); rmErr != nil {
			logger.Errorf("complete upload: drop session after quota failure: %v", rmErr)
		}
		respond(c, http.StatusUnprocessableEntity, "", errors.New("max quota reached. Please delete files to be able to upload files"))
	case errors.Is(err, db.ErrUploadIncomplete):
		respond(c, http.StatusConflict, "upload is not complete", nil)
	case errors.Is(err, sql.ErrNoRows):
		respond(c, http.StatusNotFound, "upload session not found", nil)
	default:
		respond(c, http.StatusInternalServerError, "could not create file record", err)
	}
}

// hashBlob returns the content type and hex sha256 of the assembled blob of
// upload session sessionID.
func (s *Server) hashBlob(sessionID string) (string, string, error) {
	src, err := s.fs.Open(shared.BlobPath(sessionID))
	if err != nil {
		return "", "", fmt.Errorf("unable to open uploaded blob '%s': %w", sessionID, err)
	}
	defer func() { _ = src.Close() }()

	// Force the assembled blob to disk before we treat it as durable — chunk
	// writes may still be sitting in the OS page cache, and a crash before
	// they're flushed would silently lose bytes in a file we've already told
	// the client is complete.
	if err := src.Sync(); err != nil {
		return "", "", fmt.Errorf("unable to sync uploaded blob '%s': %w", sessionID, err)
	}

	return sniffAndHash(src)
}

// CancelUpload aborts an in-progress upload session: its blob and DB row are
// removed so it doesn't linger as orphaned state or count toward quota (it
// never did, since usage is only applied on CompleteUpload).
func (s *Server) CancelUpload(c *gin.Context) {
	session, ok := s.loadUploadSession(c)
	if !ok {
		return
	}

	if err := sweeper.RemoveUploadSession(s.fs, session.ID, session.UserID); err != nil {
		respond(c, http.StatusInternalServerError, "could not cancel upload", err)
		return
	}

	c.Status(http.StatusNoContent)
}
