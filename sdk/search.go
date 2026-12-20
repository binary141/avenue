package sdk

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// SearchTimeFormat is the format of the CreatedAfter/CreatedBefore query
// values. It is the same as time.RFC3339; struct tags can't reference
// constants, so keep the time_format tags below in sync.
const SearchTimeFormat = time.RFC3339

// MaxSearchExtensions caps how many extensions one search may filter on. The
// max in the Extensions binding tag is this value; struct tags can't reference
// constants, so keep them in sync.
const MaxSearchExtensions = 50

// MaxSearchPage is the highest page a search may ask for, which keeps the
// row offset well inside an int. The max in the Page binding tag is this
// value; keep them in sync.
const MaxSearchPage = 100000

// SearchFilesRequest searches files by name and filters (GET /v1/files). All
// fields are optional; an empty request lists every file in the caller's
// drive.
//
// FolderID limits the search to that folder and everything under it, which
// may be a folder shared with the caller. Without it the search covers the
// caller's own drive. Trashed files are never included.
type SearchFilesRequest struct {
	// Query matches anywhere in the file name, ignoring case.
	Query    string `form:"q" binding:"max=255"`
	FolderID string `form:"folderId" binding:"omitempty,uuid"`
	// Extensions keeps files with any of these extensions: lowercase, without
	// the dot. "" matches files with no extension.
	Extensions []string `form:"ext" binding:"max=50,dive,max=32"`
	// MinSize and MaxSize bound the file size in bytes, inclusive. MaxSize is
	// a pointer because 0 is a real bound (empty files).
	MinSize int64  `form:"minSize" binding:"min=0"`
	MaxSize *int64 `form:"maxSize" binding:"omitempty,min=0"`
	// CreatedAfter is inclusive, CreatedBefore exclusive. Zero means no bound.
	CreatedAfter  time.Time `form:"createdAfter" time_format:"2006-01-02T15:04:05Z07:00"`
	CreatedBefore time.Time `form:"createdBefore" time_format:"2006-01-02T15:04:05Z07:00"`
	// Page is 1-based; 0 means the first page, and MaxSearchPage the last
	// one allowed. Limit 0 means the server default; its max is the server's
	// page limit.
	Page   int           `form:"page" binding:"min=0,max=100000"`
	Limit  int           `form:"limit" binding:"min=0,max=200"`
	Sort   SortDirection `form:"sort" binding:"omitempty,oneof=asc desc"`
	SortBy SortBy        `form:"sortBy" binding:"omitempty,oneof=name size date"`
}

// query encodes the request as a URL query string, omitting unset fields.
func (r SearchFilesRequest) query() string {
	q := url.Values{}
	if r.Query != "" {
		q.Set("q", r.Query)
	}
	if r.FolderID != "" {
		q.Set("folderId", r.FolderID)
	}
	for _, ext := range r.Extensions {
		q.Add("ext", ext)
	}
	if r.MinSize > 0 {
		q.Set("minSize", strconv.FormatInt(r.MinSize, 10))
	}
	if r.MaxSize != nil {
		q.Set("maxSize", strconv.FormatInt(*r.MaxSize, 10))
	}
	if !r.CreatedAfter.IsZero() {
		q.Set("createdAfter", r.CreatedAfter.Format(SearchTimeFormat))
	}
	if !r.CreatedBefore.IsZero() {
		q.Set("createdBefore", r.CreatedBefore.Format(SearchTimeFormat))
	}
	if r.Page > 0 {
		q.Set("page", strconv.Itoa(r.Page))
	}
	if r.Limit > 0 {
		q.Set("limit", strconv.Itoa(r.Limit))
	}
	if r.Sort != "" {
		q.Set("sort", string(r.Sort))
	}
	if r.SortBy != "" {
		q.Set("sortBy", string(r.SortBy))
	}
	return q.Encode()
}

// MaxLegacySearchResults caps the results of the deprecated path-based
// search routes, which return one unpaged list.
const MaxLegacySearchResults = 200

// LegacySearchPathRequest is the path of the deprecated search routes,
// /v1/folder/files/:fileName and /v1/folder/:folderID/files/:fileName. An
// empty FolderID searches the whole drive.
type LegacySearchPathRequest struct {
	FolderID string `uri:"folderID" binding:"omitempty,uuid"`
	FileName string `uri:"fileName" binding:"required,max=255"`
}

// SearchResult is a file a search found. Parent is its folder's UUID and
// FolderName that folder's name, both "" for a file in the drive root.
type SearchResult struct {
	File
	FolderName string `json:"folder_name"`
}

// V1SearchFilesResponse is one page of search results.
type V1SearchFilesResponse struct {
	Items []SearchResult `json:"items"`
	Page  int            `json:"page"`
	Limit int            `json:"limit"`
	Total int            `json:"total"`
}

// FindFiles searches the caller's files (see SearchFilesRequest). Results
// are ordered by name unless req.SortBy says otherwise.
func (c *Client) FindFiles(h http.Header, req SearchFilesRequest) (V1SearchFilesResponse, error) {
	var out V1SearchFilesResponse
	err := c.request(h, http.MethodGet, "/v1/files?"+req.query(), nil, &out)
	return out, err
}

// SearchFiles searches by file name in folderID and everything under it, or
// in the whole drive when folderID is "". It returns at most
// MaxLegacySearchResults files, ordered by name.
//
// Deprecated: use FindFiles, which pages its results and adds type, size and
// date filters.
func (c *Client) SearchFiles(h http.Header, folderID, fileName string) ([]File, error) {
	var out []File
	path := fmt.Sprintf("/v1/folder/files/%s", url.PathEscape(fileName))
	if folderID != "" {
		path = fmt.Sprintf("/v1/folder/%s/files/%s", folderID, url.PathEscape(fileName))
	}
	err := c.request(h, http.MethodGet, path, nil, &out)
	return out, err
}
