package sdk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
)

// UploadFile uploads a file's contents in a single request and returns the
// created file record. parent is the destination folder's UUID, or "" for the
// root folder. The parent field is written before the file part, which the
// server requires when checking where the file is going. A name that is
// already taken in the folder is made unique (see ConflictKeepBoth).
func (c *Client) UploadFile(h http.Header, filename string, data io.Reader, parent string) (File, error) {
	return c.UploadFileWithConflict(h, filename, data, parent, "")
}

// UploadFileWithConflict is UploadFile with a choice of what to do when the
// folder already holds a file with the same name: ConflictKeepBoth (the
// default for ""), ConflictReplace or ConflictFail.
func (c *Client) UploadFileWithConflict(h http.Header, filename string, data io.Reader, parent string, conflict ConflictStrategy) (File, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	if parent != "" {
		if err := mw.WriteField("parent", parent); err != nil {
			return File{}, err
		}
	}

	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return File{}, err
	}
	if _, err := io.Copy(fw, data); err != nil {
		return File{}, err
	}
	if err := mw.Close(); err != nil {
		return File{}, err
	}

	path := "/v1/file"
	if conflict != "" {
		path += "?" + url.Values{"conflict": {string(conflict)}}.Encode()
	}
	resp, err := c.rawRequest(h, http.MethodPost, path, &buf, mw.FormDataContentType())
	if err != nil {
		return File{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	var out File
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return File{}, err
	}
	return out, nil
}

// ListFiles lists every file owned by the authenticated user.
func (c *Client) ListFiles(h http.Header) ([]File, error) {
	var out []File
	err := c.request(h, http.MethodGet, "/v1/file/list", nil, &out)
	return out, err
}

// SearchFiles searches for files by name within a folder. Pass "" for
// folderID to search the root folder.
func (c *Client) SearchFiles(h http.Header, folderID, fileName string) ([]File, error) {
	var out []File
	path := fmt.Sprintf("/v1/folder/files/%s", url.PathEscape(fileName))
	if folderID != "" {
		path = fmt.Sprintf("/v1/folder/%s/files/%s", folderID, url.PathEscape(fileName))
	}
	err := c.request(h, http.MethodGet, path, nil, &out)
	return out, err
}

// DownloadFile streams a file's contents. The caller must close the
// returned response body. The file name is available on
// resp.Header.Get("Content-Disposition").
func (c *Client) DownloadFile(h http.Header, fileID string) (*http.Response, error) {
	return c.rawRequest(h, http.MethodGet, fmt.Sprintf("/v1/file/%s", fileID), nil, "")
}

// CreateFileDownloadLink issues a single-use link that downloads the file
// without a session (see DownloadLink).
func (c *Client) CreateFileDownloadLink(h http.Header, fileID string) (DownloadLink, error) {
	var out DownloadLink
	err := c.request(h, http.MethodPost, fmt.Sprintf("/v1/file/%s/download-link", fileID), nil, &out)
	return out, err
}

// DownloadWithLink streams the file a download link was issued for, using up
// the link. The caller must close the returned response body.
func (c *Client) DownloadWithLink(token string) (*http.Response, error) {
	return c.rawRequest(http.Header{}, http.MethodGet, fmt.Sprintf("/api/download/%s", token), nil, "")
}

// MoveFile moves a file to a new parent folder. parent is the destination
// folder's UUID, or "" to move the file to the root.
// A name that is already taken in the destination is made unique (see
// ConflictKeepBoth).
func (c *Client) MoveFile(h http.Header, fileID, parent string) error {
	_, err := c.MoveFileWithConflict(h, fileID, parent, "")
	return err
}

// MoveFileWithConflict is MoveFile with a choice of what to do when the
// destination already holds a file with the same name. With ConflictSkip the
// file stays put and is listed in the response's Skipped.
func (c *Client) MoveFileWithConflict(h http.Header, fileID, parent string, conflict ConflictStrategy) (BulkMoveResponse, error) {
	req := MoveFileRequest{Parent: parent, Conflict: conflict}
	var out BulkMoveResponse
	err := c.request(h, http.MethodPatch, fmt.Sprintf("/v1/file/%s/move", fileID), req, &out)
	return out, err
}

// UpdateFileName renames a file.
func (c *Client) UpdateFileName(h http.Header, fileID, newName string) error {
	return c.request(h, http.MethodPatch, fmt.Sprintf("/v1/file/%s/%s", fileID, url.PathEscape(newName)), nil, nil)
}

// DeleteFile moves a file to the trash.
func (c *Client) DeleteFile(h http.Header, fileID string) error {
	return c.request(h, http.MethodDelete, fmt.Sprintf("/v1/file/%s", fileID), nil, nil)
}

// RestoreFile restores a trashed file.
func (c *Client) RestoreFile(h http.Header, fileID string) error {
	return c.request(h, http.MethodPatch, fmt.Sprintf("/v1/file/%s/restore", fileID), nil, nil)
}

// PurgeFile permanently deletes a trashed file.
func (c *Client) PurgeFile(h http.Header, fileID string) error {
	return c.request(h, http.MethodDelete, fmt.Sprintf("/v1/file/%s/purge", fileID), nil, nil)
}

// ListTrash lists the top-level files and folders the user has trashed. The
// trash is ordered by deletion time unless opts.SortBy is SortByName or
// SortBySize. opts.Type is ignored.
func (c *Client) ListTrash(h http.Header, opts ListOptions) (V1TrashResponse, error) {
	var out V1TrashResponse
	path := "/v1/trash?" + opts.query()
	err := c.request(h, http.MethodGet, path, nil, &out)
	return out, err
}

// BulkDelete moves a batch of files and folders to the trash in a single
// request.
func (c *Client) BulkDelete(h http.Header, req BulkDeleteRequest) (MessageResponse, error) {
	var out MessageResponse
	err := c.request(h, http.MethodDelete, "/v1/files/bulk-delete", req, &out)
	return out, err
}

// BulkRestore restores a batch of trashed files and folders in a single
// request.
func (c *Client) BulkRestore(h http.Header, req BulkRestoreRequest) (V1RestoreResponse, error) {
	var out V1RestoreResponse
	err := c.request(h, http.MethodPatch, "/v1/files/bulk-restore", req, &out)
	return out, err
}

// BulkMove moves a batch of files and folders to a new parent folder in a
// single request.
func (c *Client) BulkMove(h http.Header, req BulkMoveRequest) (BulkMoveResponse, error) {
	var out BulkMoveResponse
	err := c.request(h, http.MethodPatch, "/v1/files/bulk-move", req, &out)
	return out, err
}

// EmptyTrash permanently deletes everything the user has trashed.
func (c *Client) EmptyTrash(h http.Header) error {
	return c.request(h, http.MethodPost, "/v1/trash/empty", nil, nil)
}

// DownloadFilesZip streams a zip archive of the requested files, or of a
// single folder's subtree, as a raw response. The caller must close the
// returned response body. The archive name is available on
// resp.Header.Get("Content-Disposition").
func (c *Client) DownloadFilesZip(h http.Header, req DownloadFilesZipRequest) (*http.Response, error) {
	q := url.Values{}
	for _, id := range req.FileIDs {
		q.Add("ids", id)
	}
	for _, id := range req.FolderIDs {
		q.Add("folderIds", id)
	}
	return c.rawRequest(h, http.MethodGet, "/v1/files/zip?"+q.Encode(), nil, "")
}
