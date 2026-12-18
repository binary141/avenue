package db

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"math/big"
	"time"

	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
)

const charset = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

func generateToken() (string, error) {
	b := make([]byte, 32)
	charsetLen := big.NewInt(int64(len(charset)))
	for i := range b {
		// rand.Int does rejection sampling internally, so each character is
		// drawn uniformly from charset with no modulo bias.
		n, err := rand.Int(rand.Reader, charsetLen)
		if err != nil {
			return "", fmt.Errorf("unable to generate token: %w", err)
		}
		b[i] = charset[n.Int64()]
	}
	return string(b), nil
}

// utcOrNil converts t to UTC. The expires_at columns are TIMESTAMP without a
// time zone, so a non-UTC offset would otherwise be dropped on insert and the
// wall-clock time compared against UTC (a link could be born expired).
func utcOrNil(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	utc := t.UTC()
	return &utc
}

// CreateShareLink stores a new file link. passwordHash is the bcrypt hash of
// the link password, or empty for a link without one. maxDownloads is 0 for no
// limit.
func CreateShareLink(fileID, createdBy string, expiresAt *time.Time, requireLogin bool, passwordHash string, maxDownloads int64) (sdk.ShareLink, error) {
	var link sdk.ShareLink

	token, err := generateToken()
	if err != nil {
		return link, fmt.Errorf("unable to create share link (fileID '%s', createdBy '%s'): %w", fileID, createdBy, err)
	}

	err = DB.QueryRow(`
		WITH ins AS (
			INSERT INTO share_links (token, file_id, created_by, expires_at, require_login, password_hash, max_downloads)
			VALUES ($1, (SELECT id FROM files WHERE uuid=$2), $3::BIGINT, $4, $5, NULLIF($6::TEXT, ''), $7)
			RETURNING id, token, file_id, created_by, expires_at, created_at, require_login, password_hash, download_count, max_downloads
		)
		SELECT ins.id, ins.token, f.uuid, ins.created_by, ins.expires_at, ins.created_at, ins.require_login,
		       ins.password_hash IS NOT NULL, ins.download_count, ins.max_downloads
		FROM ins
		JOIN files f ON f.id = ins.file_id
	`, token, fileID, createdBy, utcOrNil(expiresAt), requireLogin, passwordHash, maxDownloads).Scan(
		&link.ID, &link.Token, &link.FileID, &link.CreatedBy, &link.ExpiresAt, &link.CreatedAt, &link.RequireLogin,
		&link.HasPassword, &link.DownloadCount, &link.MaxDownloads,
	)
	if err != nil {
		return link, fmt.Errorf("unable to create share link (fileID '%s', createdBy '%s'): %w", fileID, createdBy, err)
	}

	return link, nil
}

// touchShareLink records access time. A failure here must not fail the
// request being served, so it is only logged.
func touchShareLink(token string) {
	if _, err := DB.Exec(`UPDATE share_links SET last_accessed = now() WHERE token = $1`, token); err != nil {
		logger.Errorf("unable to update last_accessed on share link: %v", err)
	}
}

// ClaimShareLinkDownload counts a download that is about to stream. It succeeds
// only while the link is under its max_downloads, and the check and the
// increment happen in one statement, so concurrent requests can't overshoot the
// limit. Returns sql.ErrNoRows when the link has reached its limit.
func ClaimShareLinkDownload(token string) error {
	res, err := DB.Exec(`
		UPDATE share_links
		SET download_count = download_count + 1, last_accessed = now()
		WHERE token = $1
		  AND (max_downloads = 0 OR download_count < max_downloads)
	`, token)
	if err := requireRowsAffected(res, err); err != nil {
		return fmt.Errorf("unable to claim download on share link: %w", err)
	}
	return nil
}

// GetShareLinkPasswordHash returns the bcrypt hash of a live link's password,
// or an empty string when the link has none. Returns sql.ErrNoRows if the
// link doesn't exist, has expired, or has used up its downloads.
func GetShareLinkPasswordHash(token string) (string, error) {
	var hash string

	err := DB.QueryRow(`
		SELECT COALESCE(password_hash, '')
		FROM share_links
		WHERE token = $1
		  AND COALESCE(expires_at, 'infinity') > now()
		  AND (max_downloads = 0 OR download_count < max_downloads)
	`, token).Scan(&hash)
	if err != nil {
		return "", sql.ErrNoRows
	}

	return hash, nil
}

// GetShareLink returns a live link by token. Like GetShareLinkPasswordHash, it
// treats expired and used-up links as not found.
func GetShareLink(token string) (sdk.ShareLink, error) {
	var link sdk.ShareLink

	err := DB.QueryRow(`
		SELECT sl.id, sl.token, f.uuid, sl.created_by, sl.expires_at, sl.created_at, sl.require_login, sl.last_accessed, sl.password_hash IS NOT NULL, sl.download_count, sl.max_downloads
		FROM share_links sl
		JOIN files f ON f.id = sl.file_id AND f.deleted_at IS NULL
		WHERE sl.token = $1
		  AND COALESCE(sl.expires_at, 'infinity') > now()
		  AND (sl.max_downloads = 0 OR sl.download_count < sl.max_downloads)
	`, token).Scan(
		&link.ID, &link.Token, &link.FileID, &link.CreatedBy, &link.ExpiresAt, &link.CreatedAt, &link.RequireLogin, &link.LastAccessed,
		&link.HasPassword, &link.DownloadCount, &link.MaxDownloads,
	)
	if err != nil {
		return link, sql.ErrNoRows
	}

	touchShareLink(token)

	return link, nil
}

func ListSharesByFile(fileID, createdBy string) ([]sdk.ShareLink, error) {
	var links []sdk.ShareLink

	rows, err := DB.Query(`
		SELECT sl.id, sl.token, f.uuid, sl.created_by, sl.expires_at, sl.created_at, sl.require_login, sl.last_accessed, sl.password_hash IS NOT NULL, sl.download_count, sl.max_downloads
		FROM share_links sl
		JOIN files f ON f.id = sl.file_id
		WHERE f.uuid = $1 AND sl.created_by = $2::BIGINT
		  AND COALESCE(sl.expires_at, 'infinity') > now()
		ORDER BY sl.created_at DESC, sl.id DESC
	`, fileID, createdBy)
	if err != nil {
		return nil, fmt.Errorf("unable to list shares by file: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	for rows.Next() {
		var l sdk.ShareLink
		if err := rows.Scan(&l.ID, &l.Token, &l.FileID, &l.CreatedBy, &l.ExpiresAt, &l.CreatedAt, &l.RequireLogin, &l.LastAccessed, &l.HasPassword, &l.DownloadCount, &l.MaxDownloads); err != nil {
			return nil, fmt.Errorf("unable to list shares by file: %w", err)
		}
		links = append(links, l)
	}

	return links, rows.Err()
}

func ListSharesByUser(createdBy string) ([]sdk.ShareLinkWithFileName, error) {
	var links []sdk.ShareLinkWithFileName

	rows, err := DB.Query(`
		SELECT sl.id, sl.token, COALESCE(f.uuid, ''), COALESCE(f.name, ''), sl.created_by, sl.expires_at, sl.created_at, sl.require_login, sl.last_accessed, sl.password_hash IS NOT NULL, sl.download_count, sl.max_downloads
		FROM share_links sl
		LEFT JOIN files f ON f.id = sl.file_id
		WHERE sl.created_by = $1::BIGINT
		  AND COALESCE(sl.expires_at, 'infinity') > now()
		ORDER BY sl.created_at DESC, sl.id DESC
	`, createdBy)
	if err != nil {
		return nil, fmt.Errorf("unable to list shares by user: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	for rows.Next() {
		var l sdk.ShareLinkWithFileName
		if err := rows.Scan(&l.ID, &l.Token, &l.FileID, &l.FileName, &l.CreatedBy, &l.ExpiresAt, &l.CreatedAt, &l.RequireLogin, &l.LastAccessed, &l.HasPassword, &l.DownloadCount, &l.MaxDownloads); err != nil {
			return nil, fmt.Errorf("unable to list shares by user: %w", err)
		}
		links = append(links, l)
	}

	return links, rows.Err()
}

func ListExpiredSharesByUser(createdBy string) ([]sdk.ShareLinkWithFileName, error) {
	var links []sdk.ShareLinkWithFileName

	rows, err := DB.Query(`
		SELECT sl.id, sl.token, COALESCE(f.uuid, ''), COALESCE(f.name, ''), sl.created_by, sl.expires_at, sl.created_at, sl.require_login, sl.last_accessed, sl.password_hash IS NOT NULL, sl.download_count, sl.max_downloads
		FROM share_links sl
		LEFT JOIN files f ON f.id = sl.file_id
		WHERE sl.created_by = $1::BIGINT
		  AND sl.expires_at IS NOT NULL AND sl.expires_at <= now()
		ORDER BY sl.expires_at DESC, sl.id DESC
	`, createdBy)
	if err != nil {
		return nil, fmt.Errorf("unable to list expired shares by user: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	for rows.Next() {
		var l sdk.ShareLinkWithFileName
		if err := rows.Scan(&l.ID, &l.Token, &l.FileID, &l.FileName, &l.CreatedBy, &l.ExpiresAt, &l.CreatedAt, &l.RequireLogin, &l.LastAccessed, &l.HasPassword, &l.DownloadCount, &l.MaxDownloads); err != nil {
			return nil, fmt.Errorf("unable to list expired shares by user: %w", err)
		}
		links = append(links, l)
	}

	return links, rows.Err()
}

// UpdateShareLink sets a link's expiry to expiresAt (NULL means never) and its
// download limit to maxDownloads (0 means no limit). The password is replaced
// by passwordHash when it is non-empty, removed when clearPassword is set, and
// otherwise left as it is. Returns sql.ErrNoRows if createdBy didn't create the
// link. Expired links are matched too, so the owner can extend one.
func UpdateShareLink(token, createdBy string, expiresAt *time.Time, maxDownloads int64, passwordHash string, clearPassword bool) error {
	res, err := DB.Exec(`
		UPDATE share_links
		SET expires_at = $3,
		    max_downloads = $4,
		    password_hash = CASE WHEN $5::BOOLEAN THEN NULL
		                         ELSE COALESCE(NULLIF($6::TEXT, ''), password_hash) END
		WHERE token = $1 AND created_by = $2::BIGINT
	`, token, createdBy, utcOrNil(expiresAt), maxDownloads, clearPassword, passwordHash)
	if err := requireRowsAffected(res, err); err != nil {
		return fmt.Errorf("unable to update share link (createdBy '%s'): %w", createdBy, err)
	}
	return nil
}

// DeleteShareLink revokes a link createdBy made. Returns sql.ErrNoRows if
// there is no such link.
func DeleteShareLink(token, createdBy string) error {
	res, err := DB.Exec(`DELETE FROM share_links WHERE token = $1 AND created_by = $2::BIGINT`, token, createdBy)
	if err := requireRowsAffected(res, err); err != nil {
		return fmt.Errorf("unable to delete share link (createdBy '%s'): %w", createdBy, err)
	}
	return nil
}
