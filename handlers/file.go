package handlers

import (
	"archive/zip"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"avenue/backend/db"
	"avenue/backend/logger"
	"avenue/backend/sdk"
	"avenue/backend/shared"
	"avenue/backend/sweeper"

	"github.com/gin-gonic/gin"
	"github.com/spf13/afero"
)

// zipEntry is one file to place in a streamed zip archive.
type zipEntry struct {
	Name     string // path inside the archive
	UUID     string // blob to read the contents from
	Modified time.Time
}

// errParentTooLarge means the "parent" multipart field was longer than any
// folder UUID can be.
var errParentTooLarge = errors.New("parent field too large")

// readParentField reads the "parent" multipart field, which holds a folder
// UUID.
func readParentField(part io.Reader) (string, error) {
	// Read one byte past the max so an oversized value is rejected instead of
	// silently truncated into a different folder UUID.
	buf, err := io.ReadAll(io.LimitReader(part, maxParentFieldBytes+1))
	if err != nil {
		return "", err
	}
	if len(buf) > maxParentFieldBytes {
		return "", errParentTooLarge
	}
	return string(buf), nil
}

// Upload stores one file sent as a multipart "file" part into the folder named
// by the "parent" part, which must come first. Uploads into a folder shared
// with the caller go through the chunked upload API instead.
func (s *Server) Upload(c *gin.Context) {
	userID, err := requestUserIDInt(c)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	user, err := db.GetUserByID(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	envMaxFileSize := shared.GetEnvInt64(shared.ENVMAXFILEBYTESIZE, shared.DEFAULTMAXFILESIZE)
	maxFileSize, overQuota, err := userUploadLimit(user, envMaxFileSize)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if overQuota {
		respond(c, http.StatusUnprocessableEntity, "", errors.New("max quota reached. Please delete files to be able to upload files"))
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxFileSize+multipartOverheadBytes)

	mr, err := c.Request.MultipartReader()
	if err != nil {
		respond(c, http.StatusBadRequest, "invalid multipart request", err)
		return
	}

	var parent string
	var stored sdk.File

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
			parent, err = readParentField(part)
			if errors.Is(err, errParentTooLarge) {
				respond(c, http.StatusBadRequest, "parent field too large", nil)
				return
			}
			if err != nil {
				respond(c, readFailureStatus(err), "Unable to read multi part bytes for parent", err)
				return
			}
		case "file":
			// only allow one file upload for now
			if stored.UUID != "" {
				respond(c, http.StatusBadRequest, "only one file allowed", nil)
				return
			}
			if part.FileName() == "" {
				respond(c, http.StatusBadRequest, "file name is required", nil)
				return
			}

			// The parent form field is client-supplied, so check the caller may
			// actually put a file there. Uploads into a folder shared with the
			// caller belong to the folder's owner and count against their quota,
			// which this endpoint can't know before it starts streaming.
			owner, ok := resolveUploadOwner(c, strconv.FormatInt(userID, 10), parent)
			if !ok {
				return
			}
			if owner != userID {
				respond(c, http.StatusForbidden, "uploading into a shared folder requires the chunked upload API", nil)
				return
			}

			stored, err = s.storeFilePart(part, userID, parent, maxFileSize)
			if err != nil {
				respond(c, uploadFailureStatus(err), "could not store uploaded file", err)
				return
			}
		}

		if err := part.Close(); err != nil {
			logger.Errorf("close upload part: %v", err)
		}
	}

	if stored.UUID == "" {
		respond(c, http.StatusBadRequest, "no file provided", nil)
		return
	}

	c.JSON(http.StatusCreated, stored)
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

func (s *Server) SearchFiles(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return
	}

	fileName := c.Param("fileName")
	if fileName == "" {
		respond(c, http.StatusBadRequest, "search query can't be empty", nil)
		return
	}

	files, err := db.SearchChildFiles(c.Param("folderID"), userID, fileName)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not search files", err)
		return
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
	if _, ok := requireFileAccess(c, fileID, userID, db.AccessEditor); !ok {
		return
	}
	if !requireRestructure(c, db.CanRestructureFile, fileID, userID, "file") {
		return
	}

	if req.Parent != "" {
		if _, ok := requireFolderAccess(c, req.Parent, userID, db.AccessEditor); !ok {
			return
		}
	}

	if err := db.BulkMove([]string{fileID}, nil, req.Parent, userID); err != nil {
		respondMoveError(c, err, "file")
		return
	}

	c.Status(http.StatusOK)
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

	if _, ok := requireFileAccess(c, c.Param("fileID"), userID, db.AccessEditor); !ok {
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

	file.Name = newName
	file.Extension = fileExtension(newName)

	err = db.UpdateFile(*file, userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not update file", err)
		return
	}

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

	path := shared.BlobPath(file.UUID)
	fileData, err := s.fs.Open(path)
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

	// ----- Streaming Download Headers -----
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", contentDispositionAttachment(file.Name))

	c.Header("Cache-Control", "no-cache")
	c.Header("Access-Control-Expose-Headers", "Content-Disposition")
	c.Header("Content-Length", strconv.FormatInt(file.FileSize, 10))

	c.Writer.Flush()

	// ----- Stream file to client -----
	if _, err := io.Copy(c.Writer, fileData); err != nil {
		// Headers are already sent, so the status can't change; the client
		// sees a truncated body.
		logger.Errorf("stream file to client: %v", err)
		return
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

	if len(req.FileIDs) == 0 && len(req.FolderIDs) == 0 {
		respond(c, http.StatusBadRequest, "no file or folder ids provided", nil)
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

	entries := make([]zipEntry, 0, len(req.FileIDs))
	for _, id := range req.FileIDs {
		file, err := db.GetFileByIDForUser(id, userID)
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, fmt.Sprintf("file not found in db: %s", id), err)
			return
		}
		if err != nil {
			respond(c, http.StatusInternalServerError, "could not get file", err)
			return
		}
		entries = append(entries, zipEntry{Name: sanitizeZipComponent(file.Name), UUID: file.UUID, Modified: file.CreatedAt})
	}

	s.streamZip(c, `attachment; filename="download.zip"`, entries)
}

// downloadFolderZip streams a zip archive of every file nested under
// folderID, preserving its directory structure. A single request may only
// target one folder (enforced by the caller), but multiple folder downloads
// can run concurrently across the server.
func (s *Server) downloadFolderZip(c *gin.Context, userID, folderID string) {
	folder, err := db.GetFolderForUser(folderID, userID, db.AccessViewer)
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "folder not found in db", err)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get folder", err)
		return
	}

	files, err := db.ListFolderFilesForZip(folderID, userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not list folder contents", err)
		return
	}

	entries := make([]zipEntry, 0, len(files))
	for _, file := range files {
		entries = append(entries, zipEntry{Name: sanitizeZipPath(file.DirPath) + "/" + sanitizeZipComponent(file.Name), UUID: file.UUID, Modified: file.CreatedAt})
	}

	s.streamZip(c, contentDispositionAttachment(folder.Name+".zip"), entries)
}

// streamZip sends the zip response headers, with the given Content-Disposition
// value, and streams entries as the body. By the time the body is streaming the
// status can't change, so every failure past this point is logged by writeZip.
func (s *Server) streamZip(c *gin.Context, contentDisposition string, entries []zipEntry) {
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", contentDisposition)
	c.Header("Cache-Control", "no-cache")
	c.Header("Access-Control-Expose-Headers", "Content-Disposition")
	c.Status(http.StatusOK)
	c.Writer.Flush()

	s.writeZip(c.Writer, entries)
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

	if _, ok := requireFileAccess(c, c.Param("fileID"), userID, db.AccessEditor); !ok {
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
	for _, f := range files {
		purged, err := db.PurgeFileForUser(f.UUID, userID)
		if err != nil {
			logger.Errorf("empty trash: purge file %s: %v", f.UUID, err)
			continue
		}
		if err := sweeper.ReleasePurgedFile(s.fs, *purged); err != nil {
			logger.Errorf("empty trash: %v", err)
		}
	}

	folders, err := db.ListTrashedFolders(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not list trashed folders", err)
		return
	}
	for _, folder := range folders {
		purgedFiles, err := db.PurgeFolder(folder.UUID, userID)
		if err != nil {
			logger.Errorf("empty trash: purge folder %s: %v", folder.UUID, err)
			continue
		}
		for _, f := range purgedFiles {
			if err := sweeper.ReleasePurgedFile(s.fs, f); err != nil {
				logger.Errorf("empty trash: %v", err)
			}
		}
	}

	c.Status(http.StatusOK)
}
