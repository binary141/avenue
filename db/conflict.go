package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/binary141/avenue/sdk"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

// NameConflictError is returned when sdk.ConflictFail is the strategy and
// items clash with existing ones. Conflicts lists the clashing items; nothing
// was changed.
type NameConflictError struct {
	Conflicts []sdk.ConflictItem
}

func (e *NameConflictError) Error() string {
	return fmt.Sprintf("%d item(s) clash with names already in the destination", len(e.Conflicts))
}

// ErrReplaceForbidden is returned when a replace would trash an existing item
// that the caller isn't allowed to delete.
var ErrReplaceForbidden = errors.New("cannot replace an item you aren't allowed to delete")

// claimedID stands in, in a siblings map, for a name taken by an item placed
// earlier in the same operation. That item has no row to point at yet, or it
// is being moved and so can't be trashed to make room.
const claimedID int64 = 0

// nameOutcome says how an incoming item's name was settled by resolveName.
type nameOutcome struct {
	// Name is the name the item ends up with. For a skipped or conflicting
	// item it is the name that clashed.
	Name     string
	Skip     bool
	Conflict bool
	// Replace holds the existing items to trash so the item can take Name.
	Replace []int64
}

// resolveName settles the name of an item about to land among siblings,
// following strategy (the zero value means sdk.ConflictKeepBoth), and records
// the name it ends up with in taken so that later items in the same operation
// see it. A name taken only by earlier items of the same operation is always
// kept apart with a suffix: there is nothing to replace, and the operation
// asked for each of those items.
func resolveName(taken siblings, name, extension string, strategy sdk.ConflictStrategy) nameOutcome {
	var existing []int64
	for _, id := range taken[name] {
		if id != claimedID {
			existing = append(existing, id)
		}
	}
	isFree := len(taken[name]) == 0

	switch {
	case isFree:
		taken[name] = []int64{claimedID}
		return nameOutcome{Name: name}
	case strategy == sdk.ConflictFail:
		return nameOutcome{Name: name, Conflict: true}
	case strategy == sdk.ConflictSkip:
		return nameOutcome{Name: name, Skip: true}
	case strategy == sdk.ConflictReplace && len(existing) > 0:
		taken[name] = []int64{claimedID}
		return nameOutcome{Name: name, Replace: existing}
	}

	unique := uniqueName(taken, name, extension)
	taken[unique] = []int64{claimedID}
	return nameOutcome{Name: unique}
}

// trashFilesTx moves the files to the trash and revokes their share links, for
// a replace. It returns ErrReplaceForbidden if userID may not trash all of them.
func trashFilesTx(tx *sqlx.Tx, ids []int64, userID string) error {
	if len(ids) == 0 {
		return nil
	}

	var trashed []int64
	if err := tx.Select(&trashed, `
		UPDATE files SET deleted_at = now() WHERE id = ANY($1) AND deleted_at IS NULL
		  AND file_can_restructure(id, $2::BIGINT)
		RETURNING id
	`, pq.Array(ids), userID); err != nil {
		return fmt.Errorf("unable to trash replaced files (userID '%s'): %w", userID, err)
	}
	if len(trashed) != len(ids) {
		return ErrReplaceForbidden
	}

	if _, err := tx.Exec(`DELETE FROM share_links WHERE file_id = ANY($1)`, pq.Array(trashed)); err != nil {
		return fmt.Errorf("unable to revoke share links of replaced files (userID '%s'): %w", userID, err)
	}
	return nil
}

// trashFoldersTx moves the folders, and everything inside them, to the trash,
// for a replace. It returns ErrReplaceForbidden if userID may not trash all of
// them.
func trashFoldersTx(tx *sqlx.Tx, ids []int64, userID string) error {
	if len(ids) == 0 {
		return nil
	}

	var allowed []int64
	if err := tx.Select(&allowed, `
		SELECT id FROM folders WHERE id = ANY($1) AND deleted_at IS NULL
		  AND folder_can_restructure(id, $2::BIGINT)
	`, pq.Array(ids), userID); err != nil {
		return fmt.Errorf("unable to check replaced folders (userID '%s'): %w", userID, err)
	}
	if len(allowed) != len(ids) {
		return ErrReplaceForbidden
	}

	var subtree []int64
	for _, id := range ids {
		sub, err := folderSubtreeIDs(tx, id)
		if err != nil {
			return err
		}
		subtree = append(subtree, sub...)
	}
	return trashSubtrees(tx, subtree)
}

// CheckFileNameFree returns a *NameConflictError if a live file named name is
// already directly inside parent (a folder UUID, or "" for ownerID's root). It
// lets an upload that must not clash fail before any data is sent.
func CheckFileNameFree(parent string, ownerID int64, name string) error {
	parentID, err := parentIDOf(DB, parent)
	if err != nil {
		return err
	}
	taken, err := siblingFileNames(DB, parentID, ownerID)
	if err != nil {
		return err
	}
	if len(taken[name]) > 0 {
		return &NameConflictError{Conflicts: []sdk.ConflictItem{{Type: sdk.FolderItemTypeFile, Name: name}}}
	}
	return nil
}

// settleUploadName makes the name of file, an upload about to be created, free
// in its folder: under sdk.ConflictReplace the live files with that name are
// trashed (as userID, who must be allowed to delete them), and under
// sdk.ConflictFail a *NameConflictError is returned if there are any.
func settleUploadName(tx *sqlx.Tx, file *sdk.File, userID int64, conflict sdk.ConflictStrategy) error {
	parentID, err := parentIDOf(tx, file.Parent)
	if err != nil {
		return err
	}
	if err := lockSiblings(tx, parentID, file.CreatedBy); err != nil {
		return err
	}
	taken, err := siblingFileNames(tx, parentID, file.CreatedBy)
	if err != nil {
		return err
	}

	existing := taken[file.Name]
	if len(existing) == 0 {
		return nil
	}
	if conflict == sdk.ConflictFail {
		return &NameConflictError{Conflicts: []sdk.ConflictItem{{Type: sdk.FolderItemTypeFile, Name: file.Name}}}
	}
	return trashFilesTx(tx, existing, strconv.FormatInt(userID, 10))
}

// ReplaceFileName gives the file the name it was uploaded as, trashing any
// other live file in its folder that has that name. An upload that should
// replace an existing file is first created under a unique name, so a failed
// upload leaves the existing file alone; this is the last step once it has
// succeeded. ownerID owns the file and its folder's tree.
func ReplaceFileName(fileID string, ownerID int64, name string) error {
	tx, err := DB.Beginx()
	if err != nil {
		return fmt.Errorf("unable to replace file name (fileID '%s'): %w", fileID, err)
	}
	defer func() { _ = tx.Rollback() }()

	var id int64
	var parentID sql.NullInt64
	if err := tx.QueryRow(
		`SELECT id, parent_id FROM files WHERE uuid=$1 AND created_by=$2 AND deleted_at IS NULL`, fileID, ownerID,
	).Scan(&id, &parentID); err != nil {
		return fmt.Errorf("unable to replace file name (fileID '%s'): %w", fileID, err)
	}

	if err := lockSiblings(tx, parentID, ownerID); err != nil {
		return err
	}

	taken, err := siblingFileNames(tx, parentID, ownerID)
	if err != nil {
		return err
	}
	var replaced []int64
	for _, existing := range taken[name] {
		if existing != id {
			replaced = append(replaced, existing)
		}
	}
	if err := trashFilesTx(tx, replaced, strconv.FormatInt(ownerID, 10)); err != nil {
		return err
	}

	if _, err := tx.Exec(`UPDATE files SET name=$2 WHERE id=$1`, id, name); err != nil {
		return fmt.Errorf("unable to replace file name (fileID '%s'): %w", fileID, err)
	}
	return tx.Commit()
}
