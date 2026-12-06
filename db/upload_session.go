package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ErrOverlappingChunk is returned by RecordUploadChunk when a chunk's byte
// range partially overlaps a different range already recorded for the same
// session — a sign of a misbehaving client, since honest retries always
// resend the exact same [start, end) they sent before.
var ErrOverlappingChunk = errors.New("chunk range overlaps a previously received range")

// UploadSession tracks an in-progress chunked upload. Its id doubles as the
// eventual file's UUID once the upload completes, so the blob can be written
// straight to its final sharded path (shared.BlobPath(id)) without a rename.
type UploadSession struct {
	ID            string
	UserID        int64
	Name          string
	Extension     string
	Parent        string
	TotalSize     int64
	BytesReceived int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// CreateUploadSession starts a new chunked upload and returns the session
// (its ID is the future file UUID).
func CreateUploadSession(userID int64, name, extension, parent string, totalSize int64) (*UploadSession, error) {
	s := UploadSession{
		ID:        uuid.NewString(),
		UserID:    userID,
		Name:      name,
		Extension: extension,
		Parent:    parent,
		TotalSize: totalSize,
	}
	err := DB.QueryRow(`
		INSERT INTO upload_sessions (id, user_id, name, extension, parent, total_size)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING created_at, updated_at
	`, s.ID, userID, name, extension, parent, totalSize).Scan(&s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("unable to create upload session (userID '%d', name '%s', extension '%s', parent '%s'): %w", userID, name, extension, parent, err)
	}
	return &s, nil
}

// GetUploadSession fetches an upload session owned by userID.
func GetUploadSession(id string, userID int64) (*UploadSession, error) {
	var s UploadSession
	err := DB.QueryRow(`
		SELECT id, user_id, name, extension, parent, total_size, bytes_received, created_at, updated_at
		FROM upload_sessions WHERE id=$1 AND user_id=$2
	`, id, userID).Scan(&s.ID, &s.UserID, &s.Name, &s.Extension, &s.Parent, &s.TotalSize, &s.BytesReceived, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("unable to get upload session (id '%s'): %w", id, err)
	}
	return &s, nil
}

// ChunkRange is a byte range [Start, End) of a file that has already been
// received for an in-progress upload session.
type ChunkRange struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

// RecordUploadChunk records that the byte range [start, end) has been
// received for session id, and returns the total distinct bytes received
// across the whole session so far. It's idempotent — a chunk resent at the
// same offset (e.g. after a client-side retry timeout that actually
// succeeded) is a no-op rather than double-counted — which is what lets
// several chunks for the same session be in flight, and retried,
// concurrently instead of requiring strict in-order arrival.
//
// A range that partially overlaps a different range already recorded (never
// sent by this project's own clients, which always chunk on fixed
// boundaries, but not otherwise ruled out by the request itself) is rejected
// with ErrOverlappingChunk instead of being written — without this check,
// two overlapping-but-distinct ranges could sum to total_size while a real
// gap remains in the file, letting CompleteUpload finalize on missing bytes.
// The session row is locked for the duration of the check-then-insert so
// concurrent chunk requests for the same session can't race past it.
func RecordUploadChunk(id string, userID int64, start, end int64) (int64, error) {
	tx, err := DB.Beginx()
	if err != nil {
		return 0, fmt.Errorf("unable to record upload chunk (id '%s', userID '%d'): %w", id, userID, err)
	}
	defer tx.Rollback()

	var exists bool
	if err := tx.Get(&exists, `SELECT EXISTS(SELECT 1 FROM upload_sessions WHERE id=$1 AND user_id=$2 FOR UPDATE)`, id, userID); err != nil {
		return 0, fmt.Errorf("unable to record upload chunk (id '%s', userID '%d'): %w", id, userID, err)
	}
	if !exists {
		return 0, sql.ErrNoRows
	}

	var overlaps bool
	if err := tx.Get(&overlaps, `
		SELECT EXISTS(
			SELECT 1 FROM upload_session_chunks
			WHERE session_id=$1 AND start_offset < $3 AND end_offset > $2
			AND NOT (start_offset=$2 AND end_offset=$3)
		)
	`, id, start, end); err != nil {
		return 0, fmt.Errorf("unable to record upload chunk (id '%s', userID '%d'): %w", id, userID, err)
	}
	if overlaps {
		return 0, ErrOverlappingChunk
	}

	if _, err := tx.Exec(`
		INSERT INTO upload_session_chunks (session_id, start_offset, end_offset)
		VALUES ($1, $2, $3)
		ON CONFLICT (session_id, start_offset) DO NOTHING
	`, id, start, end); err != nil {
		return 0, fmt.Errorf("unable to record upload chunk (id '%s', userID '%d'): %w", id, userID, err)
	}

	var total int64
	if err := tx.Get(&total, `SELECT COALESCE(SUM(end_offset - start_offset), 0) FROM upload_session_chunks WHERE session_id=$1`, id); err != nil {
		return 0, fmt.Errorf("unable to record upload chunk (id '%s', userID '%d'): %w", id, userID, err)
	}
	if _, err := tx.Exec(`UPDATE upload_sessions SET bytes_received=$2, updated_at=now() WHERE id=$1`, id, total); err != nil {
		return 0, fmt.Errorf("unable to record upload chunk (id '%s', userID '%d'): %w", id, userID, err)
	}

	return total, tx.Commit()
}

// ListUploadSessionChunks returns every byte range accepted so far for
// session id, ordered by offset, so a resuming client can skip chunks it
// already sent instead of just resuming from a contiguous prefix.
func ListUploadSessionChunks(id string, userID int64) ([]ChunkRange, error) {
	rows, err := DB.Query(`
		SELECT c.start_offset, c.end_offset
		FROM upload_session_chunks c
		JOIN upload_sessions s ON s.id = c.session_id
		WHERE c.session_id=$1 AND s.user_id=$2
		ORDER BY c.start_offset
	`, id, userID)
	if err != nil {
		return nil, fmt.Errorf("unable to list upload session chunks (id '%s'): %w", id, err)
	}
	defer rows.Close()

	ranges := []ChunkRange{}
	for rows.Next() {
		var r ChunkRange
		if err := rows.Scan(&r.Start, &r.End); err != nil {
			return nil, fmt.Errorf("unable to list upload session chunks (id '%s'): %w", id, err)
		}
		ranges = append(ranges, r)
	}
	return ranges, rows.Err()
}

// DeleteUploadSession removes an upload session row (its blob is the
// caller's responsibility).
func DeleteUploadSession(id string, userID int64) error {
	_, err := DB.Exec(`DELETE FROM upload_sessions WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return fmt.Errorf("unable to delete upload session (id '%s', userID '%d'): %w", id, userID, err)
	}
	return nil
}

// ListExpiredUploadSessions returns upload sessions that haven't received a
// chunk since before cutoff, for the sweeper to purge abandoned uploads.
func ListExpiredUploadSessions(cutoff time.Time) ([]UploadSession, error) {
	rows, err := DB.Query(`
		SELECT id, user_id, name, extension, parent, total_size, bytes_received, created_at, updated_at
		FROM upload_sessions WHERE updated_at < $1
		ORDER BY updated_at, id
	`, cutoff)
	if err != nil {
		return nil, fmt.Errorf("unable to list expired upload sessions: %w", err)
	}
	defer rows.Close()

	var sessions []UploadSession
	for rows.Next() {
		var s UploadSession
		if err := rows.Scan(&s.ID, &s.UserID, &s.Name, &s.Extension, &s.Parent, &s.TotalSize, &s.BytesReceived, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, fmt.Errorf("unable to list expired upload sessions: %w", err)
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}
