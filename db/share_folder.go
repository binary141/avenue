package db

import (
	"fmt"
	"time"

	"avenue/backend/logger"
	"avenue/backend/sdk"
)

func CreateShareFolderLink(folderUUID, createdBy string, expiresAt *time.Time, requireLogin, allowUpload bool, maxFileSize int64) (sdk.ShareFolderLink, error) {
	var link sdk.ShareFolderLink

	token, err := generateToken()
	if err != nil {
		return link, fmt.Errorf("unable to create share folder link (folderUUID '%s', createdBy '%s'): %w", folderUUID, createdBy, err)
	}

	err = DB.QueryRow(`
		WITH ins AS (
			INSERT INTO share_folder_links (token, folder_id, created_by, expires_at, require_login, allow_upload, max_file_size)
			VALUES ($1, (SELECT id FROM folders WHERE uuid=$2), $3::BIGINT, $4, $5, $6, $7)
			RETURNING id, token, folder_id, created_by, expires_at, created_at, require_login, allow_upload, max_file_size
		)
		SELECT ins.id, ins.token, ins.folder_id, fo.uuid, fo.name,
		       ins.created_by, ins.expires_at, ins.created_at, ins.require_login, ins.allow_upload, ins.max_file_size
		FROM ins
		JOIN folders fo ON fo.id = ins.folder_id
	`, token, folderUUID, createdBy, utcOrNil(expiresAt), requireLogin, allowUpload, maxFileSize).Scan(
		&link.ID, &link.Token, &link.FolderIntID, &link.FolderUUID, &link.FolderName,
		&link.CreatedBy, &link.ExpiresAt, &link.CreatedAt, &link.RequireLogin, &link.AllowUpload, &link.MaxFileSize,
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

// shareFolderLinkColumns is the select list every share folder link read maps
// onto sdk.ShareFolderLink through its db tags. The COALESCEs cover links
// whose folder was hard-deleted (LEFT JOIN).
const shareFolderLinkColumns = `sl.id, sl.token, sl.folder_id, COALESCE(fo.uuid, '') AS folder_uuid,
	COALESCE(fo.name, '') AS folder_name, sl.created_by, sl.expires_at, sl.created_at, sl.require_login,
	sl.allow_upload, sl.max_file_size, sl.last_accessed`

// GetShareFolderLink returns the live (unexpired, folder not trashed) link for
// token, or an error wrapping sql.ErrNoRows if there is none.
func GetShareFolderLink(token string) (sdk.ShareFolderLink, error) {
	var link sdk.ShareFolderLink

	err := DB.Get(&link, `
		SELECT `+shareFolderLinkColumns+`
		FROM share_folder_links sl
		JOIN folders fo ON fo.id = sl.folder_id AND fo.deleted_at IS NULL
		WHERE sl.token = $1
		  AND COALESCE(sl.expires_at, 'infinity') > now()
	`, token)
	if err != nil {
		return link, fmt.Errorf("unable to get share folder link: %w", err)
	}

	touchShareFolderLink(token)

	return link, nil
}

func ListShareFoldersByFolder(folderUUID, createdBy string) ([]sdk.ShareFolderLink, error) {
	links := []sdk.ShareFolderLink{}

	err := DB.Select(&links, `
		SELECT `+shareFolderLinkColumns+`
		FROM share_folder_links sl
		JOIN folders fo ON fo.id = sl.folder_id
		WHERE fo.uuid = $1 AND sl.created_by = $2::BIGINT
		  AND COALESCE(sl.expires_at, 'infinity') > now()
		ORDER BY sl.created_at DESC, sl.id DESC
	`, folderUUID, createdBy)
	if err != nil {
		return nil, fmt.Errorf("unable to list share folders by folder: %w", err)
	}
	return links, nil
}

func ListShareFoldersByUser(createdBy string) ([]sdk.ShareFolderLink, error) {
	links := []sdk.ShareFolderLink{}

	err := DB.Select(&links, `
		SELECT `+shareFolderLinkColumns+`
		FROM share_folder_links sl
		LEFT JOIN folders fo ON fo.id = sl.folder_id
		WHERE sl.created_by = $1::BIGINT
		  AND COALESCE(sl.expires_at, 'infinity') > now()
		ORDER BY sl.created_at DESC, sl.id DESC
	`, createdBy)
	if err != nil {
		return nil, fmt.Errorf("unable to list share folders by user: %w", err)
	}
	return links, nil
}

func ListExpiredShareFoldersByUser(createdBy string) ([]sdk.ShareFolderLink, error) {
	links := []sdk.ShareFolderLink{}

	err := DB.Select(&links, `
		SELECT `+shareFolderLinkColumns+`
		FROM share_folder_links sl
		LEFT JOIN folders fo ON fo.id = sl.folder_id
		WHERE sl.created_by = $1::BIGINT
		  AND sl.expires_at IS NOT NULL AND sl.expires_at <= now()
		ORDER BY sl.expires_at DESC, sl.id DESC
	`, createdBy)
	if err != nil {
		return nil, fmt.Errorf("unable to list expired share folders by user: %w", err)
	}
	return links, nil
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

// subtreeCTE selects the ids of the folder $1 and every non-trashed folder
// beneath it.
const subtreeCTE = `
	WITH RECURSIVE subtree AS (
		SELECT id FROM folders WHERE id = $1 AND deleted_at IS NULL
		UNION ALL
		SELECT f.id FROM folders f
		INNER JOIN subtree s ON f.parent_id = s.id
		WHERE f.deleted_at IS NULL
	)`

// IsFolderInSubtree returns true if the folder identified by candidateUUID is
// the root folder (rootFolderID) or a descendant of it.
func IsFolderInSubtree(rootFolderID int64, candidateUUID string) (bool, error) {
	var exists bool
	err := DB.Get(&exists, subtreeCTE+`
		SELECT EXISTS(
			SELECT 1 FROM subtree WHERE id = (SELECT id FROM folders WHERE uuid = $2 AND deleted_at IS NULL)
		)
	`, rootFolderID, candidateUUID)
	if err != nil {
		return false, fmt.Errorf("unable to check whether it is folder in subtree (rootFolderID '%d'): %w", rootFolderID, err)
	}
	return exists, nil
}

// IsFileInSubtree returns true if the file identified by fileUUID has a parent_id
// that is the root folder or any of its descendants.
func IsFileInSubtree(rootFolderID int64, fileUUID string) (bool, error) {
	var exists bool
	err := DB.Get(&exists, subtreeCTE+`
		SELECT EXISTS(
			SELECT 1 FROM files WHERE uuid = $2 AND deleted_at IS NULL
			  AND parent_id IN (SELECT id FROM subtree)
		)
	`, rootFolderID, fileUUID)
	if err != nil {
		return false, fmt.Errorf("unable to check whether it is file in subtree (rootFolderID '%d'): %w", rootFolderID, err)
	}
	return exists, nil
}
