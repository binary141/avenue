package db

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"github.com/jmoiron/sqlx"
)

// siblings maps each name in a folder to the ids of the live items that have
// it. Nothing in the schema enforces unique names, so a name can map to more
// than one id.
type siblings map[string][]int64

// uniqueName returns name unchanged if taken doesn't hold it, otherwise name
// with the lowest " (N)" suffix that isn't taken — the same scheme desktop
// file managers use for duplicates. name already includes ".extension" (e.g.
// "file.pdf"), so the suffix lands before the extension, not after it. Pass an
// empty extension for folders.
func uniqueName[V any](taken map[string]V, name, extension string) string {
	if _, ok := taken[name]; !ok {
		return name
	}

	base := name
	suffix := ""
	if extension != "" {
		base = strings.TrimSuffix(name, "."+extension)
		suffix = "." + extension
	}

	for n := 1; ; n++ {
		candidate := fmt.Sprintf("%s (%d)%s", base, n, suffix)
		if _, ok := taken[candidate]; !ok {
			return candidate
		}
	}
}

// siblingFileNames returns the live files directly inside parentID, or in
// ownerID's root when parentID is NULL. Every user has their own root, so only
// the owner's root files count as siblings there; counting other users' would
// reveal which names they have.
func siblingFileNames(q sqlx.Queryer, parentID sql.NullInt64, ownerID int64) (siblings, error) {
	if !parentID.Valid {
		return querySiblings(q, `SELECT name, id FROM files WHERE parent_id IS NULL AND created_by = $1 AND deleted_at IS NULL ORDER BY id`, ownerID)
	}
	return querySiblings(q, `SELECT name, id FROM files WHERE parent_id = $1 AND deleted_at IS NULL ORDER BY id`, parentID.Int64)
}

// siblingFolderNames is siblingFileNames for folders.
func siblingFolderNames(q sqlx.Queryer, parentID sql.NullInt64, ownerID int64) (siblings, error) {
	if !parentID.Valid {
		return querySiblings(q, `SELECT name, id FROM folders WHERE parent_id IS NULL AND owner_id = $1 AND deleted_at IS NULL ORDER BY id`, ownerID)
	}
	return querySiblings(q, `SELECT name, id FROM folders WHERE parent_id = $1 AND deleted_at IS NULL ORDER BY id`, parentID.Int64)
}

func querySiblings(q sqlx.Queryer, query string, args ...any) (siblings, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("unable to list siblings: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	found := make(siblings)
	for rows.Next() {
		var name string
		var id int64
		if err := rows.Scan(&name, &id); err != nil {
			return nil, fmt.Errorf("unable to list siblings: %w", err)
		}
		found[name] = append(found[name], id)
	}
	return found, rows.Err()
}

// lockSiblings serializes name resolution for one destination until tx ends,
// so two requests adding the same name to a folder at the same time can't both
// see it as free. Nothing in the schema enforces unique sibling names, so this
// lock is what keeps them unique.
func lockSiblings(tx *sqlx.Tx, parentID sql.NullInt64, ownerID int64) error {
	key := fmt.Sprintf("avenue:siblings:%d:%d", parentID.Int64, ownerID)
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext($1))`, key); err != nil {
		return fmt.Errorf("unable to lock sibling names (parentID '%d', ownerID '%d'): %w", parentID.Int64, ownerID, err)
	}
	return nil
}

// resolveDestination finds the folder parent (a UUID, or "" for userID's root)
// that items are being put into, requiring that userID can edit it. It returns
// the folder's id (NULL for the root) and the owner of the tree it's in: the
// folder's owner, or userID for their root. Returns sql.ErrNoRows if the folder
// doesn't exist or userID can't edit it.
func resolveDestination(q sqlx.Queryer, parent, userID string) (sql.NullInt64, int64, error) {
	if parent == "" {
		owner, err := strconv.ParseInt(userID, 10, 64)
		if err != nil {
			return sql.NullInt64{}, 0, fmt.Errorf("unable to resolve destination (userID '%s'): %w", userID, err)
		}
		return sql.NullInt64{}, owner, nil
	}

	var id, owner int64
	err := q.QueryRowx(`SELECT id, owner_id FROM folders WHERE uuid=$1 AND deleted_at IS NULL AND folder_access(id, $2::BIGINT) >= $3`,
		parent, userID, AccessEditor).Scan(&id, &owner)
	if err != nil {
		return sql.NullInt64{}, 0, fmt.Errorf("unable to resolve destination (parent '%s', userID '%s'): %w", parent, userID, err)
	}
	return sql.NullInt64{Int64: id, Valid: true}, owner, nil
}

// parentIDOf returns the id of the folder with the given UUID, or NULL for ""
// (the root).
func parentIDOf(q sqlx.Queryer, parentUUID string) (sql.NullInt64, error) {
	if parentUUID == "" {
		return sql.NullInt64{}, nil
	}

	var id int64
	if err := q.QueryRowx(`SELECT id FROM folders WHERE uuid = $1 AND deleted_at IS NULL`, parentUUID).Scan(&id); err != nil {
		return sql.NullInt64{}, fmt.Errorf("unable to get folder id (parent '%s'): %w", parentUUID, err)
	}
	return sql.NullInt64{Int64: id, Valid: true}, nil
}
