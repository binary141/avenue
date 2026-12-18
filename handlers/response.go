package handlers

import (
	"database/sql"
	"errors"
	"mime"
	"net/http"

	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"

	"github.com/gin-gonic/gin"
)

// contentDispositionAttachment builds a "Content-Disposition: attachment"
// header value for filename, safely encoding/escaping it via
// mime.FormatMediaType. This prevents a filename containing a quote or
// CR/LF from breaking out of the filename parameter (header injection) or
// spoofing a different filename/extension to the downloading client.
func contentDispositionAttachment(filename string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": filename})
}

// respond writes a JSON MessageResponse and aborts the handler chain. For
// 4xx the err text is returned to the client; for 5xx it is only logged,
// since server-side errors can carry SQL, file paths or other internals.
func respond(c *gin.Context, status int, message string, err error) {
	r := sdk.MessageResponse{Message: message}

	if status >= http.StatusInternalServerError {
		logger.Errorf("HTTP %d %s %s: message '%s': %v", status, c.Request.Method, c.Request.URL.Path, message, err)
		r.Error = http.StatusText(status)
		c.AbortWithStatusJSON(status, r)
		return
	}

	if err != nil {
		r.Error = err.Error()
	}

	c.AbortWithStatusJSON(status, r)
}

// fetchOwnedFile fetches the file identified by fileID, requiring that
// userID own it. On failure it writes the 404/500 response and returns
// ok=false.
func fetchOwnedFile(c *gin.Context, fileID, userID string) (*sdk.File, bool) {
	file, err := db.GetFileByID(fileID, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "file not found", nil)
			return nil, false
		}
		respond(c, http.StatusInternalServerError, "", err)
		return nil, false
	}
	return file, true
}

// fetchOwnedFolder fetches the folder identified by folderID, requiring that
// userID own it. On failure it writes the 404/500 response and returns
// ok=false.
func fetchOwnedFolder(c *gin.Context, folderID, userID string) (*sdk.Folder, bool) {
	folder, err := db.GetFolder(folderID, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respond(c, http.StatusNotFound, "folder not found", nil)
			return nil, false
		}
		respond(c, http.StatusInternalServerError, "", err)
		return nil, false
	}
	return folder, true
}

// nonNil returns s, or an empty slice if s is nil, so it marshals to JSON
// as [] rather than null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
