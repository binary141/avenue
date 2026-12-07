package sdk

import (
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// AuditEvent is one recorded action. Type is one of the audit package's event
// types, e.g. "file.upload". UserID is 0 for actions with no signed-in user,
// such as anonymous share-link access; UserEmail is empty in that case.
type AuditEvent struct {
	ID         int64          `json:"id"`
	Type       string         `json:"type"`
	UserID     int64          `json:"userId"`
	UserEmail  string         `json:"userEmail"`
	IPAddress  string         `json:"ipAddress"`
	Body       map[string]any `json:"body"`
	OccurredAt time.Time      `json:"occurredAt"`
}

// ListAuditEventsRequest selects one page of audit events, newest first. Zero
// values are left out of the query so the server applies its defaults.
type ListAuditEventsRequest struct {
	// Type restricts results to one event type, e.g. "file.upload". Empty
	// matches every type.
	Type string `form:"type"`
	// UserID restricts results to one user. Zero matches every user.
	UserID int64 `form:"userId" binding:"omitempty,min=1"`
	// Before is the NextCursor from a previous page. Empty starts at the newest.
	Before string `form:"before"`
	// Limit is the page size: 25 when unset, at most 100.
	Limit int `form:"limit,default=25" binding:"min=1,max=100"`
}

// ListAuditEventsResponse is one page of audit events. NextCursor is empty on
// the last page; otherwise pass it as Before to fetch the next, older, page.
type ListAuditEventsResponse struct {
	Events     []AuditEvent `json:"events"`
	NextCursor string       `json:"nextCursor,omitempty"`
}

// query encodes the request as a URL query string, omitting unset fields.
func (r ListAuditEventsRequest) query() string {
	q := url.Values{}
	if r.Type != "" {
		q.Set("type", r.Type)
	}
	if r.UserID > 0 {
		q.Set("userId", strconv.FormatInt(r.UserID, 10))
	}
	if r.Before != "" {
		q.Set("before", r.Before)
	}
	if r.Limit > 0 {
		q.Set("limit", strconv.Itoa(r.Limit))
	}
	return q.Encode()
}

// ListAuditEvents returns one page of audit events. Requires an admin caller.
func (c *Client) ListAuditEvents(h http.Header, req ListAuditEventsRequest) (ListAuditEventsResponse, error) {
	var out ListAuditEventsResponse
	err := c.request(h, http.MethodGet, "/v1/audit/events?"+req.query(), nil, &out)
	return out, err
}

// ListAuditEventTypes returns every event type the server records, for use in
// filters. Requires an admin caller.
func (c *Client) ListAuditEventTypes(h http.Header) ([]string, error) {
	var out []string
	err := c.request(h, http.MethodGet, "/v1/audit/event-types", nil, &out)
	return out, err
}
