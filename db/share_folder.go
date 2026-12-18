package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
)

// CreateShareFolderLink stores a new folder link. passwordHash is the bcrypt
// hash of the link password, or empty for a link without one.
func CreateShareFolderLink(folderUUID, createdBy string, expiresAt *time.Time, requireLogin, allowUpload bool, maxFileSize int64, passwordHash string) (sdk.ShareFolderLink, error) {
	var link sdk.ShareFolderLink

	token, err := generateToken()
	if err != nil {
		return link, fmt.Errorf("unable to create share folder link (folderUUID '%s', createdBy '%s'): %w", folderUUID, createdBy, err)
	}

	err = DB.QueryRow(`
		WITH ins AS (
			INSERT INTO share_folder_links (token, folder_id, created_by, expires_at, require_login, allow_upload, max_file_size, password_hash)
			VALUES ($1, (SELECT id FROM folders WHERE uuid=$2), $3::BIGINT, $4, $5, $6, $7, NULLIF($8::TEXT, ''))
			RETURNING id, token, folder_id, created_by, expires_at, created_at, require_login, allow_upload, max_file_size, password_hash
		)
		SELECT ins.id, ins.token, ins.folder_id, fo.uuid, fo.name,
		       ins.created_by, ins.expires_at, ins.created_at, ins.require_login, ins.allow_upload, ins.max_file_size,
		       ins.password_hash IS NOT NULL
		FROM ins
		JOIN folders fo ON fo.id = ins.folder_id
	`, token, folderUUID, createdBy, utcOrNil(expiresAt), requireLogin, allowUpload, maxFileSize, passwordHash).Scan(
		&link.ID, &link.Token, &link.FolderIntID, &link.FolderUUID, &link.FolderName,
		&link.CreatedBy, &link.ExpiresAt, &link.CreatedAt, &link.RequireLogin, &link.AllowUpload, &link.MaxFileSize,
		&link.HasPassword,
	)
	if err != nil {
		return link, fmt.Errorf("unable to create share folder link (folderUUID '%s', createdBy '%s'): %w", folderUUID, createdBy, err)
	}
	return link, nil
}

// touchShareFolderLink records access time. A failure here must not fail the
// request being served, so it is only logged.
func touchShareFolderLink(token string) {
	if _, err := DB.Exec(`UPDATE share_folder_links SET last_accessed = now() WHERE token = $1`, token); err != nil {
		logger.Errorf("unable to update last_accessed on share folder link: %v", err)
	}
}

func GetShareFolderLink(token string) (sdk.ShareFolderLink, error) {
	var link sdk.ShareFolderLink

	err := DB.QueryRow(`
		SELECT sl.id, sl.token, sl.folder_id, fo.uuid, fo.name,
		       sl.created_by, sl.expires_at, sl.created_at, sl.require_login, sl.allow_upload, sl.max_file_size, sl.last_accessed,
		       sl.password_hash IS NOT NULL
		FROM share_folder_links sl
		JOIN folders fo ON fo.id = sl.folder_id AND fo.deleted_at IS NULL
		WHERE sl.token = $1
		  AND COALESCE(sl.expires_at, 'infinity') > now()
	`, token).Scan(
		&link.ID, &link.Token, &link.FolderIntID, &link.FolderUUID, &link.FolderName,
		&link.CreatedBy, &link.ExpiresAt, &link.CreatedAt, &link.RequireLogin, &link.AllowUpload, &link.MaxFileSize, &link.LastAccessed,
		&link.HasPassword,
	)
	if err != nil {
		return link, sql.ErrNoRows
	}

	touchShareFolderLink(token)

	return link, nil
}

// GetShareFolderLinkPasswordHash returns the bcrypt hash of a live folder
// link's password, or an empty string when the link has none. Returns
// sql.ErrNoRows if the link doesn't exist, has expired, or its folder is gone.
func GetShareFolderLinkPasswordHash(token string) (string, error) {
	var hash string

	err := DB.QueryRow(`
		SELECT COALESCE(sl.password_hash, '')
		FROM share_folder_links sl
		JOIN folders fo ON fo.id = sl.folder_id AND fo.deleted_at IS NULL
		WHERE sl.token = $1
		  AND COALESCE(sl.expires_at, 'infinity') > now()
	`, token).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", sql.ErrNoRows
	}
	if err != nil {
		return "", fmt.Errorf("unable to get share folder link password hash: %w", err)
	}

	return hash, nil
}

func ListShareFoldersByFolder(folderUUID, createdBy string) ([]sdk.ShareFolderLink, error) {
	var links []sdk.ShareFolderLink

	rows, err := DB.Query(`
		SELECT sl.id, sl.token, sl.folder_id, fo.uuid, fo.name,
		       sl.created_by, sl.expires_at, sl.created_at, sl.require_login, sl.allow_upload, sl.max_file_size, sl.last_accessed,
		       sl.password_hash IS NOT NULL
		FROM share_folder_links sl
		JOIN folders fo ON fo.id = sl.folder_id
		WHERE fo.uuid = $1 AND sl.created_by = $2::BIGINT
		  AND COALESCE(sl.expires_at, 'infinity') > now()
		ORDER BY sl.created_at DESC, sl.id DESC
	`, folderUUID, createdBy)
	if err != nil {
		return nil, fmt.Errorf("unable to list share folders by folder: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	for rows.Next() {
		var l sdk.ShareFolderLink
		if err := rows.Scan(&l.ID, &l.Token, &l.FolderIntID, &l.FolderUUID, &l.FolderName,
			&l.CreatedBy, &l.ExpiresAt, &l.CreatedAt, &l.RequireLogin, &l.AllowUpload, &l.MaxFileSize, &l.LastAccessed, &l.HasPassword); err != nil {
			return nil, fmt.Errorf("unable to list share folders by folder: %w", err)
		}

		links = append(links, l)
	}

	return links, rows.Err()
}

func ListShareFoldersByUser(createdBy string) ([]sdk.ShareFolderLink, error) {
	var links []sdk.ShareFolderLink

	rows, err := DB.Query(`
		SELECT sl.id, sl.token, sl.folder_id, COALESCE(fo.uuid, ''), COALESCE(fo.name, ''),
		       sl.created_by, sl.expires_at, sl.created_at, sl.require_login, sl.allow_upload, sl.max_file_size, sl.last_accessed,
		       sl.password_hash IS NOT NULL
		FROM share_folder_links sl
		LEFT JOIN folders fo ON fo.id = sl.folder_id
		WHERE sl.created_by = $1::BIGINT
		  AND COALESCE(sl.expires_at, 'infinity') > now()
		ORDER BY sl.created_at DESC, sl.id DESC
	`, createdBy)
	if err != nil {
		return nil, fmt.Errorf("unable to list share folders by user: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	for rows.Next() {
		var l sdk.ShareFolderLink
		if err := rows.Scan(&l.ID, &l.Token, &l.FolderIntID, &l.FolderUUID, &l.FolderName,
			&l.CreatedBy, &l.ExpiresAt, &l.CreatedAt, &l.RequireLogin, &l.AllowUpload, &l.MaxFileSize, &l.LastAccessed, &l.HasPassword); err != nil {
			return nil, fmt.Errorf("unable to list share folders by user: %w", err)
		}
		links = append(links, l)
	}

	return links, rows.Err()
}

func ListExpiredShareFoldersByUser(createdBy string) ([]sdk.ShareFolderLink, error) {
	var links []sdk.ShareFolderLink

	rows, err := DB.Query(`
		SELECT sl.id, sl.token, sl.folder_id, COALESCE(fo.uuid, ''), COALESCE(fo.name, ''),
		       sl.created_by, sl.expires_at, sl.created_at, sl.require_login, sl.allow_upload, sl.max_file_size, sl.last_accessed,
		       sl.password_hash IS NOT NULL
		FROM share_folder_links sl
		LEFT JOIN folders fo ON fo.id = sl.folder_id
		WHERE sl.created_by = $1::BIGINT
		  AND sl.expires_at IS NOT NULL AND sl.expires_at <= now()
		ORDER BY sl.expires_at DESC, sl.id DESC
	`, createdBy)
	if err != nil {
		return nil, fmt.Errorf("unable to list expired share folders by user: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	for rows.Next() {
		var l sdk.ShareFolderLink
		if err := rows.Scan(&l.ID, &l.Token, &l.FolderIntID, &l.FolderUUID, &l.FolderName,
			&l.CreatedBy, &l.ExpiresAt, &l.CreatedAt, &l.RequireLogin, &l.AllowUpload, &l.MaxFileSize, &l.LastAccessed, &l.HasPassword); err != nil {
			return nil, fmt.Errorf("unable to list expired share folders by user: %w", err)
		}
		links = append(links, l)
	}

	return links, rows.Err()
}

// ShareFolderLinkUpdate is what UpdateShareFolderLink changes. A nil pointer
// leaves that column as it is.
type ShareFolderLinkUpdate struct {
	// ExpiresAt is the new expiry, or nil for never.
	ExpiresAt *time.Time
	// PasswordHash replaces the password when it is non-empty.
	PasswordHash string
	// ClearPassword removes the password. It wins over PasswordHash.
	ClearPassword bool
	RequireLogin  *bool
	AllowUpload   *bool
	MaxFileSize   *int64
}

// UpdateShareFolderLink applies u to a folder link createdBy made. Returns
// sql.ErrNoRows if createdBy didn't create the link. Expired links are matched
// too, so the owner can extend one.
func UpdateShareFolderLink(token, createdBy string, u ShareFolderLinkUpdate) error {
	res, err := DB.Exec(`
		UPDATE share_folder_links
		SET expires_at = $3,
		    password_hash = CASE WHEN $4::BOOLEAN THEN NULL
		                         ELSE COALESCE(NULLIF($5::TEXT, ''), password_hash) END,
		    require_login = COALESCE($6::BOOLEAN, require_login),
		    allow_upload = COALESCE($7::BOOLEAN, allow_upload),
		    max_file_size = COALESCE($8::BIGINT, max_file_size)
		WHERE token = $1 AND created_by = $2::BIGINT
	`, token, createdBy, utcOrNil(u.ExpiresAt), u.ClearPassword, u.PasswordHash,
		u.RequireLogin, u.AllowUpload, u.MaxFileSize)
	if err := requireRowsAffected(res, err); err != nil {
		return fmt.Errorf("unable to update share folder link (createdBy '%s'): %w", createdBy, err)
	}
	return nil
}

// DeleteShareFolderLink revokes a link createdBy made. Returns sql.ErrNoRows
// if there is no such link.
func DeleteShareFolderLink(token, createdBy string) error {
	res, err := DB.Exec(`DELETE FROM share_folder_links WHERE token = $1 AND created_by = $2::BIGINT`, token, createdBy)
	if err := requireRowsAffected(res, err); err != nil {
		return fmt.Errorf("unable to delete share folder link (createdBy '%s'): %w", createdBy, err)
	}
	return nil
}

// IsFolderInSubtree returns true if the folder identified by candidateUUID is
// the root folder (rootFolderID) or a descendant of it.
func IsFolderInSubtree(rootFolderID int64, candidateUUID string) (bool, error) {
	var exists bool
	err := DB.QueryRow(`
		WITH RECURSIVE subtree AS (
			SELECT id FROM folders WHERE id = $1 AND deleted_at IS NULL
			UNION ALL
			SELECT f.id FROM folders f
			INNER JOIN subtree s ON f.parent_id = s.id
			WHERE f.deleted_at IS NULL
		)
		SELECT EXISTS(
			SELECT 1 FROM subtree WHERE id = (SELECT id FROM folders WHERE uuid = $2 AND deleted_at IS NULL)
		)
	`, rootFolderID, candidateUUID).Scan(&exists)
	if err != nil {
		return exists, fmt.Errorf("unable to check whether it is folder in subtree (rootFolderID '%d'): %w", rootFolderID, err)
	}
	return exists, nil
}

// IsFileInSubtree returns true if the file identified by fileUUID has a parent_id
// that is the root folder or any of its descendants.
func IsFileInSubtree(rootFolderID int64, fileUUID string) (bool, error) {
	var exists bool
	err := DB.QueryRow(`
		WITH RECURSIVE subtree AS (
			SELECT id FROM folders WHERE id = $1 AND deleted_at IS NULL
			UNION ALL
			SELECT f.id FROM folders f
			INNER JOIN subtree s ON f.parent_id = s.id
			WHERE f.deleted_at IS NULL
		)
		SELECT EXISTS(
			SELECT 1 FROM files WHERE uuid = $2 AND deleted_at IS NULL
			  AND parent_id IN (SELECT id FROM subtree)
		)
	`, rootFolderID, fileUUID).Scan(&exists)
	if err != nil {
		return exists, fmt.Errorf("unable to check whether it is file in subtree (rootFolderID '%d'): %w", rootFolderID, err)
	}
	return exists, nil
}
