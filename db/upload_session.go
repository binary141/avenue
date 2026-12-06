package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"avenue/backend/sdk"

	"github.com/google/uuid"
)

// ErrOverlappingChunk is returned by RecordUploadChunk when a chunk's byte
// range partially overlaps a different range already recorded for the same
// session — a sign of a misbehaving client, since honest retries always
// resend the exact same [start, end) they sent before.
var ErrOverlappingChunk = errors.New("chunk range overlaps a previously received range")

// ErrUploadIncomplete is returned by CompleteUploadSession when not every byte
// of the upload has been received.
var ErrUploadIncomplete = errors.New("upload is not complete")

// ErrQuotaExceeded is returned by CompleteUploadSession when adding the file
// would push its owner over their storage quota.
var ErrQuotaExceeded = errors.New("storage quota exceeded")

// UploadSession tracks an in-progress chunked upload. Its id doubles as the
// eventual file's UUID once the upload completes, so the blob can be written
// straight to its final sharded path (shared.BlobPath(id)) without a rename.
type UploadSession struct {
	ID            string    `db:"id"`
	UserID        int64     `db:"user_id"`
	Name          string    `db:"name"`
	Extension     string    `db:"extension"`
	Parent        string    `db:"parent"`
	TotalSize     int64     `db:"total_size"`
	BytesReceived int64     `db:"bytes_received"`
	CreatedAt     time.Time `db:"created_at"`
	UpdatedAt     time.Time `db:"updated_at"`
}

const uploadSessionColumns = `id, user_id, name, extension, parent, total_size, bytes_received, created_at, updated_at`

// overlappingChunkExists is a SELECT-list expression, true when a recorded
// range of session $1 partially overlaps the chunk [$2, $3) without being that
// exact range. Both CheckUploadChunk and RecordUploadChunk use it.
const overlappingChunkExists = `EXISTS(
	SELECT 1 FROM upload_session_chunks
	WHERE session_id=$1 AND start_offset < $3 AND end_offset > $2
	AND NOT (start_offset=$2 AND end_offset=$3)
)`

// CreateUploadSession starts a new chunked upload and returns the session
// (its ID is the future file UUID).
func CreateUploadSession(userID int64, name, extension, parent string, totalSize int64) (UploadSession, error) {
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
		return UploadSession{}, fmt.Errorf("unable to create upload session (userID '%d', name '%s', extension '%s', parent '%s'): %w", userID, name, extension, parent, err)
	}
	return s, nil
}

// GetUploadSession fetches an upload session owned by userID. The error wraps
// sql.ErrNoRows if there is no such session.
func GetUploadSession(id string, userID int64) (UploadSession, error) {
	var s UploadSession
	err := DB.Get(&s, `SELECT `+uploadSessionColumns+` FROM upload_sessions WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return UploadSession{}, fmt.Errorf("unable to get upload session (id '%s'): %w", id, err)
	}
	return s, nil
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
	if err := tx.Get(&overlaps, `SELECT `+overlappingChunkExists, id, start, end); err != nil {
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

// CompleteUploadSession atomically turns a finished upload session into a
// file: it locks the session row (so a concurrent complete can't create the
// file twice), re-checks that every byte arrived and that file.CreatedBy's
// quota still has room (usage may have grown since the upload began), inserts
// the file, applies its size to the owner's usage and deletes the session.
// Returns sql.ErrNoRows if the session is gone, ErrUploadIncomplete or
// ErrQuotaExceeded as described.
func CompleteUploadSession(id string, userID int64, file *sdk.File) error {
	tx, err := DB.Beginx()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var total, received int64
	if err := tx.QueryRow(
		`SELECT total_size, bytes_received FROM upload_sessions WHERE id=$1 AND user_id=$2 FOR UPDATE`,
		id, userID,
	).Scan(&total, &received); err != nil {
		return err
	}
	if received != total {
		return ErrUploadIncomplete
	}

	var quota, used int64
	if err := tx.QueryRow(
		`SELECT quota, space_used FROM users WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`,
		file.CreatedBy,
	).Scan(&quota, &used); err != nil {
		return err
	}
	if quota != 0 && used+file.FileSize > quota {
		return ErrQuotaExceeded
	}

	if err := createFileTx(tx, file); err != nil {
		return err
	}

	if _, err := tx.Exec(`DELETE FROM upload_sessions WHERE id=$1 AND user_id=$2`, id, userID); err != nil {
		return err
	}

	return tx.Commit()
}

// CheckUploadChunk reports whether [start, end) is an exact repeat of a
// recorded range for session id (duplicate), or returns ErrOverlappingChunk if
// it partially overlaps one. It is read-only and exists only so UploadChunk
// can refuse a chunk before any of its bytes touch the blob: once a chunk is
// written in place it can't be taken back. RecordUploadChunk repeats the
// overlap check under a row lock, which is what actually guards the session.
func CheckUploadChunk(id string, userID int64, start, end int64) (bool, error) {
	var overlaps, duplicate bool
	err := DB.QueryRow(`
		SELECT
			`+overlappingChunkExists+`,
			EXISTS(SELECT 1 FROM upload_session_chunks
			       WHERE session_id=$1 AND start_offset=$2 AND end_offset=$3)
		WHERE EXISTS(SELECT 1 FROM upload_sessions WHERE id=$1 AND user_id=$4)
	`, id, start, end, userID).Scan(&overlaps, &duplicate)
	if err != nil {
		return false, err
	}
	if overlaps {
		return false, ErrOverlappingChunk
	}
	return duplicate, nil
}

// ListUploadSessionChunks returns every byte range accepted so far for
// session id, ordered by offset, so a resuming client can skip chunks it
// already sent instead of just resuming from a contiguous prefix.
func ListUploadSessionChunks(id string, userID int64) ([]sdk.UploadChunkRange, error) {
	ranges := []sdk.UploadChunkRange{}
	// The aliases match sdk.UploadChunkRange's field names, which sqlx maps
	// lowercased; "end" needs quoting as it is a reserved word.
	err := DB.Select(&ranges, `
		SELECT c.start_offset AS start, c.end_offset AS "end"
		FROM upload_session_chunks c
		JOIN upload_sessions s ON s.id = c.session_id
		WHERE c.session_id=$1 AND s.user_id=$2
		ORDER BY c.start_offset
	`, id, userID)
	if err != nil {
		return nil, fmt.Errorf("unable to list upload session chunks (id '%s'): %w", id, err)
	}
	return ranges, nil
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
	sessions := []UploadSession{}
	err := DB.Select(&sessions, `
		SELECT `+uploadSessionColumns+`
		FROM upload_sessions WHERE updated_at < $1
		ORDER BY updated_at, id
	`, cutoff)
	if err != nil {
		return nil, fmt.Errorf("unable to list expired upload sessions: %w", err)
	}
	return sessions, nil
}
