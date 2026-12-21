package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Client types recorded on a session. They must match the seeded rows in
// session_types (migration 0020), which sessions.client_type references.
const (
	ClientTypeWeb    = "web"
	ClientTypeMobile = "mobile"
	ClientTypeCLI    = "cli"
)

// sessionSelect is the column list and FROM/JOIN clause scanSession reads;
// append a WHERE clause.
const sessionSelect = `s.id, s.token_hash, s.expires_at, s.is_valid, s.user_id, s.created_at, COALESCE(s.user_agent,''), COALESCE(s.ip_address,''), st.name
	FROM sessions s
	JOIN session_types st ON st.id = s.session_type_id `

// rowScanner is satisfied by both *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

type Session struct {
	ID int64 `json:"id"`
	// SessionID is the raw token the client authenticates with. Only its
	// hash is stored, so it is set by CreateSession and empty when read back.
	SessionID string `json:"-"`
	// TokenHash is HashToken(SessionID), as stored.
	TokenHash  string    `json:"-"`
	ExpiresAt  int64     `json:"expiresAt"`
	IsValid    bool      `json:"isValid"`
	UserId     int64     `json:"userID"`
	CreatedAt  time.Time `json:"createdAt"`
	UserAgent  string    `json:"userAgent"`
	IPAddress  string    `json:"ipAddress"`
	ClientType string    `json:"clientType"`
}

// CreateSession starts a session of clientType that expires window from now.
func CreateSession(userId int64, userAgent, ipAddress, clientType string, window time.Duration) (Session, error) {
	s := Session{
		SessionID:  uuid.NewString(),
		ExpiresAt:  time.Now().Add(window).Unix(),
		IsValid:    true,
		UserId:     userId,
		UserAgent:  userAgent,
		IPAddress:  ipAddress,
		ClientType: clientType,
	}

	// The session_type_id subquery returns NULL for an unknown name, which the
	// NOT NULL constraint rejects, so a bad clientType can't be stored.
	err := DB.QueryRow(`
		INSERT INTO sessions (token_hash, expires_at, is_valid, user_id, user_agent, ip_address, session_type_id)
		VALUES ($1, $2, $3, $4, $5, $6, (SELECT id FROM session_types WHERE name = $7))
		RETURNING id, created_at
	`, HashToken(s.SessionID), s.ExpiresAt, s.IsValid, s.UserId, s.UserAgent, s.IPAddress, s.ClientType).Scan(&s.ID, &s.CreatedAt)
	if err != nil {
		return s, fmt.Errorf("unable to create session (userId '%d', clientType '%s'): %w", userId, clientType, err)
	}
	return s, nil
}

func scanSession(row rowScanner) (Session, error) {
	var s Session
	err := row.Scan(&s.ID, &s.TokenHash, &s.ExpiresAt, &s.IsValid, &s.UserId, &s.CreatedAt, &s.UserAgent, &s.IPAddress, &s.ClientType)
	if err != nil {
		return s, fmt.Errorf("unable to scan session: %w", err)
	}
	return s, nil
}

// ListSessionsForUser returns the user's active (valid, unexpired) sessions,
// most recently created first.
func ListSessionsForUser(userID int64) ([]Session, error) {
	rows, err := DB.Query(`
		SELECT `+sessionSelect+`
		WHERE s.user_id = $1 AND s.is_valid = true AND s.expires_at >= $2
		ORDER BY s.created_at DESC, s.id DESC
	`, userID, time.Now().Unix())
	if err != nil {
		return nil, fmt.Errorf("unable to list sessions for user: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var sessions []Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("unable to list sessions for user: %w", err)
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

// DeleteSessionByIDForUser removes a single session by its row ID, scoped to
// userID so a caller can only revoke their own sessions.
func DeleteSessionByIDForUser(id, userID int64) error {
	_, err := DB.Exec(`DELETE FROM sessions WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return fmt.Errorf("unable to delete session by id for user (id '%d', userID '%d'): %w", id, userID, err)
	}
	return nil
}

// IsValidSession looks up the session for token and reports whether it is
// valid and unexpired. An unknown token is (Session{}, false, nil); only real
// database failures return an error, so callers can tell "log in again" from
// "the database is down".
func IsValidSession(token string) (Session, bool, error) {
	s, err := scanSession(DB.QueryRow(`SELECT `+sessionSelect+` WHERE s.token_hash = $1`, HashToken(token)))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, fmt.Errorf("unable to look up session: %w", err)
	}
	return s, s.IsValid && s.ExpiresAt >= time.Now().Unix(), nil
}

// UpdateSession saves the session's new expiry.
func UpdateSession(session Session) error {
	_, err := DB.Exec(
		`UPDATE sessions SET expires_at=$2 WHERE id=$1`,
		session.ID, session.ExpiresAt,
	)
	if err != nil {
		return fmt.Errorf("unable to update session: %w", err)
	}
	return nil
}

func DeleteSession(token string) error {
	_, err := DB.Exec(`DELETE FROM sessions WHERE token_hash=$1`, HashToken(token))
	if err != nil {
		return fmt.Errorf("unable to delete session: %w", err)
	}
	return nil
}

// DeleteOtherSessions removes all sessions for the given user except the one
// identified by exceptToken. Used to revoke other sessions on password change
// while keeping the session that made the change logged in.
func DeleteOtherSessions(userID int64, exceptToken string) error {
	_, err := DB.Exec(`DELETE FROM sessions WHERE user_id=$1 AND token_hash<>$2`, userID, HashToken(exceptToken))
	if err != nil {
		return fmt.Errorf("unable to delete other sessions (userID '%d'): %w", userID, err)
	}
	return nil
}

// SignOutEverywhere removes every session and API token of the given user,
// for account changes (disabling, deleting, a password reset) that must cut
// off all of the user's access.
func SignOutEverywhere(userID int64) error {
	tx, err := DB.Begin()
	if err != nil {
		return fmt.Errorf("unable to sign out user everywhere (userID '%d'): %w", userID, err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, statement := range []string{
		`DELETE FROM sessions WHERE user_id=$1`,
		`DELETE FROM api_tokens WHERE user_id=$1`,
	} {
		if _, err := tx.Exec(statement, userID); err != nil {
			return fmt.Errorf("unable to sign out user everywhere (userID '%d', statement '%s'): %w", userID, statement, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("unable to sign out user everywhere (userID '%d'): %w", userID, err)
	}
	return nil
}

// DeleteExpiredSessions removes every session that is expired or has been
// marked invalid, and returns how many rows were removed. Both conditions
// remove the row independently, so the OR here is a plain union and not a
// nullable-filter pattern.
func DeleteExpiredSessions() (int64, error) {
	res, err := DB.Exec(`DELETE FROM sessions WHERE expires_at < $1 OR is_valid = false`, time.Now().Unix())
	if err != nil {
		return 0, fmt.Errorf("unable to delete expired sessions: %w", err)
	}
	return res.RowsAffected()
}
