package handlers

import (
	"archive/zip"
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
	"github.com/binary141/avenue/sweeper"

	"github.com/gin-gonic/gin"
	"github.com/spf13/afero"
)

// maxParentFieldBytes bounds the "parent" multipart field, which only ever
// holds a folder UUID.
const maxParentFieldBytes = 1024

// zipEntry is one file to place in a streamed zip archive.
type zipEntry struct {
	Name     string // path inside the archive
	UUID     string // blob to read the contents from
	Modified time.Time
}

// multipartOverheadBytes is headroom on top of the file size limit for the
// request body's multipart framing (boundaries, part headers and the small
// form fields). The file part itself is limited exactly by copyAtMost, so a
// file at the advertised limit isn't rejected because of this framing.
const multipartOverheadBytes = 64 << 10

var errFileTooLarge = errors.New("file too large")

// readFailureStatus maps a failure reading the client's request body to a
// status: 413 when the body hit the size limit, otherwise 400 since the
// client sent something unreadable or cut the connection.
func readFailureStatus(err error) int {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

// copyAtMost copies src to dst and returns errFileTooLarge if src holds more
// than limit bytes. A negative limit means nothing more may be written.
func copyAtMost(dst io.Writer, src io.Reader, limit int64) (int64, error) {
	if limit < 0 {
		return 0, errFileTooLarge
	}
	// One extra byte tells "exactly at the limit" apart from "over it".
	n, err := io.Copy(dst, io.LimitReader(src, limit+1))
	if err != nil {
		return n, err
	}
	if n > limit {
		return n, errFileTooLarge
	}
	return n, nil
}

// computeUploadLimit derives the max upload size a user may use for a single
// request. A quota of 0 means unlimited, so the limit is just envMax. With a
// non-zero quota, usage at or beyond it returns true for the second value
// (over quota); otherwise the limit is whichever is smaller of the remaining
// quota and envMax.
func computeUploadLimit(quota, used, envMax int64) (int64, bool) {
	if quota == 0 {
		return envMax, false
	}

	if used >= quota {
		return 0, true
	}

	remaining := quota - used
	if remaining < envMax {
		return remaining, false
	}
	return envMax, false
}

// abortUpload rolls back a partially written upload: it closes dst (when
// non-nil), removes the blob at dstPath (when set), and deletes the file
// record, returning the error if the record can't be deleted.
func (s *Server) abortUpload(dst io.Closer, dstPath, fileID, userID string) error {
	if dst != nil {
		_ = dst.Close()
	}
	if dstPath != "" {
		_ = s.fs.Remove(dstPath)
	}
	if err := db.DeleteFile(fileID, userID); err != nil {
		return fmt.Errorf("unable to delete file '%s' for rollback: %w", fileID, err)
	}
	return nil
}

func (s *Server) Upload(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	user, err := db.GetUserByIDStr(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	userIDInt, err := strconv.ParseInt(userID, 10, 64)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	var query sdk.UploadFileQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		respond(c, http.StatusBadRequest, "invalid request", err)
		return
	}

	envMaxFileSize := shared.GetEnvInt64(shared.ENVMAXFILEBYTESIZE, shared.DEFAULTMAXFILESIZE)
	var total int64

	var totalUsed int64
	if user.Quota != 0 {
		totalUsed, err = db.GetUserUsage(userIDInt)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", err)
			return
		}
	}

	maxFileSize, overQuota := computeUploadLimit(user.Quota, totalUsed, envMaxFileSize)
	if overQuota {
		respond(c, http.StatusUnprocessableEntity, "", errors.New("max quota reached. Please delete files to be able to upload files"))
		return
	}

	c.Request.Body = http.MaxBytesReader(
		c.Writer,
		c.Request.Body,
		maxFileSize+multipartOverheadBytes,
	)

	mr, err := c.Request.MultipartReader()
	if err != nil {
		respond(c, http.StatusBadRequest, "invalid multipart request", err)
		return
	}

	var parent string
	var filename string
	var requestedName string // filename as uploaded, before CreateFile makes it unique
	var extension string
	var fileID string
	var fileSeen bool
	var createdAt time.Time
	var checksum string

	contentType := "application/octet-stream" // will be overwritten with the actual content type once we start streaming the file data

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			respond(c, readFailureStatus(err), "multipart read error", err)
			return
		}

		switch part.FormName() {
		case "parent":
			// The caller's access to parent is checked when the file part
			// arrives, so a parent sent after it would skip that check.
			if fileSeen {
				if fileID != "" {
					if err := s.abortUpload(nil, shared.BlobPath(fileID), fileID, userID); err != nil {
						logger.Errorf("upload rollback after late parent field: %v", err)
					}
				}
				respond(c, http.StatusBadRequest, "the parent field must come before the file", nil)
				return
			}
			// Read one byte past the max so an oversized value is rejected
			// instead of silently truncated into a different folder UUID.
			buf, err := io.ReadAll(io.LimitReader(part, maxParentFieldBytes+1))
			if err != nil {
				respond(c, readFailureStatus(err), "Unable to read multi part bytes for parent", err)
				return
			}
			if len(buf) > maxParentFieldBytes {
				respond(c, http.StatusBadRequest, "parent field too large", nil)
				return
			}
			parent = string(buf)
		case "file":
			// only allow one file upload for now
			if fileSeen {
				respond(c, http.StatusBadRequest, "only one file allowed", nil)
				return
			}
			fileSeen = true
			if part.FileName() == "" {
				respond(c, http.StatusBadRequest, "file name is required", nil)
				return
			}
			filename = filepath.Base(part.FileName())
			extension = strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), "."))

			// Only the first part is sniffed for its content type.
			buf := make([]byte, shared.CONTENTSNIFFLEN)
			// ReadFull fills the buffer across short reads; an empty or short
			// file surfaces as io.EOF / io.ErrUnexpectedEOF with n < len(buf).
			n, err := io.ReadFull(part, buf)
			if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				respond(c, readFailureStatus(err), "Unable to read multi part bytes", err)
				return
			}
			contentType = http.DetectContentType(buf[:n])

			// The parent form field is client-supplied, so check the caller may
			// actually put a file there. Uploads into a folder shared with the
			// caller belong to the folder's owner and count against their quota,
			// which this endpoint can't know before it starts streaming — those
			// go through the chunked upload API instead.
			owner, err := resolveUploadOwner(userID, parent)
			if err != nil {
				status, msg := accessStatus(err)
				respond(c, status, msg, err)
				return
			}
			if owner != userIDInt {
				respond(c, http.StatusForbidden, "uploading into a shared folder requires the chunked upload API", nil)
				return
			}

			// A clash is reported now, before the body is streamed.
			if query.Conflict == sdk.ConflictFail {
				err := db.CheckFileNameFree(parent, userIDInt, filename)
				if respondNameConflict(c, err) {
					return
				}
				if err != nil {
					respond(c, http.StatusInternalServerError, "could not check file name", err)
					return
				}
			}
			requestedName = filename

			createdAt = time.Now().UTC()
			fileRecord := &sdk.File{
				Name:      filename,
				Extension: extension,
				MimeType:  contentType,
				Parent:    parent,
				CreatedBy: userIDInt,
			}
			fileID, err = db.CreateFile(fileRecord)
			if err != nil {
				respond(c, http.StatusInternalServerError, "could not create file record", err)
				return
			}
			// CreateFile may have deduplicated the name against existing
			// siblings; use the name it actually stored from here on.
			filename = fileRecord.Name

			if err := shared.EnsureBlobDir(s.fs, fileID); err != nil {
				respond(c, http.StatusInternalServerError, "could not ensure dir exists", err)
				return
			}

			dstPath := shared.BlobPath(fileID)
			dst, err := s.fs.Create(dstPath)
			if err != nil {
				if deleteErr := s.abortUpload(nil, "", fileID, userID); deleteErr != nil {
					respond(c, http.StatusInternalServerError, "could not delete file in db", deleteErr)
					return
				}

				respond(c, http.StatusInternalServerError, "could not create file", err)
				return
			}

			hasher := sha256.New()
			mw := io.MultiWriter(dst, hasher)

			r := bytes.NewReader(buf[:n])
			written, err := io.Copy(mw, r)
			if err != nil {
				if deleteErr := s.abortUpload(dst, dstPath, fileID, userID); deleteErr != nil {
					respond(c, http.StatusInternalServerError, "could not delete file in db", deleteErr)
					return
				}

				respond(c, http.StatusInternalServerError, "Unable to read multi part bytes", err)
				return
			}
			total += written

			written, err = copyAtMost(mw, part, maxFileSize-total)
			if err != nil {
				if deleteErr := s.abortUpload(dst, dstPath, fileID, userID); deleteErr != nil {
					respond(c, http.StatusInternalServerError, "could not delete file in db", deleteErr)
					return
				}

				var maxErr *http.MaxBytesError

				if errors.As(err, &maxErr) || errors.Is(err, errFileTooLarge) {
					respond(c, http.StatusRequestEntityTooLarge, "", errFileTooLarge)
					return
				}

				if errors.Is(err, http.ErrBodyReadAfterClose) {
					respond(c, http.StatusRequestEntityTooLarge, "", errFileTooLarge)
					return
				}

				respond(c, http.StatusInternalServerError, "Unable to read multi part bytes", err)
				return
			}

			// Close can surface deferred write errors, so a failure here means
			// the blob may be incomplete.
			if err := dst.Close(); err != nil {
				_ = s.fs.Remove(dstPath)
				if deleteErr := db.DeleteFile(fileID, userID); deleteErr != nil {
					logger.Errorf("delete file: %v", deleteErr)
				}
				respond(c, http.StatusInternalServerError, "could not write uploaded file", err)
				return
			}
			total += written
			checksum = hex.EncodeToString(hasher.Sum(nil))
		}

		err = part.Close()
		if err != nil {
			logger.Errorf("close upload part: %v", err)
		}
	}

	if fileID == "" {
		respond(c, http.StatusBadRequest, "no file provided", nil)
		return
	}

	err = db.UpdateFile(sdk.File{
		UUID:      fileID,
		FileSize:  total,
		Checksum:  checksum,
		Extension: extension,
		Name:      filename,
		MimeType:  contentType,
		Parent:    parent,
	}, userID)
	if err != nil {
		if deleteErr := s.abortUpload(nil, shared.BlobPath(fileID), fileID, userID); deleteErr != nil {
			logger.Errorf("upload rollback after file update failure: %v", deleteErr)
		}
		respond(c, http.StatusInternalServerError, "could not update file size", err)
		return
	}

	// CreateFile applied a FileSize of 0 to the usage, so the real size is
	// applied here exactly once. The quota is checked again as it's applied:
	// concurrent uploads each passed the earlier check on their own.
	err = db.AddUsageWithinQuota(userIDInt, total)
	if err != nil {
		// Usage was never applied, so removing the record and blob leaves
		// nothing behind that quota accounting would miss.
		if deleteErr := s.abortUpload(nil, shared.BlobPath(fileID), fileID, userID); deleteErr != nil {
			logger.Errorf("upload rollback after usage update failure: %v", deleteErr)
		}
		if errors.Is(err, db.ErrQuotaExceeded) {
			respond(c, http.StatusUnprocessableEntity, "", errors.New("max quota reached. Please delete files to be able to upload files"))
			return
		}
		respond(c, http.StatusInternalServerError, "could not update user quota usage", err)
		return
	}

	// The file was created under a unique name so that a failed upload leaves
	// the file it was meant to replace alone. Now that it has succeeded, it
	// takes the requested name and the old file goes to the trash.
	if query.Conflict == sdk.ConflictReplace && filename != requestedName {
		if err := db.ReplaceFileName(fileID, userIDInt, requestedName); err != nil {
			respond(c, http.StatusInternalServerError, "could not replace existing file", err)
			return
		}
		filename = requestedName
	}

	s.recordAudit(c, audit.FileUpload, map[string]any{"file_id": fileID, "parent_id": parent, "size": total})

	c.JSON(http.StatusCreated, sdk.File{
		UUID:      fileID,
		Name:      filename,
		Extension: extension,
		MimeType:  contentType,
		FileSize:  total,
		Checksum:  checksum,
		Parent:    parent,
		CreatedBy: userIDInt,
		CreatedAt: createdAt,
	})
}

func (s *Server) ListFiles(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	files, err := db.ListFiles(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not list files", err)
		return
	}
	c.JSON(http.StatusOK, files)
}

// SearchFiles finds files by name, type, size and date, across the caller's
// drive or under one folder they can see (see sdk.SearchFilesRequest).
func (s *Server) SearchFiles(c *gin.Context) {
	userID, err := requestUserIDInt(c)
	if err != nil {
		respond(c, userIDFailureStatus(err), "could not get user id", err)
		return
	}

	var req sdk.SearchFilesRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		respond(c, http.StatusBadRequest, "", fmt.Errorf("invalid search: %w", err))
		return
	}
	if req.MaxSize != nil && *req.MaxSize < req.MinSize {
		respond(c, http.StatusBadRequest, "", errors.New("maxSize must not be less than minSize"))
		return
	}
	if !req.CreatedAfter.IsZero() && !req.CreatedBefore.IsZero() && !req.CreatedBefore.After(req.CreatedAfter) {
		respond(c, http.StatusBadRequest, "", errors.New("createdBefore must be after createdAfter"))
		return
	}

	if req.FolderID != "" {
		if err := checkFolderAccess(req.FolderID, strconv.FormatInt(userID, 10), db.AccessViewer); err != nil {
			status, msg := accessStatus(err)
			respond(c, status, msg, err)
			return
		}
	}

	page := max(req.Page, shared.DEFAULTPAGE)
	limit := req.Limit
	if limit == 0 {
		limit = shared.DEFAULTPAGELIMIT
	}
	sortDir := sdk.SortAsc
	if req.Sort == sdk.SortDesc {
		sortDir = sdk.SortDesc
	}

	results, total, err := db.SearchFiles(userID, req, listSortColumn(req.SortBy), sortDir, limit, (page-1)*limit)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not search files", err)
		return
	}

	c.JSON(http.StatusOK, sdk.V1SearchFilesResponse{Items: results, Page: page, Limit: limit, Total: total})
}

// SearchFilesByName serves the deprecated path-based search routes for
// clients that predate GET /v1/files. It runs the same search (name anywhere,
// ignoring case, including subfolders; the whole drive when there is no
// folder) but keeps the old response: one unpaged array of files, capped at
// sdk.MaxLegacySearchResults and ordered by name.
func (s *Server) SearchFilesByName(c *gin.Context) {
	userID, err := requestUserIDInt(c)
	if err != nil {
		respond(c, userIDFailureStatus(err), "could not get user id", err)
		return
	}

	var path sdk.LegacySearchPathRequest
	if err := c.ShouldBindUri(&path); err != nil {
		respond(c, http.StatusBadRequest, "", fmt.Errorf("invalid search: %w", err))
		return
	}

	if path.FolderID != "" {
		if err := checkFolderAccess(path.FolderID, strconv.FormatInt(userID, 10), db.AccessViewer); err != nil {
			status, msg := accessStatus(err)
			respond(c, status, msg, err)
			return
		}
	}

	req := sdk.SearchFilesRequest{Query: path.FileName, FolderID: path.FolderID}
	results, _, err := db.SearchFiles(userID, req, listSortColumn(sdk.SortByName), sdk.SortAsc, sdk.MaxLegacySearchResults, 0)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not search files", err)
		return
	}

	files := make([]sdk.File, 0, len(results))
	for _, r := range results {
		files = append(files, r.File)
	}
	c.JSON(http.StatusOK, files)
}

func (s *Server) MoveFile(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	var req sdk.MoveFileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "could not marshal all data to json", err)
		return
	}

	fileID := c.Param("fileID")
	if err := checkFileAccess(fileID, userID, db.AccessEditor); err != nil {
		status, msg := accessStatus(err)
		respond(c, status, msg, err)
		return
	}
	if !requireRestructure(c, db.CanRestructureFile, fileID, userID, "file") {
		return
	}

	if req.Parent != "" {
		if err := checkFolderAccess(req.Parent, userID, db.AccessEditor); err != nil {
			status, msg := accessStatus(err)
			respond(c, status, msg, err)
			return
		}
	}

	skipped, err := db.BulkMove([]string{fileID}, nil, req.Parent, userID, req.Conflict)
	if err != nil {
		respondMoveError(c, err, "file")
		return
	}

	s.recordAudit(c, audit.FileMove, auditBodies("file_id", idsNotSkipped([]string{fileID}, skipped), map[string]any{"parent_id": req.Parent})...)
	c.JSON(http.StatusOK, sdk.BulkMoveResponse{
		MessageResponse: sdk.MessageResponse{Message: "File moved"},
		Skipped:         nonNil(skipped),
	})
}

func (s *Server) UpdateFileName(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	newName := c.Param("fileName")
	if newName == "" {
		respond(c, http.StatusBadRequest, "filename can't be empty", nil)
		return
	}

	if err := checkFileAccess(c.Param("fileID"), userID, db.AccessEditor); err != nil {
		status, msg := accessStatus(err)
		respond(c, status, msg, err)
		return
	}

	fileID := c.Param("fileID")
	extension := strings.ToLower(strings.TrimPrefix(filepath.Ext(newName), "."))

	err = db.RenameFile(fileID, newName, extension, userID)
	if respondNameConflict(c, err) {
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "file not found in db", err)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not update file", err)
		return
	}

	s.recordAudit(c, audit.FileRename, map[string]any{"file_id": fileID, "name": newName})
	c.Status(http.StatusOK)
}

func (s *Server) GetFile(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	file, err := db.GetFileByIDForUser(c.Param("fileID"), userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "file not found in db", err)
			return
		}

		respond(c, http.StatusInternalServerError, "could not get file", err)
		return
	}

	fileData, err := s.fs.Open(shared.BlobPath(file.UUID))
	if err != nil {
		if errors.Is(err, afero.ErrFileNotFound) {
			respond(c, http.StatusNotFound, "could not find file in fs", err)
			return
		}

		respond(c, http.StatusInternalServerError, "could not open file", err)
		return
	}
	defer func() {
		_ = fileData.Close()
	}()

	s.recordAudit(c, audit.FileDownload, map[string]any{"file_id": file.UUID})
	streamAttachment(c, file, fileData)
}

// downloadLinkTTL only has to cover the gap between a client asking for a
// download link and the browser starting the download. The link is checked
// once, when the download starts, so a long download isn't cut off when the
// link expires partway through.
const downloadLinkTTL = time.Minute

// CreateFileDownloadLink — POST /v1/file/:fileID/download-link. Issues a
// single-use link that downloads the file without a session, for clients
// that can only start a download by navigating to a URL and have no session
// cookie to send (the mobile app's web build).
func (s *Server) CreateFileDownloadLink(c *gin.Context) {
	userID, err := requestUserIDInt(c)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	token, expiresAt, err := db.CreateDownloadLink(c.Param("fileID"), userID, downloadLinkTTL)
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "file not found", nil)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not create download link", err)
		return
	}

	c.JSON(http.StatusCreated, sdk.DownloadLink{Token: token, ExpiresAt: expiresAt})
}

// DownloadWithLink — GET /api/download/:token. Streams the file a download
// link was issued for and uses the link up. The user it was issued to must
// still be able to sign in and view the file.
func (s *Server) DownloadWithLink(c *gin.Context) {
	fileUUID, userID, err := db.ConsumeDownloadLink(c.Param("token"))
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "download link not found or expired", nil)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not use download link", err)
		return
	}

	user, err := db.GetUserByID(userID)
	isMissing := errors.Is(err, sql.ErrNoRows)
	if err != nil && !isMissing {
		respond(c, http.StatusInternalServerError, "could not get user", err)
		return
	}
	if isMissing || !user.CanLogin {
		respond(c, http.StatusNotFound, "download link not found or expired", nil)
		return
	}

	file, err := db.GetFileByIDForUser(fileUUID, strconv.FormatInt(userID, 10))
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "file not found", nil)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get file", err)
		return
	}

	fileData, err := s.fs.Open(shared.BlobPath(file.UUID))
	if err != nil {
		if errors.Is(err, afero.ErrFileNotFound) {
			respond(c, http.StatusNotFound, "could not find file in fs", err)
			return
		}

		respond(c, http.StatusInternalServerError, "could not open file", err)
		return
	}
	defer func() {
		_ = fileData.Close()
	}()

	// The route is public, so the downloader comes from the link, not a session.
	s.recordAudits(audit.Event{
		Type:      audit.FileDownload,
		UserID:    userID,
		IPAddress: c.ClientIP(),
		Body:      map[string]any{"file_id": file.UUID, "via_download_link": true},
	})
	streamAttachment(c, file, fileData)
}

// streamAttachment sends data as a download of file. It is the success path
// of a download handler: once the headers are sent the status can't change,
// so a failure partway through is only logged and the client sees a truncated
// body. Nothing bounds how long the copy takes, so large downloads on slow
// connections run to completion.
func streamAttachment(c *gin.Context, file *sdk.File, data io.Reader) {
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", contentDispositionAttachment(file.Name))
	c.Header("Cache-Control", "no-cache")
	c.Header("Access-Control-Expose-Headers", "Content-Disposition")
	c.Header("Content-Length", strconv.FormatInt(file.FileSize, 10))
	c.Writer.Flush()

	if _, err := io.Copy(c.Writer, data); err != nil {
		logger.Errorf("stream file '%s' to client: %v", file.UUID, err)
	}
}

// DownloadFilesZip streams a zip archive of the requested files to the
// client. Files are read from disk and written into the zip one at a time
// so the archive is never buffered in memory or on disk before sending.
func (s *Server) DownloadFilesZip(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	var req sdk.DownloadFilesZipRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		respond(c, http.StatusBadRequest, "invalid request", err)
		return
	}

	// Folder downloads walk an entire subtree, so they can't be combined
	// with other files/folders in the same request — only one folder,
	// downloaded on its own, is allowed.
	if len(req.FolderIDs) > 0 {
		if len(req.FolderIDs) > 1 || len(req.FileIDs) > 0 {
			respond(c, http.StatusBadRequest, "a folder can't be downloaded alongside other files or folders", nil)
			return
		}

		s.downloadFolderZip(c, userID, req.FolderIDs[0])
		return
	}

	files := make([]*sdk.File, 0, len(req.FileIDs))
	for _, id := range req.FileIDs {
		file, err := db.GetFileByIDForUser(id, userID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				respond(c, http.StatusNotFound, fmt.Sprintf("file not found in db: %s", id), err)
				return
			}

			respond(c, http.StatusInternalServerError, "could not get file", err)
			return
		}
		files = append(files, file)
	}

	entries := make([]zipEntry, 0, len(files))
	for _, file := range files {
		entries = append(entries, zipEntry{Name: sanitizeZipComponent(file.Name), UUID: file.UUID, Modified: file.CreatedAt})
	}
	fileIDs := make([]string, 0, len(files))
	for _, file := range files {
		fileIDs = append(fileIDs, file.UUID)
	}
	s.recordAudit(c, audit.FileDownload, auditBodies("file_id", fileIDs, nil)...)

	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", `attachment; filename="download.zip"`)
	c.Header("Cache-Control", "no-cache")
	c.Header("Access-Control-Expose-Headers", "Content-Disposition")
	c.Status(http.StatusOK)
	c.Writer.Flush()

	s.writeZip(c.Writer, entries)
}

// downloadFolderZip streams a zip archive of every file nested under
// folderID, preserving its directory structure. A single request may only
// target one folder (enforced by the caller), but multiple folder downloads
// can run concurrently across the server.
func (s *Server) downloadFolderZip(c *gin.Context, userID, folderID string) {
	folder, err := db.GetFolderForUser(folderID, userID, db.AccessViewer)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "folder not found in db", err)
			return
		}

		respond(c, http.StatusInternalServerError, "could not get folder", err)
		return
	}

	entries, err := db.ListFolderTreeFilesForZip(folder.ID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not list folder contents", err)
		return
	}

	s.streamFolderZip(c, folder.Name, entries)
}

// streamFolderZip sends entries as a zip attachment named after folderName.
// The caller must have already checked that the requester may read the folder.
func (s *Server) streamFolderZip(c *gin.Context, folderName string, entries []db.ZipFileEntry) {
	zipEntries := make([]zipEntry, 0, len(entries))
	for _, entry := range entries {
		zipEntries = append(zipEntries, zipEntry{Name: sanitizeZipPath(entry.DirPath) + "/" + sanitizeZipComponent(entry.Name), UUID: entry.UUID, Modified: entry.CreatedAt})
	}
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", contentDispositionAttachment(folderName+".zip"))
	c.Header("Cache-Control", "no-cache")
	c.Header("Access-Control-Expose-Headers", "Content-Disposition")
	c.Status(http.StatusOK)
	c.Writer.Flush()

	s.writeZip(c.Writer, zipEntries)
}

// writeZip streams each entry's blob into a zip archive on w one at a time,
// so nothing is buffered. The caller has already sent the response headers, so
// the status can't change and entries that fail are logged and skipped.
func (s *Server) writeZip(w io.Writer, entries []zipEntry) {
	zw := zip.NewWriter(w)
	defer func() {
		// Close writes the central directory; without it the archive is
		// unreadable, so a failure is worth a log line.
		if err := zw.Close(); err != nil {
			logger.Errorf("close zip archive: %v", err)
		}
	}()

	names := make(map[string]int)
	for _, entry := range entries {
		fileData, err := s.fs.Open(shared.BlobPath(entry.UUID))
		if err != nil {
			logger.Errorf("error opening file %s for zip download: %s", entry.UUID, err.Error())
			continue
		}

		entryWriter, err := zw.CreateHeader(&zip.FileHeader{
			Name:     uniqueZipEntryName(names, entry.Name),
			Method:   zip.Deflate,
			Modified: entry.Modified,
		})
		if err != nil {
			_ = fileData.Close()
			logger.Errorf("error creating zip entry for %s: %s", entry.UUID, err.Error())
			continue
		}

		if _, err := io.Copy(entryWriter, fileData); err != nil {
			logger.Errorf("error writing file %s to zip: %s", entry.UUID, err.Error())
		}
		_ = fileData.Close()
	}
}

// sanitizeZipComponent makes a single file or folder name safe to use as one
// zip path element: separators are replaced and the "." and ".." names (which
// would escape the extraction directory, "zip slip") are neutralized.
func sanitizeZipComponent(name string) string {
	name = strings.NewReplacer("/", "_", `\`, "_").Replace(name)
	if name == "" || name == "." || name == ".." {
		return "_"
	}
	return name
}

// sanitizeZipPath applies sanitizeZipComponent to every element of a
// "/"-joined folder path.
func sanitizeZipPath(dirPath string) string {
	parts := strings.Split(dirPath, "/")
	for i, part := range parts {
		parts[i] = sanitizeZipComponent(part)
	}
	return strings.Join(parts, "/")
}

// uniqueZipEntryName disambiguates duplicate file names within a single zip
// archive by appending " (n)" before the extension, mirroring how OS file
// managers handle name collisions.
func uniqueZipEntryName(seen map[string]int, name string) string {
	count := seen[name]
	seen[name] = count + 1
	if count == 0 {
		return name
	}

	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	// A dotfile like ".env" is all extension to filepath.Ext; keep it whole
	// rather than producing " (1).env".
	if base == "" {
		base, ext = name, ""
	}
	return fmt.Sprintf("%s (%d)%s", base, count, ext)
}

// DeleteFile moves a file to the trash. The blob stays on disk and quota
// usage is untouched until the file is purged. Use RestoreFile to undo, or
// PurgeFile to permanently delete it.
func (s *Server) DeleteFile(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	if err := checkFileAccess(c.Param("fileID"), userID, db.AccessEditor); err != nil {
		status, msg := accessStatus(err)
		respond(c, status, msg, err)
		return
	}
	if !requireRestructure(c, db.CanRestructureFile, c.Param("fileID"), userID, "file") {
		return
	}

	if err = db.TrashFileForUser(c.Param("fileID"), userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "file not found in db", err)
			return
		}

		respond(c, http.StatusInternalServerError, "error deleting file from db", err)
		return
	}

	s.recordAudit(c, audit.FileDelete, map[string]any{"file_id": c.Param("fileID")})
	c.Status(http.StatusOK)
}

// trashRestoreResponse builds the post-restore pagination totals shared by
// RestoreFile, RestoreFolder, and BulkRestore, so the UI can refresh its
// trash counts without re-fetching the whole list.
func trashRestoreResponse(userID, message string) (sdk.V1RestoreResponse, error) {
	totalFiles, err := db.CountTrashedFiles(userID)
	if err != nil {
		return sdk.V1RestoreResponse{}, err
	}
	totalFolders, err := db.CountTrashedFolders(userID)
	if err != nil {
		return sdk.V1RestoreResponse{}, err
	}
	return sdk.V1RestoreResponse{
		Message: message,
		Total:   totalFiles + totalFolders,
	}, nil
}

// RestoreFile restores a trashed file.
func (s *Server) RestoreFile(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	if err = db.RestoreFileForUser(c.Param("fileID"), userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "file not found in trash", err)
			return
		}

		respond(c, http.StatusInternalServerError, "could not restore file", err)
		return
	}

	s.recordAudit(c, audit.FileRestore, map[string]any{"file_id": c.Param("fileID")})

	resp, err := trashRestoreResponse(userID, "File restored")
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not count trashed items", err)
		return
	}

	c.JSON(http.StatusOK, resp)
}

// PurgeFile permanently deletes a trashed file: removes its blob from disk,
// deletes the db record, and reconciles quota usage.
func (s *Server) PurgeFile(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	f, err := db.PurgeFileForUser(c.Param("fileID"), userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "file not found in trash", err)
			return
		}

		respond(c, http.StatusInternalServerError, "could not purge file", err)
		return
	}

	if err = sweeper.ReleasePurgedFile(s.fs, *f); err != nil {
		respond(c, http.StatusInternalServerError, "could not update user quota usage", err)
		return
	}

	s.recordAudit(c, audit.FilePurge, map[string]any{"file_id": f.UUID})
	c.Status(http.StatusOK)
}

// ListTrash lists the files and folders the user has trashed.
func (s *Server) ListTrash(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	sortDir := sdk.SortAsc
	if c.Query("sort") == string(sdk.SortDesc) {
		sortDir = sdk.SortDesc
	}

	sortColumn := "deleted_at"
	switch sdk.SortBy(c.Query("sortBy")) {
	case sdk.SortByName:
		sortColumn = "name"
	case sdk.SortBySize:
		sortColumn = "file_size"
	}

	page, limit, offset := shared.ParsePagination(c.Query("page"), c.Query("limit"))

	items, err := db.ListTrashedItems(userID, sortColumn, sortDir, limit, offset)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not list trashed items", err)
		return
	}
	totalFiles, err := db.CountTrashedFiles(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not count trashed files", err)
		return
	}
	totalFolders, err := db.CountTrashedFolders(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not count trashed folders", err)
		return
	}

	c.JSON(http.StatusOK, sdk.V1TrashResponse{
		Items:         items,
		RetentionDays: int(sweeper.Retention().Hours() / 24),
		Page:          page,
		Limit:         limit,
		Total:         totalFiles + totalFolders,
	})
}

// EmptyTrash permanently deletes everything the user has trashed.
func (s *Server) EmptyTrash(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	files, err := db.ListTrashedFiles(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not list trashed files", err)
		return
	}
	var purgedFileBodies []map[string]any
	for _, f := range files {
		purged, err := db.PurgeFileForUser(f.UUID, userID)
		if err != nil {
			logger.Errorf("empty trash: purge file %s: %v", f.UUID, err)
			continue
		}
		purgedFileBodies = append(purgedFileBodies, map[string]any{"file_id": purged.UUID})
		if err := sweeper.ReleasePurgedFile(s.fs, *purged); err != nil {
			logger.Errorf("empty trash: %v", err)
		}
	}
	s.recordAudit(c, audit.FilePurge, purgedFileBodies...)

	folders, err := db.ListTrashedFolders(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not list trashed folders", err)
		return
	}
	var purgedFolderBodies []map[string]any
	for _, folder := range folders {
		purgedFiles, err := db.PurgeFolder(folder.UUID, userID)
		if err != nil {
			logger.Errorf("empty trash: purge folder %s: %v", folder.UUID, err)
			continue
		}
		purgedFolderBodies = append(purgedFolderBodies, map[string]any{"folder_id": folder.UUID})
		for _, f := range purgedFiles {
			if err := sweeper.ReleasePurgedFile(s.fs, f); err != nil {
				logger.Errorf("empty trash: %v", err)
			}
		}
	}
	s.recordAudit(c, audit.FolderPurge, purgedFolderBodies...)

	c.Status(http.StatusOK)
}
