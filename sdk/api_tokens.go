package sdk

import (
	"fmt"
	"net/http"
	"time"
)

// APITokenPrefix starts every personal access token. Send a token as
// "Authorization: Token <token>", the same header a session uses.
const APITokenPrefix = "avt_"

// MaxAPITokens caps how many unexpired tokens one user may hold.
const MaxAPITokens = 50

// APIToken is a personal access token as listed to its owner. The token
// itself is only returned once, by CreateAPIToken. Prefix is its first
// characters, to tell tokens apart.
type APIToken struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  *time.Time `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	LastUsedIP string     `json:"lastUsedIp"`
}

// CreatedAPIToken is the response to creating a token: the token's details
// plus the token itself, which can't be retrieved again.
type CreatedAPIToken struct {
	APIToken
	Token string `json:"token"`
}

// CreateAPITokenRequest creates a personal access token. ExpiresAt must be in
// the future; omit it for a token that never expires.
type CreateAPITokenRequest struct {
	Name      string     `json:"name" binding:"required,min=1,max=64"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// APITokenPathRequest names the token in /v1/user/tokens/:tokenID.
type APITokenPathRequest struct {
	TokenID int64 `uri:"tokenID" binding:"required,min=1"`
}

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
