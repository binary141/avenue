package db

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

// CreateDownloadLink issues a single-use token that downloads the file with
// fileUUID as userID until ttl from now, and returns the token and its
// expiry. Only the token's hash is stored. Returns sql.ErrNoRows if the file
// doesn't exist or userID can't view it.
func CreateDownloadLink(fileUUID string, userID int64, ttl time.Duration) (string, time.Time, error) {
	token := uuid.NewString()

	var expiresAt time.Time
	err := DB.QueryRow(`
		INSERT INTO download_links (token_hash, user_id, file_id, expires_at)
		SELECT $1, $2, f.id, now() + make_interval(secs => $3)
		FROM files f
		WHERE f.uuid = $4 AND f.deleted_at IS NULL
		  AND file_access(f.id, $2::BIGINT) >= $5
		RETURNING expires_at
	`, HashToken(token), userID, ttl.Seconds(), fileUUID, AccessViewer).Scan(&expiresAt)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("unable to create download link (file '%s', user '%d'): %w", fileUUID, userID, err)
	}
	return token, expiresAt, nil
}

// ConsumeDownloadLink deletes the unexpired link for token and returns the
// file UUID and user it was issued to. Returns sql.ErrNoRows for an unknown,
// used or expired token. Callers must still check the user's access to the
// file, which may have changed since the link was issued.
func ConsumeDownloadLink(token string) (string, int64, error) {
	var fileUUID string
	var userID int64
	err := DB.QueryRow(`
		WITH consumed AS (
			DELETE FROM download_links WHERE token_hash = $1 AND expires_at > now()
			RETURNING user_id, file_id
		)
		SELECT f.uuid, consumed.user_id FROM consumed JOIN files f ON f.id = consumed.file_id
	`, HashToken(token)).Scan(&fileUUID, &userID)
	if err != nil {
		return "", 0, fmt.Errorf("unable to consume download link: %w", err)
	}
	return fileUUID, userID, nil
}

// DeleteExpiredDownloadLinks removes links that expired without being used
// and returns how many were removed.
func DeleteExpiredDownloadLinks() (int64, error) {
	res, err := DB.Exec(`DELETE FROM download_links WHERE expires_at <= now()`)
	if err != nil {
		return 0, fmt.Errorf("unable to delete expired download links: %w", err)
	}
	return res.RowsAffected()
}
