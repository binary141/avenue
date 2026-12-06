package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"avenue/backend/sdk"
	"avenue/backend/shared"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

func CreateFolder(f *sdk.Folder) (string, error) {
	if f.UUID == "" {
		f.UUID = uuid.NewString()
	}
	err := DB.QueryRow(`
		INSERT INTO folders (uuid, name, parent_id, owner_id)
		VALUES ($1, $2, NULLIF($3, 0), $4)
		RETURNING id, COALESCE(parent_id, 0)
	`, f.UUID, f.Name, f.ParentID, f.OwnerID).Scan(&f.ID, &f.ParentID)
	if err != nil {
		return f.UUID, fmt.Errorf("unable to create folder: %w", err)
	}
	return f.UUID, nil
}

// GetFolder returns a non-trashed folder that userID owns. Use
// GetFolderForUser where shared access is enough.
func GetFolder(folderID, userID string) (*sdk.Folder, error) {
	return GetFolderForUser(folderID, userID, AccessOwner)
}

// GetFolderForUser returns a non-trashed folder if userID has at least the
// given access level on it (AccessViewer, AccessEditor or AccessOwner) —
// through owning it, or a grant on it or a folder above it. Returns
// sql.ErrNoRows otherwise, whether or not the folder exists.
func GetFolderForUser(folderID, userID string, minAccess int) (*sdk.Folder, error) {
	var f sdk.Folder
	err := DB.QueryRow(
		`SELECT id, uuid, name, COALESCE(parent_id, 0), owner_id FROM folders
		 WHERE uuid=$1 AND deleted_at IS NULL AND folder_access(id, $2::BIGINT) >= $3`,
		folderID, userID, minAccess,
	).Scan(&f.ID, &f.UUID, &f.Name, &f.ParentID, &f.OwnerID)
	if err != nil {
		return nil, fmt.Errorf("unable to get folder for user (folderID '%s', userID '%s'): %w", folderID, userID, err)
	}
	return &f, nil
}

// UpdateFolder renames a folder if userID has edit access to it. Returns
// sql.ErrNoRows if the folder doesn't exist or userID can't edit it.
func UpdateFolder(f sdk.Folder, userID string) error {
	res, err := DB.Exec(
		`UPDATE folders SET name=$2 WHERE uuid=$1 AND deleted_at IS NULL AND folder_access(id, $3::BIGINT) >= $4`,
		f.UUID, f.Name, userID, AccessEditor,
	)
	return requireRowsAffected(res, err)
}

// folderSubtreeIDs returns the id of rootID plus the ids of every folder
// nested under it, at any depth.
func folderSubtreeIDs(q sqlx.Queryer, rootID int64) ([]int64, error) {
	rows, err := q.Query(`
		WITH RECURSIVE subtree AS (
			SELECT id FROM folders WHERE id = $1
			UNION ALL
			SELECT f.id FROM folders f
			INNER JOIN subtree s ON f.parent_id = s.id
		)
		SELECT id FROM subtree
	`, rootID)
	if err != nil {
		return nil, fmt.Errorf("unable to get folder subtree ids: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("unable to get folder subtree ids: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ZipFileEntry is a file within a folder download, along with its path
// relative to the root of the zip archive (rooted at the downloaded folder
// itself, so nested subfolders are preserved).
type ZipFileEntry struct {
	UUID      string
	Name      string
	CreatedBy int64
	CreatedAt time.Time
	DirPath   string
}

// ListFolderFilesForZip returns every file nested (at any depth) under
// folderID, if userID can see it, along with the path of the containing folder
// relative to folderID's own name. Used to build a folder download zip that
// preserves the folder's directory structure.
func ListFolderFilesForZip(folderID, userID string) ([]ZipFileEntry, error) {
	rows, err := DB.Query(`
		WITH RECURSIVE subtree AS (
			SELECT id, name::text AS dir_path
			FROM folders
			WHERE uuid = $1 AND folder_access(id, $2::BIGINT) >= $3 AND deleted_at IS NULL
			UNION ALL
			SELECT f.id, s.dir_path || '/' || f.name
			FROM folders f
			INNER JOIN subtree s ON f.parent_id = s.id
			WHERE f.deleted_at IS NULL
		)
		SELECT files.uuid, files.name, files.created_by, files.created_at, subtree.dir_path
		FROM subtree
		JOIN files ON files.parent_id = subtree.id
		WHERE files.deleted_at IS NULL
		ORDER BY subtree.dir_path, files.name, files.id
	`, folderID, userID, AccessViewer)
	if err != nil {
		return nil, fmt.Errorf("unable to list folder files for zip: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var entries []ZipFileEntry
	for rows.Next() {
		var e ZipFileEntry
		if err := rows.Scan(&e.UUID, &e.Name, &e.CreatedBy, &e.CreatedAt, &e.DirPath); err != nil {
			return nil, fmt.Errorf("unable to list folder files for zip: %w", err)
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// TrashFolder soft-deletes folderID and its entire subtree (nested folders
// and all files within them) if userID owns it or has edit access to the
// folder it lives in (see folder_can_restructure), and revokes any share links pointing into
// that subtree.
func TrashFolder(folderID, userID string) error {
	tx, err := DB.Beginx()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var rootID int64
	err = tx.QueryRow(
		`SELECT id FROM folders WHERE uuid=$1 AND folder_can_restructure(id, $2::BIGINT) AND deleted_at IS NULL`,
		folderID, userID,
	).Scan(&rootID)
	if err != nil {
		return fmt.Errorf("unable to trash folder (folderID '%s', userID '%s'): %w", folderID, userID, err)
	}

	ids, err := folderSubtreeIDs(tx, rootID)
	if err != nil {
		return fmt.Errorf("unable to trash folder (folderID '%s', userID '%s'): %w", folderID, userID, err)
	}

	if _, err := tx.Exec(`UPDATE folders SET deleted_at = now() WHERE id = ANY($1) AND deleted_at IS NULL`, pq.Array(ids)); err != nil {
		return fmt.Errorf("unable to trash folder (folderID '%s', userID '%s'): %w", folderID, userID, err)
	}
	if _, err := tx.Exec(`UPDATE files SET deleted_at = now() WHERE parent_id = ANY($1) AND deleted_at IS NULL`, pq.Array(ids)); err != nil {
		return fmt.Errorf("unable to trash folder (folderID '%s', userID '%s'): %w", folderID, userID, err)
	}
	if _, err := tx.Exec(`DELETE FROM share_folder_links WHERE folder_id = ANY($1)`, pq.Array(ids)); err != nil {
		return fmt.Errorf("unable to trash folder (folderID '%s', userID '%s'): %w", folderID, userID, err)
	}
	if _, err := tx.Exec(`DELETE FROM share_links WHERE file_id IN (SELECT id FROM files WHERE parent_id = ANY($1))`, pq.Array(ids)); err != nil {
		return fmt.Errorf("unable to trash folder (folderID '%s', userID '%s'): %w", folderID, userID, err)
	}

	return tx.Commit()
}

// BulkTrash soft-deletes the given files and folders (recursively for each
// folder, same as TrashFolder) for userID in a single transaction. IDs that
// don't exist or that userID can't trash are silently skipped, matching the
// access semantics of TrashFileForUser/TrashFolder.
func BulkTrash(fileIDs, folderIDs []string, userID string) error {
	tx, err := DB.Beginx()
	if err != nil {
		return fmt.Errorf("unable to bulk trash (userID '%s'): %w", userID, err)
	}
	defer func() { _ = tx.Rollback() }()

	var subtreeIDs []int64
	if len(folderIDs) > 0 {
		rows, err := tx.Query(`
			WITH RECURSIVE subtree AS (
				SELECT id FROM folders
				WHERE uuid = ANY($1::text[]) AND folder_can_restructure(id, $2::BIGINT) AND deleted_at IS NULL
				UNION ALL
				SELECT f.id FROM folders f
				INNER JOIN subtree s ON f.parent_id = s.id
				WHERE f.deleted_at IS NULL
			)
			SELECT id FROM subtree
		`, pq.Array(folderIDs), userID)
		if err != nil {
			return fmt.Errorf("unable to bulk trash (userID '%s'): %w", userID, err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				if err != nil {
					return fmt.Errorf("unable to bulk trash (userID '%s'): %w", userID, err)
				}
				return nil
			}
			subtreeIDs = append(subtreeIDs, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			if err != nil {
				return fmt.Errorf("unable to bulk trash (userID '%s'): %w", userID, err)
			}
			return nil
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("unable to close rows: %w", err)
		}
	}

	if len(subtreeIDs) > 0 {
		if _, err := tx.Exec(`UPDATE folders SET deleted_at = now() WHERE id = ANY($1) AND deleted_at IS NULL`, pq.Array(subtreeIDs)); err != nil {
			return fmt.Errorf("unable to bulk trash (userID '%s'): %w", userID, err)
		}
		if _, err := tx.Exec(`UPDATE files SET deleted_at = now() WHERE parent_id = ANY($1) AND deleted_at IS NULL`, pq.Array(subtreeIDs)); err != nil {
			return fmt.Errorf("unable to bulk trash (userID '%s'): %w", userID, err)
		}
		if _, err := tx.Exec(`DELETE FROM share_folder_links WHERE folder_id = ANY($1)`, pq.Array(subtreeIDs)); err != nil {
			return fmt.Errorf("unable to bulk trash (userID '%s'): %w", userID, err)
		}
		if _, err := tx.Exec(`DELETE FROM share_links WHERE file_id IN (SELECT id FROM files WHERE parent_id = ANY($1))`, pq.Array(subtreeIDs)); err != nil {
			return fmt.Errorf("unable to bulk trash (userID '%s'): %w", userID, err)
		}
	}

	if len(fileIDs) > 0 {
		// Only links for files that were actually trashed are removed, so
		// ids the caller can't restructure keep their share links.
		var trashedIDs []int64
		if err := tx.Select(&trashedIDs, `
			UPDATE files SET deleted_at = now() WHERE uuid = ANY($1::text[]) AND deleted_at IS NULL
			  AND file_can_restructure(id, $2::BIGINT)
			RETURNING id
		`, pq.Array(fileIDs), userID); err != nil {
			return fmt.Errorf("unable to bulk trash (userID '%s'): %w", userID, err)
		}
		if _, err := tx.Exec(`DELETE FROM share_links WHERE file_id = ANY($1)`, pq.Array(trashedIDs)); err != nil {
			return fmt.Errorf("unable to bulk trash (userID '%s'): %w", userID, err)
		}
	}

	return tx.Commit()
}

// BulkRestore un-trashes the given files and folders (recursively for each
// folder, same as RestoreFolder) for userID in a single transaction. IDs
// that don't exist, aren't owned by userID, or aren't currently trashed are
// silently skipped, matching the ownership semantics of
// RestoreFileForUser/RestoreFolder.
func BulkRestore(fileIDs, folderIDs []string, userID string) error {
	tx, err := DB.Beginx()
	if err != nil {
		return fmt.Errorf("unable to bulk restore (userID '%s'): %w", userID, err)
	}
	defer func() { _ = tx.Rollback() }()

	var subtreeIDs []int64
	if len(folderIDs) > 0 {
		rows, err := tx.Query(`
			WITH RECURSIVE roots AS (
				SELECT id FROM folders
				WHERE uuid = ANY($1::text[]) AND owner_id = $2::BIGINT AND deleted_at IS NOT NULL
			), subtree AS (
				SELECT id FROM roots
				UNION ALL
				SELECT f.id FROM folders f
				INNER JOIN subtree s ON f.parent_id = s.id
			)
			SELECT id FROM subtree
		`, pq.Array(folderIDs), userID)
		if err != nil {
			return fmt.Errorf("unable to bulk restore (userID '%s'): %w", userID, err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				if err != nil {
					return fmt.Errorf("unable to bulk restore (userID '%s'): %w", userID, err)
				}
				return nil
			}
			subtreeIDs = append(subtreeIDs, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			if err != nil {
				return fmt.Errorf("unable to bulk restore (userID '%s'): %w", userID, err)
			}
			return nil
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("unable to close rows: %w", err)
		}
	}

	if len(subtreeIDs) > 0 {
		if _, err := tx.Exec(`UPDATE folders SET deleted_at = NULL WHERE id = ANY($1)`, pq.Array(subtreeIDs)); err != nil {
			return fmt.Errorf("unable to bulk restore (userID '%s'): %w", userID, err)
		}
		if _, err := tx.Exec(`UPDATE files SET deleted_at = NULL WHERE parent_id = ANY($1)`, pq.Array(subtreeIDs)); err != nil {
			return fmt.Errorf("unable to bulk restore (userID '%s'): %w", userID, err)
		}
	}

	if len(fileIDs) > 0 {
		if _, err := tx.Exec(`
			UPDATE files SET deleted_at = NULL WHERE uuid = ANY($1::text[]) AND deleted_at IS NOT NULL
			  AND file_access(id, $2::BIGINT) = $3
		`, pq.Array(fileIDs), userID, AccessOwner); err != nil {
			return fmt.Errorf("unable to bulk restore (userID '%s'): %w", userID, err)
		}
	}

	return tx.Commit()
}

// ErrCrossOwnerMove is returned by BulkMove when an item would end up in a
// different owner's tree than it came from — e.g. an editor moving something
// out of a folder shared with them into their own drive. Quota and ownership
// are tracked per tree owner, so that isn't a plain move.
var ErrCrossOwnerMove = errors.New("cannot move items between different owners' drives")

// ErrMoveIntoSelf is returned by BulkMove when a folder would be moved into
// itself or one of its own descendants.
var ErrMoveIntoSelf = errors.New("cannot move a folder into itself or one of its own subfolders")

// BulkMove moves the given files and folders to a new parent folder (or the
// root, if parent is "") for userID in a single transaction. userID needs edit
// access to the destination folder, and to be allowed to restructure each item
// (see folder_can_restructure/file_can_restructure); IDs that don't exist or
// that userID can't move are silently skipped, matching the access semantics
// of UpdateFile/UpdateFolder. Moving a folder into itself or one of its own
// descendants is rejected, since that would disconnect it from the tree, and
// so is moving anything across owners (ErrCrossOwnerMove).
func BulkMove(fileIDs, folderIDs []string, parent, userID string) error {
	tx, err := DB.Beginx()
	if err != nil {
		return fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
	}
	defer func() { _ = tx.Rollback() }()

	// destOwner is who owns the tree the items are landing in: the caller for
	// the root, otherwise the destination folder's owner.
	var parentID sql.NullInt64
	var destOwner int64
	if parent != "" {
		var id, owner int64
		if err := tx.QueryRow(
			`SELECT id, owner_id FROM folders WHERE uuid=$1 AND deleted_at IS NULL AND folder_access(id, $2::BIGINT) >= $3`,
			parent, userID, AccessEditor,
		).Scan(&id, &owner); err != nil {
			return fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
		}
		parentID = sql.NullInt64{Int64: id, Valid: true}
		destOwner = owner
	} else if err := tx.QueryRow(`SELECT $1::BIGINT`, userID).Scan(&destOwner); err != nil {
		return fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
	}

	var crossOwner int
	if err := tx.QueryRow(`
		SELECT
			(SELECT COUNT(*) FROM folders
			 WHERE uuid = ANY($1::text[]) AND deleted_at IS NULL
			   AND folder_can_restructure(id, $3::BIGINT) AND owner_id <> $4)
			+
			(SELECT COUNT(*) FROM files
			 WHERE uuid = ANY($2::text[]) AND deleted_at IS NULL
			   AND file_can_restructure(id, $3::BIGINT)
			   AND COALESCE((SELECT p.owner_id FROM folders p WHERE p.id = files.parent_id), created_by) <> $4)
	`, pq.Array(folderIDs), pq.Array(fileIDs), userID, destOwner).Scan(&crossOwner); err != nil {
		return fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
	}
	if crossOwner > 0 {
		return ErrCrossOwnerMove
	}

	if len(folderIDs) > 0 && parentID.Valid {
		var inSubtree bool
		if err := tx.QueryRow(`
			WITH RECURSIVE subtree AS (
				SELECT id FROM folders WHERE uuid = ANY($1::text[]) AND folder_can_restructure(id, $2::BIGINT)
				UNION ALL
				SELECT f.id FROM folders f INNER JOIN subtree s ON f.parent_id = s.id
			)
			SELECT EXISTS(SELECT 1 FROM subtree WHERE id = $3)
		`, pq.Array(folderIDs), userID, parentID.Int64).Scan(&inSubtree); err != nil {
			return fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
		}
		if inSubtree {
			return ErrMoveIntoSelf
		}
	}

	if len(folderIDs) > 0 {
		if _, err := tx.Exec(
			`UPDATE folders SET parent_id=$1 WHERE uuid = ANY($2::text[]) AND deleted_at IS NULL AND folder_can_restructure(id, $3::BIGINT)`,
			parentID, pq.Array(folderIDs), userID,
		); err != nil {
			return fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
		}
	}

	if len(fileIDs) > 0 {
		if _, err := tx.Exec(`
			UPDATE files SET parent_id=$1 WHERE uuid = ANY($2::text[]) AND deleted_at IS NULL
			  AND file_can_restructure(id, $3::BIGINT)
		`, parentID, pq.Array(fileIDs), userID); err != nil {
			return fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
		}
	}

	return tx.Commit()
}

// RestoreFolder un-trashes folderID and its entire trashed subtree.
//
// Note: if a file or subfolder inside folderID was independently trashed
// before folderID itself was trashed, restoring folderID will also restore
// it — a folder restore brings back everything currently inside it.
func RestoreFolder(folderID, ownerID string) error {
	tx, err := DB.Beginx()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var rootID int64
	err = tx.QueryRow(
		`SELECT id FROM folders WHERE uuid=$1 AND owner_id=$2::BIGINT AND deleted_at IS NOT NULL`,
		folderID, ownerID,
	).Scan(&rootID)
	if err != nil {
		return fmt.Errorf("unable to restore folder (folderID '%s', ownerID '%s'): %w", folderID, ownerID, err)
	}

	ids, err := folderSubtreeIDs(tx, rootID)
	if err != nil {
		return fmt.Errorf("unable to restore folder (folderID '%s', ownerID '%s'): %w", folderID, ownerID, err)
	}

	if _, err := tx.Exec(`UPDATE folders SET deleted_at = NULL WHERE id = ANY($1)`, pq.Array(ids)); err != nil {
		return fmt.Errorf("unable to restore folder (folderID '%s', ownerID '%s'): %w", folderID, ownerID, err)
	}
	if _, err := tx.Exec(`UPDATE files SET deleted_at = NULL WHERE parent_id = ANY($1)`, pq.Array(ids)); err != nil {
		return fmt.Errorf("unable to restore folder (folderID '%s', ownerID '%s'): %w", folderID, ownerID, err)
	}

	return tx.Commit()
}

// PurgeFolder permanently deletes a trashed folder and its entire subtree
// (folders and files) from the database. It returns the files that were
// deleted so the caller can remove their blobs from the filesystem and
// reconcile quota usage.
func PurgeFolder(folderID, ownerID string) ([]sdk.File, error) {
	tx, err := DB.Beginx()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var rootID int64
	err = tx.QueryRow(
		`SELECT id FROM folders WHERE uuid=$1 AND owner_id=$2::BIGINT AND deleted_at IS NOT NULL`,
		folderID, ownerID,
	).Scan(&rootID)
	if err != nil {
		return nil, fmt.Errorf("unable to purge folder: %w", err)
	}

	ids, err := folderSubtreeIDs(tx, rootID)
	if err != nil {
		return nil, fmt.Errorf("unable to purge folder: %w", err)
	}

	rows, err := tx.Query(`DELETE FROM files WHERE parent_id = ANY($1) RETURNING uuid, created_by, file_size`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("unable to purge folder: %w", err)
	}
	var files []sdk.File
	for rows.Next() {
		var f sdk.File
		if err := rows.Scan(&f.UUID, &f.CreatedBy, &f.FileSize); err != nil {
			_ = rows.Close()
			if err != nil {
				return nil, fmt.Errorf("unable to purge folder: %w", err)
			}
			return nil, nil
		}
		files = append(files, f)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		if err != nil {
			return nil, fmt.Errorf("unable to purge folder: %w", err)
		}
		return nil, nil
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("unable to close rows: %w", err)
	}

	if _, err := tx.Exec(`DELETE FROM folders WHERE id = ANY($1)`, pq.Array(ids)); err != nil {
		return nil, fmt.Errorf("unable to purge folder: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("unable to purge folder: %w", err)
	}

	return files, nil
}

// ListExpiredTrashedFolders returns folders that have been sitting in the
// trash longer than cutoff and are eligible for a system-wide sweep — i.e.
// trashed folders whose parent is not itself trashed. Nested folders/files
// are purged along with their expired ancestor by PurgeFolder, regardless of
// their own deleted_at.
func ListExpiredTrashedFolders(cutoff time.Time) ([]sdk.Folder, error) {
	rows, err := DB.Query(`
		SELECT f.uuid, f.owner_id
		FROM folders f
		LEFT JOIN folders p ON p.id = f.parent_id
		WHERE f.deleted_at IS NOT NULL AND f.deleted_at < $1
		  AND p.deleted_at IS NULL -- also true when the LEFT JOIN found no parent row
		ORDER BY f.id
	`, cutoff)
	if err != nil {
		return nil, fmt.Errorf("unable to list expired trashed folders: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var folders []sdk.Folder
	for rows.Next() {
		var f sdk.Folder
		if err := rows.Scan(&f.UUID, &f.OwnerID); err != nil {
			return nil, fmt.Errorf("unable to list expired trashed folders: %w", err)
		}
		folders = append(folders, f)
	}
	return folders, rows.Err()
}

// ListTrashedFolders returns the folders the user explicitly trashed —
// i.e. trashed folders whose parent is not itself trashed. Folders that are
// only in the trash because an ancestor was trashed are omitted; they come
// back into view when that ancestor is restored.
func ListTrashedFolders(ownerID string) ([]sdk.Folder, error) {
	rows, err := DB.Query(`
		SELECT f.id, f.uuid, f.name, COALESCE(f.parent_id, 0), f.owner_id, f.deleted_at
		FROM folders f
		LEFT JOIN folders p ON p.id = f.parent_id
		WHERE f.owner_id = $1::BIGINT AND f.deleted_at IS NOT NULL
		  AND p.deleted_at IS NULL -- also true when the LEFT JOIN found no parent row
		ORDER BY f.deleted_at DESC, f.id DESC
	`, ownerID)
	if err != nil {
		return nil, fmt.Errorf("unable to list trashed folders: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var folders []sdk.Folder
	for rows.Next() {
		var f sdk.Folder
		if err := rows.Scan(&f.ID, &f.UUID, &f.Name, &f.ParentID, &f.OwnerID, &f.DeletedAt); err != nil {
			return nil, fmt.Errorf("unable to list trashed folders: %w", err)
		}
		folders = append(folders, f)
	}
	return folders, rows.Err()
}

// CountTrashedFolders returns the total number of trashed folders for
// ownerID, for computing pagination totals alongside db.ListTrashedItems.
func CountTrashedFolders(ownerID string) (int, error) {
	var count int
	err := DB.QueryRow(`
		SELECT COUNT(*)
		FROM folders f
		LEFT JOIN folders p ON p.id = f.parent_id
		WHERE f.owner_id = $1::BIGINT AND f.deleted_at IS NOT NULL
		  AND p.deleted_at IS NULL -- also true when the LEFT JOIN found no parent row
	`, ownerID).Scan(&count)
	if err != nil {
		return count, fmt.Errorf("unable to count trashed folders: %w", err)
	}
	return count, nil
}

// ListChildFolder lists the child folders of parentID that userID can see,
// ordered by name, then id so pagination is stable. sortDir is validated and
// mapped to a SQL keyword since placeholders can't parameterize ORDER BY.
func ListChildFolder(parentID, userID string, sortDir sdk.SortDirection, limit, offset int) ([]sdk.Folder, error) {
	dir, err := sqlSortDirection(sortDir)
	if err != nil {
		return nil, fmt.Errorf("unable to list child folders of '%s': %w", parentID, err)
	}

	query := `
		SELECT id, uuid, name, COALESCE(parent_id, 0), owner_id FROM folders
		WHERE parent_id = (SELECT id FROM folders WHERE uuid = $1 AND folder_access(id, $2::BIGINT) >= $5)
			  AND deleted_at IS NULL ORDER BY name ` + dir + `, id LIMIT $3 OFFSET $4`
	args := []any{parentID, userID, limit, offset, AccessViewer}
	if parentID == "" || parentID == shared.ROOTFOLDERID {
		query = `SELECT id, uuid, name, COALESCE(parent_id, 0), owner_id FROM folders WHERE parent_id IS NULL AND owner_id=$1::BIGINT AND deleted_at IS NULL ORDER BY name ` + dir + `, id LIMIT $2 OFFSET $3`
		args = []any{userID, limit, offset}
	}
	rows, err := DB.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("unable to list child folder (parentID '%s', userID '%s'): %w", parentID, userID, err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var folders []sdk.Folder
	for rows.Next() {
		var f sdk.Folder
		if err := rows.Scan(&f.ID, &f.UUID, &f.Name, &f.ParentID, &f.OwnerID); err != nil {
			return nil, fmt.Errorf("unable to list child folder (parentID '%s', userID '%s'): %w", parentID, userID, err)
		}
		folders = append(folders, f)
	}
	return folders, rows.Err()
}

// CountChildFolders returns the total number of (non-deleted) child folders
// of parentID, for computing pagination totals alongside ListChildFolder.
func CountChildFolders(parentID, userID string) (int, error) {
	var count int

	if parentID == "" || parentID == shared.ROOTFOLDERID {
		err := DB.QueryRow(
			`SELECT COUNT(*) FROM folders WHERE parent_id IS NULL AND owner_id=$1::BIGINT AND deleted_at IS NULL`,
			userID,
		).Scan(&count)
		if err != nil {
			return count, fmt.Errorf("unable to count child folders: %w", err)
		}
		return count, nil
	}

	err := DB.QueryRow(`
		SELECT COUNT(*) FROM folders
		WHERE parent_id = (SELECT id FROM folders WHERE uuid = $1 AND folder_access(id, $2::BIGINT) >= $3)
			  AND deleted_at IS NULL`,
		parentID, userID, AccessViewer,
	).Scan(&count)
	if err != nil {
		return count, fmt.Errorf("unable to count child folders: %w", err)
	}
	return count, nil
}

// ListFolderParents returns folderID followed by its ancestors, leaf-first,
// stopping at the last folder userID can see. For a shared folder that means
// the trail ends at the shared folder itself instead of leaking the names of
// the owner's private folders above it.
func ListFolderParents(folderID, userID string) ([]sdk.Folder, error) {
	rows, err := DB.Query(`
		WITH RECURSIVE folder_breadcrumbs (id, uuid, name, parent_id, owner_id, depth) AS (
			SELECT id, uuid, name, parent_id, owner_id, 0
			FROM folders
			WHERE uuid = $2 AND folder_access(id, $1::BIGINT) >= $3

			UNION ALL

			SELECT p.id, p.uuid, p.name, p.parent_id, p.owner_id, c.depth + 1
			FROM folders p
			INNER JOIN folder_breadcrumbs c ON p.id = c.parent_id
			WHERE folder_access(p.id, $1::BIGINT) >= $3
		)
		SELECT id, uuid, name, COALESCE(parent_id, 0), owner_id FROM folder_breadcrumbs
		ORDER BY depth, id
	`, userID, folderID, AccessViewer)
	if err != nil {
		return nil, fmt.Errorf("unable to list folder parents: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var folders []sdk.Folder
	for rows.Next() {
		var f sdk.Folder
		if err := rows.Scan(&f.ID, &f.UUID, &f.Name, &f.ParentID, &f.OwnerID); err != nil {
			return nil, fmt.Errorf("unable to list folder parents: %w", err)
		}
		folders = append(folders, f)
	}
	return folders, rows.Err()
}
