package sdk

import (
	"fmt"
	"net/http"
)

// CreateAPIToken creates a personal access token for the caller. The returned
// Token is shown only this once. Managing tokens needs a signed-in session;
// a request authenticated with a token gets a 403.
func (c *Client) CreateAPIToken(h http.Header, req CreateAPITokenRequest) (CreatedAPIToken, error) {
	var out CreatedAPIToken
	err := c.request(h, http.MethodPost, "/v1/user/tokens", req, &out)
	return out, err
}

// ListAPITokens lists the caller's personal access tokens, newest first,
// including expired ones until they are swept.
func (c *Client) ListAPITokens(h http.Header) ([]APIToken, error) {
	var out []APIToken
	err := c.request(h, http.MethodGet, "/v1/user/tokens", nil, &out)
	return out, err
}

// RevokeAPIToken deletes one of the caller's personal access tokens.
func (c *Client) RevokeAPIToken(h http.Header, tokenID int64) error {
	return c.request(h, http.MethodDelete, fmt.Sprintf("/v1/user/tokens/%d", tokenID), nil, nil)
}
