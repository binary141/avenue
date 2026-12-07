package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"strconv"
	"time"

	"avenue/backend/audit"
	"avenue/backend/db"
	"avenue/backend/logger"
	"avenue/backend/shared"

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

// recordUserAudit records one event of eventType for each body, all taken by
// the signed-in user of the request. Batch callers may pass zero bodies, which
// records nothing; an action with no detail is recorded by passing a nil body.
// Call it only after the action succeeded. If the user ID in the request can't
// be read, the events are dropped and the failure is logged, rather than
// recorded as anonymous.
func (s *Server) recordUserAudit(c *gin.Context, eventType audit.EventType, bodies ...map[string]any) {
	if len(bodies) == 0 {
		return
	}

	userIDStr, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		logger.Errorf("audit: unable to get user id for %s event: %v", eventType, err)
		return
	}
	userID, err := strconv.ParseInt(userIDStr, 10, 64)
	if err != nil {
		logger.Errorf("audit: unable to parse user id '%s' for %s event: %v", userIDStr, eventType, err)
		return
	}

	ip := c.ClientIP()
	events := make([]audit.Event, 0, len(bodies))
	for _, body := range bodies {
		events = append(events, audit.Event{
			Type:      eventType,
			UserID:    userID,
			IPAddress: ip,
			Body:      body,
		})
	}
	s.recordAudits(events...)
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

// recordShareAccess records a download through a public share link. The
// visitor is usually anonymous; if they are signed in, their ID is recorded.
// Checking the session needs a database read, so that happens in the
// background goroutine too; the request only reads the token from its headers
// and cookies.
func (s *Server) recordShareAccess(c *gin.Context, body map[string]any) {
	ip := c.ClientIP()
	token, _ := requestSessionToken(c, false)
	now := time.Now()

	go func() {
		defer recoverAuditPanic(1)

		var userID int64
		if token != "" {
			session, valid, err := db.IsValidSession(token)
			switch {
			case err != nil:
				logger.Errorf("audit: unable to check session for share access event: %v", err)
			case valid:
				userID = session.UserId
			}
		}

		s.writeAudits([]audit.Event{{
			Type:       audit.ShareLinkAccess,
			UserID:     userID,
			IPAddress:  ip,
			Body:       body,
			OccurredAt: now,
		}})
	}()
}
