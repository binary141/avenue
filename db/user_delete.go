package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/binary141/avenue/sdk"

	"github.com/jmoiron/sqlx"
)

// ownedFoldersCTE names every folder in a tree rooted at a folder the user
// owns, at any depth, including folders other people created inside them. The
// user ID is $1. UNION (not UNION ALL) stops a corrupt parent cycle from
// recursing forever.
const ownedFoldersCTE = `
WITH RECURSIVE owned AS (
	SELECT id FROM folders WHERE owner_id = $1
	UNION
	SELECT f.id FROM folders f JOIN owned o ON f.parent_id = o.id
)`

// userDeletedAtSQL reads the account's deleted_at. Items trashed by a user
// deletion are stamped with this exact value, so restoring the account can
// tell them apart from items that were already in the trash.
const userDeletedAtSQL = `(SELECT deleted_at FROM users WHERE id = $1)`

// GetDeletedUsers returns soft-deleted accounts, most recently deleted first.
func GetDeletedUsers() ([]sdk.User, error) {
	rows, err := DB.Query(`
		SELECT id, email, COALESCE(first_name,''), COALESCE(last_name,''), can_login, is_admin, quota, space_used, created_at, deleted_at
		FROM users WHERE deleted_at IS NOT NULL ORDER BY deleted_at DESC, id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("unable to get deleted users: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	users := make([]sdk.User, 0)
	for rows.Next() {
		var u sdk.User
		if err := rows.Scan(&u.ID, &u.Email, &u.FirstName, &u.LastName, &u.CanLogin, &u.IsAdmin, &u.Quota, &u.SpaceUsed, &u.CreatedAt, &u.DeletedAt); err != nil {
			return nil, fmt.Errorf("unable to get deleted users: %w", err)
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// GetDeletedUserByID returns a soft-deleted account. Returns sql.ErrNoRows if
// the account is live or doesn't exist.
func GetDeletedUserByID(id int64) (sdk.User, error) {
	var u sdk.User
	err := DB.QueryRow(`
		SELECT id, email, COALESCE(first_name,''), COALESCE(last_name,''), can_login, is_admin, quota, space_used, created_at, deleted_at
		FROM users WHERE id = $1 AND deleted_at IS NOT NULL
	`, id).Scan(&u.ID, &u.Email, &u.FirstName, &u.LastName, &u.CanLogin, &u.IsAdmin, &u.Quota, &u.SpaceUsed, &u.CreatedAt, &u.DeletedAt)
	if err != nil {
		return u, fmt.Errorf("unable to get deleted user (id '%d'): %w", id, err)
	}
	return u, nil
}

// SoftDeleteUser disables a live account and trashes everything it owns: the
// folders it owns (with their subtrees), the files inside them, and the files
// it created anywhere. Every item it trashes gets the account's deleted_at, and
// the share links it created or that point at those items are revoked, as
// trashing does. Items already in the trash keep their older timestamp, so
// restoring the account doesn't bring them back. Returns sql.ErrNoRows if no
// live user has the id.
func SoftDeleteUser(id int64) error {
	tx, err := DB.Beginx()
	if err != nil {
		return fmt.Errorf("unable to delete user (id '%d'): %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(`UPDATE users SET deleted_at = now(), updated_at = now() WHERE id = $1 AND deleted_at IS NULL`, id)
	if err != nil {
		return fmt.Errorf("unable to delete user (id '%d'): %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("unable to delete user (id '%d'): %w", id, err)
	} else if n == 0 {
		return sql.ErrNoRows
	}

	statements := []string{
		ownedFoldersCTE + ` UPDATE folders SET deleted_at = ` + userDeletedAtSQL + ` WHERE id IN (SELECT id FROM owned) AND deleted_at IS NULL`,
		ownedFoldersCTE + ` UPDATE files SET deleted_at = ` + userDeletedAtSQL + ` WHERE deleted_at IS NULL AND (created_by = $1 OR parent_id IN (SELECT id FROM owned))`,
		ownedFoldersCTE + ` DELETE FROM share_links WHERE created_by = $1 OR file_id IN (SELECT id FROM files WHERE created_by = $1 OR parent_id IN (SELECT id FROM owned))`,
		ownedFoldersCTE + ` DELETE FROM share_folder_links WHERE created_by = $1 OR folder_id IN (SELECT id FROM owned)`,
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement, id); err != nil {
			return fmt.Errorf("unable to delete user (id '%d', statement '%s'): %w", id, statement, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("unable to delete user (id '%d'): %w", id, err)
	}
	return nil
}

// RestoreUser re-enables a soft-deleted account and un-trashes the folders and
// files that its deletion trashed. Returns sql.ErrNoRows if no deleted user has
// the id. Sessions revoked at deletion stay revoked; the user signs in again.
func RestoreUser(id int64) error {
	tx, err := DB.Beginx()
	if err != nil {
		return fmt.Errorf("unable to restore user (id '%d'): %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	var found int64
	if err := tx.Get(&found, `SELECT id FROM users WHERE id = $1 AND deleted_at IS NOT NULL FOR UPDATE`, id); err != nil {
		return fmt.Errorf("unable to restore user (id '%d'): %w", id, err)
	}

	// The items are cleared before the account, because their match is on the
	// account's deleted_at.
	statements := []string{
		ownedFoldersCTE + ` UPDATE folders SET deleted_at = NULL WHERE id IN (SELECT id FROM owned) AND deleted_at = ` + userDeletedAtSQL,
		ownedFoldersCTE + ` UPDATE files SET deleted_at = NULL WHERE deleted_at = ` + userDeletedAtSQL + ` AND (created_by = $1 OR parent_id IN (SELECT id FROM owned))`,
		`UPDATE users SET deleted_at = NULL, updated_at = now() WHERE id = $1`,
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement, id); err != nil {
			return fmt.Errorf("unable to restore user (id '%d', statement '%s'): %w", id, statement, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("unable to restore user (id '%d'): %w", id, err)
	}
	return nil
}

// ListExpiredDeletedUsers returns the IDs of accounts soft-deleted before cutoff.
func ListExpiredDeletedUsers(cutoff time.Time) ([]int64, error) {
	var ids []int64
	if err := DB.Select(&ids, `SELECT id FROM users WHERE deleted_at IS NOT NULL AND deleted_at < $1 ORDER BY id`, cutoff); err != nil {
		return nil, fmt.Errorf("unable to list expired deleted users: %w", err)
	}
	return ids, nil
}

// ErrFilesRemain is returned by PurgeUserRecord while the user still owns files
// or folder contents. The caller removes those first and tries again.
var ErrFilesRemain = errors.New("user still owns files")

// lockDeletedUser locks a soft-deleted user's row inside tx. RestoreUser takes
// the same lock, so a restore can't land between a purge step's checks and its
// deletes. Returns sql.ErrNoRows if the account is live or gone.
func lockDeletedUser(tx *sqlx.Tx, id int64) error {
	var found int64
	return tx.Get(&found, `SELECT id FROM users WHERE id = $1 AND deleted_at IS NOT NULL FOR UPDATE`, id)
}

// PurgeUserFilesBatch hard-deletes up to limit of the files a deleted user is
// responsible for, with their share links: every file the user created and
// every file inside a folder the user owns. It returns the deleted rows so the
// caller can remove their blobs and fix quotas. An empty result means none are
// left. Returns sql.ErrNoRows if the account is live or gone.
func PurgeUserFilesBatch(id int64, limit int) ([]sdk.File, error) {
	tx, err := DB.Beginx()
	if err != nil {
		return nil, fmt.Errorf("unable to purge files of user (id '%d'): %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockDeletedUser(tx, id); err != nil {
		return nil, fmt.Errorf("unable to purge files of user (id '%d'): %w", id, err)
	}

	rows, err := tx.Query(ownedFoldersCTE+`,
		batch AS (
			SELECT id FROM files WHERE created_by = $1 OR parent_id IN (SELECT id FROM owned) ORDER BY id LIMIT $2
		),
		revoked AS (
			DELETE FROM share_links WHERE file_id IN (SELECT id FROM batch)
		)
		DELETE FROM files WHERE id IN (SELECT id FROM batch) RETURNING uuid, created_by, file_size`, id, limit)
	if err != nil {
		return nil, fmt.Errorf("unable to purge files of user (id '%d'): %w", id, err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var files []sdk.File
	for rows.Next() {
		var f sdk.File
		if err := rows.Scan(&f.UUID, &f.CreatedBy, &f.FileSize); err != nil {
			return nil, fmt.Errorf("unable to purge files of user (id '%d'): %w", id, err)
		}
		files = append(files, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("unable to purge files of user (id '%d'): %w", id, err)
	}
	// The rows must be closed before the commit, or the transaction stays busy.
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("unable to purge files of user (id '%d'): %w", id, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("unable to purge files of user (id '%d'): %w", id, err)
	}
	return files, nil
}

// PurgeUserRecord removes what's left of a deleted user once their files are
// gone: their folders, share links and grants, sessions, and the account row.
// It returns the upload session IDs that were deleted, so the caller can remove
// their partial blobs. Returns ErrFilesRemain if files remain, and sql.ErrNoRows
// if the account is live or gone.
func PurgeUserRecord(id int64) ([]string, error) {
	tx, err := DB.Beginx()
	if err != nil {
		return nil, fmt.Errorf("unable to purge user (id '%d'): %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockDeletedUser(tx, id); err != nil {
		return nil, fmt.Errorf("unable to purge user (id '%d'): %w", id, err)
	}

	var remain bool
	if err := tx.Get(&remain, ownedFoldersCTE+` SELECT EXISTS (SELECT 1 FROM files WHERE created_by = $1 OR parent_id IN (SELECT id FROM owned))`, id); err != nil {
		return nil, fmt.Errorf("unable to purge user (id '%d'): %w", id, err)
	}
	if remain {
		return nil, ErrFilesRemain
	}

	// Folder links on owned folders go with the folders (ON DELETE CASCADE).
	// Grants and links the user made on other people's items are removed by
	// creator or grantee. sessions has no foreign key, so it's deleted here.
	statements := []string{
		ownedFoldersCTE + ` DELETE FROM folders WHERE id IN (SELECT id FROM owned)`,
		`DELETE FROM share_folder_links WHERE created_by = $1`,
		`DELETE FROM share_links WHERE created_by = $1`,
		`DELETE FROM user_shares WHERE shared_by = $1 OR grantee_id = $1`,
		`DELETE FROM sessions WHERE user_id = $1`,
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement, id); err != nil {
			return nil, fmt.Errorf("unable to purge user (id '%d', statement '%s'): %w", id, statement, err)
		}
	}

	// upload_sessions has no ON DELETE for user_id or owner_id, so the user's
	// own uploads and other users' uploads into the user's drive must go
	// before the user.
	var uploadIDs []string
	if err := tx.Select(&uploadIDs, `DELETE FROM upload_sessions WHERE $1 IN (user_id, owner_id) RETURNING id::text`, id); err != nil {
		return nil, fmt.Errorf("unable to purge user (id '%d'): delete upload sessions: %w", id, err)
	}

	if _, err := tx.Exec(`DELETE FROM users WHERE id = $1`, id); err != nil {
		return nil, fmt.Errorf("unable to purge user (id '%d'): %w", id, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("unable to purge user (id '%d'): %w", id, err)
	}
	return uploadIDs, nil
}
