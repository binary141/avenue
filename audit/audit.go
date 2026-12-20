// Package audit records and reads back security-relevant actions such as
// logins, file changes, and sharing. Event types must match the seeded rows in
// audit_event_types (migration 0024).
package audit

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
)

// EventType names the kind of action an audit event records.
type EventType string

const (
	UserLogin       EventType = "user.login"
	UserLoginFailed EventType = "user.login_failed"
	UserLogout      EventType = "user.logout"
	UserDelete      EventType = "user.delete"
	UserRestore     EventType = "user.restore"
	UserPurge       EventType = "user.purge"

	FileUpload   EventType = "file.upload"
	FileDownload EventType = "file.download"
	FileRename   EventType = "file.rename"
	FileMove     EventType = "file.move"
	FileCopy     EventType = "file.copy"
	FileDelete   EventType = "file.delete"
	FileRestore  EventType = "file.restore"
	FilePurge    EventType = "file.purge"

	FolderCreate  EventType = "folder.create"
	FolderRename  EventType = "folder.rename"
	FolderMove    EventType = "folder.move"
	FolderCopy    EventType = "folder.copy"
	FolderDelete  EventType = "folder.delete"
	FolderRestore EventType = "folder.restore"
	FolderPurge   EventType = "folder.purge"

	ShareLinkCreate EventType = "share_link.create"
	ShareLinkUpdate EventType = "share_link.update"
	ShareLinkRevoke EventType = "share_link.revoke"
	ShareLinkAccess EventType = "share_link.access"

	UserShareCreate EventType = "user_share.create"
	UserShareUpdate EventType = "user_share.update"
	UserShareRevoke EventType = "user_share.revoke"

	APITokenCreate EventType = "api_token.create"
	APITokenRevoke EventType = "api_token.revoke"
)

// eventTypes lists every type the module accepts. Keep it in step with the
// seed rows in migration 0024.
var eventTypes = []EventType{
	UserLogin, UserLoginFailed, UserLogout, UserDelete, UserRestore, UserPurge,
	FileUpload, FileDownload, FileRename, FileMove, FileCopy, FileDelete, FileRestore, FilePurge,
	FolderCreate, FolderRename, FolderMove, FolderCopy, FolderDelete, FolderRestore, FolderPurge,
	ShareLinkCreate, ShareLinkUpdate, ShareLinkRevoke, ShareLinkAccess,
	UserShareCreate, UserShareUpdate, UserShareRevoke,
	APITokenCreate, APITokenRevoke,
}

// EventTypes returns every accepted event type, in the order they are defined.
func EventTypes() []EventType {
	return slices.Clone(eventTypes)
}

// DefaultListLimit is the number of events List returns when Filter.Limit is 0.
const DefaultListLimit = 100

// MaxListLimit caps Filter.Limit so one read can't load an unbounded number of
// rows from a log that only grows.
const MaxListLimit = 500

// Event is one recorded action. On input to Record, ID and UserEmail are
// ignored and a zero OccurredAt is replaced with the current time.
type Event struct {
	ID         int64
	Type       EventType
	UserID     int64  // 0 when no signed-in user took the action. User IDs start at 1.
	UserEmail  string // set by List from the users table; empty when UserID is 0
	IPAddress  string
	Body       map[string]any
	OccurredAt time.Time
}

// Cursor is a position in the newest-first ordering of events. Events are
// ordered by OccurredAt then ID, so the pair is unique and a page can resume
// exactly where the previous one ended, even when many events share a time.
type Cursor struct {
	OccurredAt time.Time
	ID         int64
}

// Cursor returns the position of e in the event ordering.
func (e Event) Cursor() Cursor {
	return Cursor{OccurredAt: e.OccurredAt, ID: e.ID}
}

// Encode returns an opaque token for the cursor, safe to put in a URL query.
func (c Cursor) Encode() string {
	raw := c.OccurredAt.UTC().Format(time.RFC3339Nano) + "|" + strconv.FormatInt(c.ID, 10)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// DecodeCursor parses a token produced by Cursor.Encode.
func DecodeCursor(token string) (Cursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return Cursor{}, fmt.Errorf("unable to decode audit cursor: %w", err)
	}
	timePart, idPart, ok := strings.Cut(string(raw), "|")
	if !ok {
		return Cursor{}, fmt.Errorf("unable to decode audit cursor: missing separator")
	}
	occurredAt, err := time.Parse(time.RFC3339Nano, timePart)
	if err != nil {
		return Cursor{}, fmt.Errorf("unable to decode audit cursor time '%s': %w", timePart, err)
	}
	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil || id < 1 {
		return Cursor{}, fmt.Errorf("unable to decode audit cursor id '%s'", idPart)
	}
	return Cursor{OccurredAt: occurredAt, ID: id}, nil
}

// Filter selects events for List. Zero values mean "don't filter on this".
type Filter struct {
	Type   EventType // empty matches every type
	UserID int64     // 0 matches every user, including anonymous events
	From   time.Time // inclusive; zero means no lower bound
	To     time.Time // exclusive; zero means no upper bound
	Before *Cursor   // only events strictly older than this; nil means the newest
	Limit  int       // 0 uses DefaultListLimit; must not exceed MaxListLimit
}

// Auditor records events and reads them back, newest first.
type Auditor interface {
	Record(ctx context.Context, event Event) error
	List(ctx context.Context, filter Filter) ([]Event, error)
}

type sqlAuditor struct {
	db *sqlx.DB
}

// New returns an Auditor backed by the audit_events table in db.
func New(db *sqlx.DB) Auditor {
	return &sqlAuditor{db: db}
}

// Valid reports whether t is one of the types the module accepts.
func (t EventType) Valid() bool {
	return slices.Contains(eventTypes, t)
}

// Record stores event. It rejects unknown event types before touching the
// database.
func (a *sqlAuditor) Record(ctx context.Context, event Event) error {
	if !event.Type.Valid() {
		return fmt.Errorf("unable to record audit event: unknown type '%s'", event.Type)
	}

	body := event.Body
	if body == nil {
		body = map[string]any{}
	}
	bodyJSON, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("unable to encode audit body for type '%s': %w", event.Type, err)
	}

	occurredAt := event.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = time.Now()
	}

	// Zero UserID means no user, stored as NULL so anonymous events don't
	// reference a real account.
	var userID sql.NullInt64
	if event.UserID != 0 {
		userID = sql.NullInt64{Int64: event.UserID, Valid: true}
	}

	_, err = a.db.ExecContext(ctx, `
		INSERT INTO audit_events (event_type_id, user_id, ip_address, body, occurred_at)
		VALUES ((SELECT id FROM audit_event_types WHERE name = $1), $2, $3, $4, $5)
	`, string(event.Type), userID, event.IPAddress, bodyJSON, occurredAt)
	if err != nil {
		return fmt.Errorf("unable to record audit event of type '%s' for user '%d': %w", event.Type, event.UserID, err)
	}
	return nil
}

// List returns events matching filter, newest first. Conditions are added only
// for the fields that are set, so the query never needs an OR to make a filter
// optional.
func (a *sqlAuditor) List(ctx context.Context, filter Filter) ([]Event, error) {
	limit, err := listLimit(filter.Limit)
	if err != nil {
		return nil, err
	}
	if filter.Type != "" && !filter.Type.Valid() {
		return nil, fmt.Errorf("unable to list audit events: unknown type '%s'", filter.Type)
	}
	if !filter.From.IsZero() && !filter.To.IsZero() && !filter.To.After(filter.From) {
		return nil, fmt.Errorf("unable to list audit events: to '%s' is not after from '%s'",
			filter.To.Format(time.RFC3339), filter.From.Format(time.RFC3339))
	}

	var clauses []string
	var args []any
	addArg := func(clause string, value any) {
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf(clause, len(args)))
	}
	if filter.Type != "" {
		addArg("t.name = $%d", string(filter.Type))
	}
	if filter.UserID != 0 {
		addArg("e.user_id = $%d", filter.UserID)
	}
	if !filter.From.IsZero() {
		addArg("e.occurred_at >= $%d", filter.From)
	}
	if !filter.To.IsZero() {
		addArg("e.occurred_at < $%d", filter.To)
	}
	if filter.Before != nil {
		// Row comparison, not occurred_at alone: events can share a timestamp,
		// and the id breaks the tie so no event is skipped or repeated.
		args = append(args, filter.Before.OccurredAt, filter.Before.ID)
		clauses = append(clauses, fmt.Sprintf("(e.occurred_at, e.id) < ($%d, $%d)", len(args)-1, len(args)))
	}

	// Users are soft-deleted, so their email is still available for events they
	// made earlier. Anonymous events have no user and so no email.
	query := `
		SELECT e.id, t.name, COALESCE(e.user_id, 0), COALESCE(u.email, ''), e.ip_address, e.body, e.occurred_at
		FROM audit_events e
		JOIN audit_event_types t ON t.id = e.event_type_id
		LEFT JOIN users u ON u.id = e.user_id`
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, limit)
	query += fmt.Sprintf(" ORDER BY e.occurred_at DESC, e.id DESC LIMIT $%d", len(args))

	rows, err := a.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("unable to list audit events: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	events := make([]Event, 0, limit)
	for rows.Next() {
		event, err := scanEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("unable to list audit events: %w", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("unable to list audit events: %w", err)
	}
	return events, nil
}

// listLimit applies the default and rejects limits above the cap rather than
// silently clamping them.
func listLimit(limit int) (int, error) {
	if limit < 0 {
		return 0, fmt.Errorf("unable to list audit events: limit '%d' is negative", limit)
	}
	if limit == 0 {
		return DefaultListLimit, nil
	}
	if limit > MaxListLimit {
		return 0, fmt.Errorf("unable to list audit events: limit '%d' exceeds max '%d'", limit, MaxListLimit)
	}
	return limit, nil
}

// rowScanner is satisfied by *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanEvent(row rowScanner) (Event, error) {
	var (
		event     Event
		eventType string
		bodyJSON  []byte
	)
	err := row.Scan(&event.ID, &eventType, &event.UserID, &event.UserEmail, &event.IPAddress, &bodyJSON, &event.OccurredAt)
	if err != nil {
		return event, fmt.Errorf("unable to scan audit event: %w", err)
	}
	event.Type = EventType(eventType)

	if err := json.Unmarshal(bodyJSON, &event.Body); err != nil {
		return event, fmt.Errorf("unable to decode body of audit event '%d': %w", event.ID, err)
	}
	if event.Body == nil {
		event.Body = map[string]any{}
	}
	return event, nil
}
