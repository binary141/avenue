package db

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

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

// ErrCrossOwnerMove is returned by BulkMove when an item would end up in a
// different owner's tree than it came from — e.g. an editor moving something
// out of a folder shared with them into their own drive. Quota and ownership
// are tracked per tree owner, so that isn't a plain move.
var ErrCrossOwnerMove = errors.New("cannot move items between different owners' drives")

// ErrMoveIntoSelf is returned by BulkMove when a folder would be moved into
// itself or one of its own descendants.
var ErrMoveIntoSelf = errors.New("cannot move a folder into itself or one of its own subfolders")

// CreateFolder inserts f. It returns a *NameConflictError if the parent already
// holds a live folder with that name.
func CreateFolder(f *sdk.Folder) (string, error) {
	if f.UUID == "" {
		f.UUID = uuid.NewString()
	}

	tx, err := DB.Beginx()
	if err != nil {
		return f.UUID, fmt.Errorf("unable to create folder: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	parentID := sql.NullInt64{Int64: f.ParentID, Valid: f.ParentID != 0}
	if err := lockSiblings(tx, parentID, f.OwnerID); err != nil {
		return f.UUID, err
	}
	taken, err := siblingFolderNames(tx, parentID, f.OwnerID)
	if err != nil {
		return f.UUID, err
	}
	if len(taken[f.Name]) > 0 {
		return f.UUID, &NameConflictError{Conflicts: []sdk.ConflictItem{{Type: sdk.FolderItemTypeFolder, Name: f.Name}}}
	}

	err = tx.QueryRow(`
		INSERT INTO folders (uuid, name, parent_id, owner_id)
		VALUES ($1, $2, NULLIF($3, 0), $4)
		RETURNING id, COALESCE(parent_id, 0)
	`, f.UUID, f.Name, f.ParentID, f.OwnerID).Scan(&f.ID, &f.ParentID)
	if err != nil {
		return f.UUID, fmt.Errorf("unable to create folder: %w", err)
	}
	if err := tx.Commit(); err != nil {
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
// sql.ErrNoRows if the folder doesn't exist or userID can't edit it, and a
// *NameConflictError if its parent already holds another live folder with the
// new name.
func UpdateFolder(f sdk.Folder, userID string) error {
	tx, err := DB.Beginx()
	if err != nil {
		return fmt.Errorf("unable to update folder (folderID '%s', userID '%s'): %w", f.UUID, userID, err)
	}
	defer func() { _ = tx.Rollback() }()

	var id, ownerID int64
	var parentID sql.NullInt64
	if err := tx.QueryRow(
		`SELECT id, parent_id, owner_id FROM folders WHERE uuid=$1 AND deleted_at IS NULL AND folder_access(id, $2::BIGINT) >= $3`,
		f.UUID, userID, AccessEditor,
	).Scan(&id, &parentID, &ownerID); err != nil {
		return fmt.Errorf("unable to update folder (folderID '%s', userID '%s'): %w", f.UUID, userID, err)
	}

	if err := lockSiblings(tx, parentID, ownerID); err != nil {
		return err
	}
	taken, err := siblingFolderNames(tx, parentID, ownerID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(taken[f.Name], func(other int64) bool { return other != id }) {
		return &NameConflictError{Conflicts: []sdk.ConflictItem{{Type: sdk.FolderItemTypeFolder, ID: f.UUID, Name: f.Name}}}
	}

	if _, err := tx.Exec(`UPDATE folders SET name=$2 WHERE id=$1`, id, f.Name); err != nil {
		return fmt.Errorf("unable to update folder (folderID '%s', userID '%s'): %w", f.UUID, userID, err)
	}
	return tx.Commit()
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

// ListFolderTreeFilesForZip returns every live file nested (at any depth) under
// rootID, with the path of each file's containing folder starting at rootID's
// own name. Used to build a folder zip that preserves the directory structure.
// The caller must have already checked that the requester may see rootID.
func ListFolderTreeFilesForZip(rootID int64) ([]ZipFileEntry, error) {
	rows, err := DB.Query(`
		WITH RECURSIVE subtree AS (
			SELECT id, name::text AS dir_path
			FROM folders
			WHERE id = $1 AND deleted_at IS NULL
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
	`, rootID)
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

// trashSubtrees soft-deletes folderIDs and the files directly inside them,
// and revokes the share links pointing at any of them.
func trashSubtrees(tx *sqlx.Tx, folderIDs []int64) error {
	if len(folderIDs) == 0 {
		return nil
	}

	statements := []string{
		`UPDATE folders SET deleted_at = now() WHERE id = ANY($1) AND deleted_at IS NULL`,
		`UPDATE files SET deleted_at = now() WHERE parent_id = ANY($1) AND deleted_at IS NULL`,
		`DELETE FROM share_folder_links WHERE folder_id = ANY($1)`,
		`DELETE FROM share_links WHERE file_id IN (SELECT id FROM files WHERE parent_id = ANY($1))`,
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement, pq.Array(folderIDs)); err != nil {
			return fmt.Errorf("unable to trash folder subtrees (statement '%s'): %w", statement, err)
		}
	}
	return nil
}

// restoreSubtrees un-trashes folderIDs and the files directly inside them.
func restoreSubtrees(tx *sqlx.Tx, folderIDs []int64) error {
	if len(folderIDs) == 0 {
		return nil
	}

	statements := []string{
		`UPDATE folders SET deleted_at = NULL WHERE id = ANY($1)`,
		`UPDATE files SET deleted_at = NULL WHERE parent_id = ANY($1)`,
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement, pq.Array(folderIDs)); err != nil {
			return fmt.Errorf("unable to restore folder subtrees (statement '%s'): %w", statement, err)
		}
	}
	return nil
}

// TrashFolder soft-deletes folderID and its entire subtree (nested folders
// and all files within them) if userID owns it or has edit access to the
// folder it lives in (see folder_can_restructure), and revokes any share links
// pointing into that subtree. Returns sql.ErrNoRows if there is no such
// folder or userID can't trash it.
func TrashFolder(folderID, userID string) error {
	tx, err := DB.Beginx()
	if err != nil {
		return fmt.Errorf("unable to trash folder (folderID '%s', userID '%s'): %w", folderID, userID, err)
	}
	defer func() { _ = tx.Rollback() }()

	var rootID int64
	err = tx.Get(&rootID,
		`SELECT id FROM folders WHERE uuid=$1 AND folder_can_restructure(id, $2::BIGINT) AND deleted_at IS NULL`,
		folderID, userID,
	)
	if err != nil {
		return fmt.Errorf("unable to trash folder (folderID '%s', userID '%s'): %w", folderID, userID, err)
	}

	ids, err := folderSubtreeIDs(tx, rootID)
	if err != nil {
		return err
	}
	if err := trashSubtrees(tx, ids); err != nil {
		return err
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

	if len(folderIDs) > 0 {
		var subtreeIDs []int64
		err := tx.Select(&subtreeIDs, `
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
		if err := trashSubtrees(tx, subtreeIDs); err != nil {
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

	if len(folderIDs) > 0 {
		var subtreeIDs []int64
		err := tx.Select(&subtreeIDs, `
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
		if err := restoreSubtrees(tx, subtreeIDs); err != nil {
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

// movingItem is a file or folder being moved: where it is now and its name.
type movingItem struct {
	ID        int64         `db:"id"`
	UUID      string        `db:"uuid"`
	Name      string        `db:"name"`
	Extension string        `db:"extension"`
	ParentID  sql.NullInt64 `db:"parent_id"`
}

// BulkMove moves the given files and folders to a new parent folder (or the
// root, if parent is "") for userID in a single transaction. userID needs edit
// access to the destination folder, and to be allowed to restructure each item
// (see folder_can_restructure/file_can_restructure); IDs that don't exist or
// that userID can't move are silently skipped, matching the access semantics
// of UpdateFile/UpdateFolder. Moving a folder into itself or one of its own
// descendants is rejected, since that would disconnect it from the tree, and
// so is moving anything across owners (ErrCrossOwnerMove).
//
// An item whose name is already taken in the destination is handled as
// strategy says (see sdk.ConflictStrategy); the items left where they were are
// returned. Items already in the destination stay put and don't conflict with
// themselves. Under sdk.ConflictFail it returns a *NameConflictError, and
// under sdk.ConflictReplace ErrReplaceForbidden if that would trash something
// userID may not delete.
func BulkMove(fileIDs, folderIDs []string, parent, userID string, strategy sdk.ConflictStrategy) ([]sdk.ConflictItem, error) {
	tx, err := DB.Beginx()
	if err != nil {
		return nil, fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
	}
	defer func() { _ = tx.Rollback() }()

	// destOwner is who owns the tree the items are landing in: the caller for
	// the root, otherwise the destination folder's owner.
	parentID, destOwner, err := resolveDestination(tx, parent, userID)
	if err != nil {
		return nil, err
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
		return nil, fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
	}
	if crossOwner > 0 {
		return nil, ErrCrossOwnerMove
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
			return nil, fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
		}
		if inSubtree {
			return nil, ErrMoveIntoSelf
		}
	}

	if err := lockSiblings(tx, parentID, destOwner); err != nil {
		return nil, err
	}

	var files, folders []movingItem
	if err := tx.Select(&files, `
		SELECT id, uuid, name, extension, parent_id FROM files
		WHERE uuid = ANY($1::text[]) AND deleted_at IS NULL AND file_can_restructure(id, $2::BIGINT)
		ORDER BY id
	`, pq.Array(fileIDs), userID); err != nil {
		return nil, fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
	}
	if err := tx.Select(&folders, `
		SELECT id, uuid, name, '' AS extension, parent_id FROM folders
		WHERE uuid = ANY($1::text[]) AND deleted_at IS NULL AND folder_can_restructure(id, $2::BIGINT)
		ORDER BY id
	`, pq.Array(folderIDs), userID); err != nil {
		return nil, fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
	}

	takenFiles, err := siblingFileNames(tx, parentID, destOwner)
	if err != nil {
		return nil, err
	}
	takenFolders, err := siblingFolderNames(tx, parentID, destOwner)
	if err != nil {
		return nil, err
	}

	folderPlan := planMoves(folders, takenFolders, parentID, sdk.FolderItemTypeFolder, strategy)
	filePlan := planMoves(files, takenFiles, parentID, sdk.FolderItemTypeFile, strategy)
	if conflicts := append(folderPlan.conflicts, filePlan.conflicts...); len(conflicts) > 0 {
		return nil, &NameConflictError{Conflicts: conflicts}
	}

	for _, m := range folderPlan.moves {
		if _, err := tx.Exec(`UPDATE folders SET parent_id=$1, name=$2 WHERE id=$3`, parentID, m.name, m.id); err != nil {
			return nil, fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
		}
	}
	for _, m := range filePlan.moves {
		if _, err := tx.Exec(`UPDATE files SET parent_id=$1, name=$2 WHERE id=$3`, parentID, m.name, m.id); err != nil {
			return nil, fmt.Errorf("unable to bulk move (parent '%s', userID '%s'): %w", parent, userID, err)
		}
	}

	// The items are in their new place, so what they replace can go. Trashing
	// afterwards keeps an item that was inside a replaced folder from being
	// trashed along with it.
	if err := trashFilesTx(tx, filePlan.replaced, userID); err != nil {
		return nil, err
	}
	if err := trashFoldersTx(tx, folderPlan.replaced, userID); err != nil {
		return nil, err
	}

	return append(folderPlan.skipped, filePlan.skipped...), tx.Commit()
}

// itemMove is one item to move and the name it takes there.
type itemMove struct {
	id   int64
	name string
}

// movePlan is what moving a set of files or folders into one destination comes
// to once their names are settled.
type movePlan struct {
	moves     []itemMove
	replaced  []int64 // existing items to trash to make room
	skipped   []sdk.ConflictItem
	conflicts []sdk.ConflictItem
}

// planMoves settles the name of each item being moved into the destination dest
// among taken, its existing siblings of the same kind. itemType is the kind,
// for reporting.
func planMoves(items []movingItem, taken siblings, dest sql.NullInt64, itemType string, strategy sdk.ConflictStrategy) movePlan {
	var plan movePlan
	for _, item := range items {
		if item.ParentID == dest {
			continue // already there
		}

		out := resolveName(taken, item.Name, item.Extension, strategy)
		switch {
		case out.Conflict:
			plan.conflicts = append(plan.conflicts, sdk.ConflictItem{Type: itemType, ID: item.UUID, Name: out.Name})
		case out.Skip:
			plan.skipped = append(plan.skipped, sdk.ConflictItem{Type: itemType, ID: item.UUID, Name: item.Name})
		default:
			plan.moves = append(plan.moves, itemMove{id: item.ID, name: out.Name})
			plan.replaced = append(plan.replaced, out.Replace...)
		}
	}
	return plan
}

// RestoreFolder un-trashes folderID and its entire trashed subtree.
//
// Note: if a file or subfolder inside folderID was independently trashed
// before folderID itself was trashed, restoring folderID will also restore
// it — a folder restore brings back everything currently inside it.
func RestoreFolder(folderID, ownerID string) error {
	tx, err := DB.Beginx()
	if err != nil {
		return fmt.Errorf("unable to restore folder (folderID '%s', ownerID '%s'): %w", folderID, ownerID, err)
	}
	defer func() { _ = tx.Rollback() }()

	var rootID int64
	err = tx.Get(&rootID,
		`SELECT id FROM folders WHERE uuid=$1 AND owner_id=$2::BIGINT AND deleted_at IS NOT NULL`,
		folderID, ownerID,
	)
	if err != nil {
		return fmt.Errorf("unable to restore folder (folderID '%s', ownerID '%s'): %w", folderID, ownerID, err)
	}

	ids, err := folderSubtreeIDs(tx, rootID)
	if err != nil {
		return err
	}
	if err := restoreSubtrees(tx, ids); err != nil {
		return err
	}

	return tx.Commit()
}

// deleteFolderFiles hard-deletes the files directly inside folderIDs and
// returns what the caller needs to remove their blobs and fix quota usage.
func deleteFolderFiles(tx *sqlx.Tx, folderIDs []int64) ([]sdk.File, error) {
	rows, err := tx.Query(`DELETE FROM files WHERE parent_id = ANY($1) RETURNING uuid, created_by, file_size`, pq.Array(folderIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var files []sdk.File
	for rows.Next() {
		var f sdk.File
		if err := rows.Scan(&f.UUID, &f.CreatedBy, &f.FileSize); err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, rows.Err()
}

// PurgeFolder permanently deletes a trashed folder and its entire subtree
// (folders and files) from the database. It returns the files that were
// deleted so the caller can remove their blobs from the filesystem and
// reconcile quota usage.
func PurgeFolder(folderID, ownerID string) ([]sdk.File, error) {
	tx, err := DB.Beginx()
	if err != nil {
		return nil, fmt.Errorf("unable to purge folder: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var rootID int64
	err = tx.Get(&rootID,
		`SELECT id FROM folders WHERE uuid=$1 AND owner_id=$2::BIGINT AND deleted_at IS NOT NULL`,
		folderID, ownerID,
	)
	if err != nil {
		return nil, fmt.Errorf("unable to purge folder: %w", err)
	}

	ids, err := folderSubtreeIDs(tx, rootID)
	if err != nil {
		return nil, fmt.Errorf("unable to purge folder: %w", err)
	}

	files, err := deleteFolderFiles(tx, ids)
	if err != nil {
		return nil, fmt.Errorf("unable to purge folder: %w", err)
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

	if parentID == "" || parentID == shared.ROOTFOLDERID {
		folders, err := queryFolders(
			`SELECT id, uuid, name, COALESCE(parent_id, 0), owner_id FROM folders WHERE parent_id IS NULL AND owner_id=$1::BIGINT AND deleted_at IS NULL ORDER BY name `+dir+`, id LIMIT $2 OFFSET $3`,
			userID, limit, offset,
		)
		if err != nil {
			return nil, fmt.Errorf("unable to list child folder (parentID '%s', userID '%s'): %w", parentID, userID, err)
		}
		return folders, nil
	}

	folders, err := queryFolders(`
		SELECT id, uuid, name, COALESCE(parent_id, 0), owner_id FROM folders
		WHERE parent_id = (SELECT id FROM folders WHERE uuid = $1 AND folder_access(id, $2::BIGINT) >= $5)
			  AND deleted_at IS NULL ORDER BY name `+dir+`, id LIMIT $3 OFFSET $4`,
		parentID, userID, limit, offset, AccessViewer,
	)
	if err != nil {
		return nil, fmt.Errorf("unable to list child folder (parentID '%s', userID '%s'): %w", parentID, userID, err)
	}
	return folders, nil
}

// queryFolders runs a query selecting (id, uuid, name, parent_id, owner_id)
// and scans the rows into folders.
func queryFolders(query string, args ...any) ([]sdk.Folder, error) {
	rows, err := DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var folders []sdk.Folder
	for rows.Next() {
		var f sdk.Folder
		if err := rows.Scan(&f.ID, &f.UUID, &f.Name, &f.ParentID, &f.OwnerID); err != nil {
			return nil, err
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
	folders, err := queryFolders(`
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
	return folders, nil
}
