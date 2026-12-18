package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net/http"
	"strconv"
	"time"

	"github.com/binary141/avenue/audit"
	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/gin-gonic/gin"
)

// auditTimeout bounds the background writes for one request. It is separate
// from the request context, which is cancelled as soon as the response is sent.
const auditTimeout = 10 * time.Second

// recordAudits writes events in a background goroutine, so the request that
// caused them isn't held up by the database. A failed write is logged rather
// than returned: the action has already happened and the response is decided.
func (s *Server) recordAudits(events ...audit.Event) {
	if len(events) == 0 {
		return
	}

	// Stamp the time now, not when the goroutine runs, so the audit time is
	// when the action happened.
	now := time.Now()
	for i := range events {
		if events[i].OccurredAt.IsZero() {
			events[i].OccurredAt = now
		}
	}

	go s.writeAudits(events)
}

// writeAudits stores events. It runs in its own goroutine, so it recovers from
// panics itself, and it gives each event the same deadline.
func (s *Server) writeAudits(events []audit.Event) {
	defer recoverAuditPanic(len(events))

	if s.audit == nil {
		logger.Errorf("audit: no auditor configured; dropping %d event(s)", len(events))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), auditTimeout)
	defer cancel()
	for _, event := range events {
		if err := s.audit.Record(ctx, event); err != nil {
			logger.Errorf("audit: unable to record %s event for user '%d': %v", event.Type, event.UserID, err)
		}
	}
}

// recoverAuditPanic must be deferred directly (recover only works there). It
// keeps a bad audit write from taking down the process.
func recoverAuditPanic(count int) {
	if r := recover(); r != nil {
		logger.Errorf("audit: recovered from panic recording %d event(s): %v", count, r)
	}
}

// recordAudit records one event of eventType for each body, taken by the
// caller of the request. Call it only after the action succeeded. Batch callers
// may pass zero bodies, which records nothing; an action with no detail is
// recorded by passing a nil body.
//
// The actor comes from the request: routes behind sessionCheck have the user in
// context, and public routes resolve the session token in the background, so
// anonymous visitors are recorded with user ID 0. Login is the exception: its
// actor isn't known from the request, so it uses recordAudits directly.
func (s *Server) recordAudit(c *gin.Context, eventType audit.EventType, bodies ...map[string]any) {
	if len(bodies) == 0 {
		return
	}

	ip := c.ClientIP()
	userIDStr, err := shared.GetUserIDFromContext(c.Request.Context())
	if err == nil {
		userID, err := strconv.ParseInt(userIDStr, 10, 64)
		if err != nil {
			logger.Errorf("audit: unable to parse user id '%s' for %s event: %v", userIDStr, eventType, err)
			return
		}
		s.recordAudits(auditEvents(eventType, userID, ip, bodies)...)
		return
	}

	// Public routes read the token here, but the session lookup is a database
	// read, so it happens in the background with the write.
	token, _ := requestSessionToken(c, false)
	events := auditEvents(eventType, 0, ip, bodies)
	go func() {
		defer recoverAuditPanic(len(events))

		userID := sessionUserID(token)
		for i := range events {
			events[i].UserID = userID
		}
		s.writeAudits(events)
	}()
}

// auditEvents builds one event per body, all with the same type, user, and IP.
func auditEvents(eventType audit.EventType, userID int64, ip string, bodies []map[string]any) []audit.Event {
	events := make([]audit.Event, 0, len(bodies))
	for _, body := range bodies {
		events = append(events, audit.Event{
			Type:      eventType,
			UserID:    userID,
			IPAddress: ip,
			Body:      body,
		})
	}
	return events
}

// sessionUserID returns the user ID for a session token, or 0 for an empty,
// unknown, or expired token. A database failure is logged and also gives 0, so
// the event is recorded as anonymous rather than dropped.
func sessionUserID(token string) int64 {
	if token == "" {
		return 0
	}
	session, valid, err := db.IsValidSession(token)
	if err != nil {
		logger.Errorf("audit: unable to check session for audit event: %v", err)
		return 0
	}
	if !valid {
		return 0
	}
	return session.UserId
}

// shareTokenRef identifies a share link in the audit log without storing its
// token, which grants access to the shared item. The hash is stable, so an
// admin holding the token can still find its events.
func shareTokenRef(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// auditBodies returns one body per id. Each holds that id under key, plus the
// entries of fields (which may be nil).
func auditBodies(key string, ids []string, fields map[string]any) []map[string]any {
	bodies := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		body := map[string]any{key: id}
		maps.Copy(body, fields)
		bodies = append(bodies, body)
	}
	return bodies
}

// ListAuditEvents returns one page of audit events, newest first. Route-level
// middleware restricts it to admins.
func (s *Server) ListAuditEvents(c *gin.Context) {
	var req sdk.ListAuditEventsRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		respond(c, http.StatusBadRequest, "invalid query", err)
		return
	}

	filter := audit.Filter{
		UserID: req.UserID,
		// One extra row tells us whether an older page exists without a second query.
		Limit: req.Limit + 1,
	}
	if req.Type != "" {
		eventType := audit.EventType(req.Type)
		if !eventType.Valid() {
			respond(c, http.StatusBadRequest, "unknown event type", nil)
			return
		}
		filter.Type = eventType
	}
	if req.Before != "" {
		cursor, err := audit.DecodeCursor(req.Before)
		if err != nil {
			respond(c, http.StatusBadRequest, "invalid cursor", err)
			return
		}
		filter.Before = &cursor
	}

	events, err := s.audit.List(c.Request.Context(), filter)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not list audit events", err)
		return
	}

	resp := sdk.ListAuditEventsResponse{Events: make([]sdk.AuditEvent, 0, min(len(events), req.Limit))}
	if len(events) > req.Limit {
		events = events[:req.Limit]
		resp.NextCursor = events[len(events)-1].Cursor().Encode()
	}
	for _, e := range events {
		resp.Events = append(resp.Events, sdk.AuditEvent{
			ID:         e.ID,
			Type:       string(e.Type),
			UserID:     e.UserID,
			UserEmail:  e.UserEmail,
			IPAddress:  e.IPAddress,
			Body:       e.Body,
			OccurredAt: e.OccurredAt,
		})
	}
	c.JSON(http.StatusOK, resp)
}

// ListAuditEventTypes returns every event type the server records, so the UI
// filter can't drift from the audit package.
func (s *Server) ListAuditEventTypes(c *gin.Context) {
	types := audit.EventTypes()
	names := make([]string, 0, len(types))
	for _, t := range types {
		names = append(names, string(t))
	}
	c.JSON(http.StatusOK, names)
}
