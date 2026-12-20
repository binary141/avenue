package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/binary141/avenue/sdk"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// ChunkRange is a byte range [Start, End) of a file that has already been
// received for an in-progress upload session.
type ChunkRange struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

// ErrUploadIncomplete is returned by CompleteUploadSession when not every byte
// of the upload has been received.
var ErrUploadIncomplete = errors.New("upload is not complete")

// ErrQuotaExceeded is returned by CompleteUploadSession when adding the file
// would push its owner over their storage quota.
var ErrQuotaExceeded = errors.New("storage quota exceeded")

// UploadChunkState says how a chunk's byte range relates to what a session
// has already recorded.
type UploadChunkState int

const (
	// UploadChunkNew means no recorded range touches the chunk.
	UploadChunkNew UploadChunkState = iota
	// UploadChunkDuplicate means exactly this range was already recorded.
	UploadChunkDuplicate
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
	// Conflict is what to do if the destination holds a file with the same
	// name when the upload completes.
	Conflict  sdk.ConflictStrategy
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ErrUploadExceedsQuota is returned by CreateUploadSession when the upload
// doesn't fit in the owner's remaining quota (after what other open uploads
// have reserved), though some space is left.
var ErrUploadExceedsQuota = errors.New("upload is larger than the remaining storage quota")

// ErrTooManyUploadSessions is returned by CreateUploadSession when the
// uploader already has the maximum number of unfinished uploads open.
var ErrTooManyUploadSessions = errors.New("too many uploads in progress")

// CreateUploadSession starts a new chunked upload by uploaderID into ownerID's
// drive and returns the session (its ID is the future file UUID).
//
// The upload's totalSize is reserved against the owner's quota until it
// completes or is cancelled or swept, so unfinished uploads can't together
// take more disk than the quota allows: ErrQuotaExceeded when nothing is left,
// ErrUploadExceedsQuota when this upload doesn't fit. An uploader may have at
// most maxOpen sessions (ErrTooManyUploadSessions), which also bounds the disk
// unfinished uploads can use for an owner with no quota.
//
// conflict is what to do if parent already holds a file named name once the
// upload completes; "" means sdk.ConflictKeepBoth.
func CreateUploadSession(uploaderID, ownerID int64, name, extension, parent string, totalSize int64, conflict sdk.ConflictStrategy, maxOpen int) (*UploadSession, error) {
	tx, err := DB.Beginx()
	if err != nil {
		return nil, fmt.Errorf("unable to create upload session (uploaderID '%d'): %w", uploaderID, err)
	}
	defer func() { _ = tx.Rollback() }()

	// Locking the uploader and owner rows serializes concurrent inits that
	// count against either of them. Locking in id order avoids deadlocks
	// between two inits that lock the same pair.
	var quota, used int64
	rows, err := tx.Query(
		`SELECT id, quota, space_used FROM users WHERE id = ANY($1) AND deleted_at IS NULL ORDER BY id FOR UPDATE`,
		pq.Array([]int64{uploaderID, ownerID}),
	)
	if err != nil {
		return nil, fmt.Errorf("unable to lock users for upload session (uploaderID '%d', ownerID '%d'): %w", uploaderID, ownerID, err)
	}
	ownerFound := false
	for rows.Next() {
		var id, q, u int64
		if err := rows.Scan(&id, &q, &u); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("unable to lock users for upload session (uploaderID '%d', ownerID '%d'): %w", uploaderID, ownerID, err)
		}
		if id == ownerID {
			ownerFound, quota, used = true, q, u
		}
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("unable to lock users for upload session (uploaderID '%d', ownerID '%d'): %w", uploaderID, ownerID, err)
	}
	if !ownerFound {
		return nil, sql.ErrNoRows
	}

	var open int
	if err := tx.Get(&open, `SELECT COUNT(*) FROM upload_sessions WHERE user_id = $1`, uploaderID); err != nil {
		return nil, fmt.Errorf("unable to count open upload sessions (uploaderID '%d'): %w", uploaderID, err)
	}
	if open >= maxOpen {
		return nil, ErrTooManyUploadSessions
	}

	if quota != 0 {
		var reserved int64
		if err := tx.Get(&reserved, `SELECT COALESCE(SUM(total_size), 0) FROM upload_sessions WHERE owner_id = $1`, ownerID); err != nil {
			return nil, fmt.Errorf("unable to sum reserved upload bytes (ownerID '%d'): %w", ownerID, err)
		}
		committed := used + reserved
		if committed >= quota {
			return nil, ErrQuotaExceeded
		}
		if totalSize > quota-committed {
			return nil, ErrUploadExceedsQuota
		}
	}

	if conflict == "" {
		conflict = sdk.ConflictKeepBoth
	}
	s := UploadSession{
		ID:        uuid.NewString(),
		UserID:    uploaderID,
		Name:      name,
		Extension: extension,
		Parent:    parent,
		TotalSize: totalSize,
		Conflict:  conflict,
	}
	err = tx.QueryRow(`
		INSERT INTO upload_sessions (id, user_id, owner_id, name, extension, parent, total_size, conflict)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING created_at, updated_at
	`, s.ID, uploaderID, ownerID, name, extension, parent, totalSize, conflict).Scan(&s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("unable to create upload session (uploaderID '%d', name '%s', extension '%s', parent '%s'): %w", uploaderID, name, extension, parent, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("unable to create upload session (uploaderID '%d'): %w", uploaderID, err)
	}
	return &s, nil
}

func GetUploadSession(id string, userID int64) (*UploadSession, error) {
	var s UploadSession
	err := DB.QueryRow(`
		SELECT id, user_id, name, extension, parent, total_size, bytes_received, conflict, created_at, updated_at
		FROM upload_sessions WHERE id=$1 AND user_id=$2
	`, id, userID).Scan(&s.ID, &s.UserID, &s.Name, &s.Extension, &s.Parent, &s.TotalSize, &s.BytesReceived, &s.Conflict, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("unable to get upload session (id '%s'): %w", id, err)
	}
	return &s, nil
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
	// Rollback after a successful Commit returns sql.ErrTxDone, which is expected.
	defer func() { _ = tx.Rollback() }()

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

// CompleteUploadSession atomically turns a finished upload session into a
// file: it locks the session row (so a concurrent complete can't create the
// file twice), re-checks that every byte arrived and that file.CreatedBy's
// quota still has room (usage may have grown since the upload began), inserts
// the file, applies its size to the owner's usage and deletes the session.
// If the destination already holds a file named file.Name, conflict decides
// what happens: sdk.ConflictReplace trashes it first, sdk.ConflictFail returns
// a *NameConflictError and leaves the session in place, and anything else
// gives the new file a unique name. Returns sql.ErrNoRows if the session is
// gone, ErrUploadIncomplete or ErrQuotaExceeded as described, and
// ErrReplaceForbidden if a replace would trash something userID may not delete.
func CompleteUploadSession(id string, userID int64, file *sdk.File, conflict sdk.ConflictStrategy) error {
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

	if conflict == sdk.ConflictReplace || conflict == sdk.ConflictFail {
		if err := settleUploadName(tx, file, userID, conflict); err != nil {
			return err
		}
	}

	if err := createFileTx(tx, file); err != nil {
		return err
	}

	if _, err := tx.Exec(`DELETE FROM upload_sessions WHERE id=$1 AND user_id=$2`, id, userID); err != nil {
		return err
	}

	return tx.Commit()
}

// CheckUploadChunk reports whether [start, end) is new or an exact repeat of
// a recorded range for session id, or returns ErrOverlappingChunk if it
// partially overlaps one. It is read-only and lets UploadChunk refuse a
// chunk before any of its bytes touch the blob; RecordUploadChunk repeats the
// check under a row lock.
func CheckUploadChunk(id string, userID int64, start, end int64) (UploadChunkState, error) {
	var overlaps, duplicate bool
	err := DB.QueryRow(`
		SELECT
			EXISTS(SELECT 1 FROM upload_session_chunks
			       WHERE session_id=$1 AND start_offset < $3 AND end_offset > $2
			       AND NOT (start_offset=$2 AND end_offset=$3)),
			EXISTS(SELECT 1 FROM upload_session_chunks
			       WHERE session_id=$1 AND start_offset=$2 AND end_offset=$3)
		WHERE EXISTS(SELECT 1 FROM upload_sessions WHERE id=$1 AND user_id=$4)
	`, id, start, end, userID).Scan(&overlaps, &duplicate)
	if err != nil {
		return UploadChunkNew, err
	}
	if overlaps {
		return UploadChunkNew, ErrOverlappingChunk
	}
	if duplicate {
		return UploadChunkDuplicate, nil
	}
	return UploadChunkNew, nil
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
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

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
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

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
