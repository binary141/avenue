package sdk

import "net/http"

// GetStorage returns a breakdown of the storage the caller's drive uses: by
// file type, by root folder, and its largest files.
func (c *Client) GetStorage(h http.Header) (V1StorageResponse, error) {
	var out V1StorageResponse
	err := c.request(h, http.MethodGet, "/v1/storage", nil, &out)
	return out, err
}
