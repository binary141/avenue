package db

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/jmoiron/sqlx"
)

// uniqueName returns name unchanged if taken doesn't hold it, otherwise name
// with the lowest " (N)" suffix that isn't taken — the same scheme desktop
// file managers use for duplicates. name already includes ".extension" (e.g.
// "file.pdf"), so the suffix lands before the extension, not after it. Pass an
// empty extension for folders.
func uniqueName(taken map[string]struct{}, name, extension string) string {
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

// siblingFileNames returns the names of the live files directly inside
// parentID, or in ownerID's root when parentID is NULL. Every user has their
// own root, so only the owner's root files count as siblings there; counting
// other users' would reveal which names they have.
func siblingFileNames(q sqlx.Queryer, parentID sql.NullInt64, ownerID int64) (map[string]struct{}, error) {
	if !parentID.Valid {
		return queryNames(q, `SELECT name FROM files WHERE parent_id IS NULL AND created_by = $1 AND deleted_at IS NULL`, ownerID)
	}
	return queryNames(q, `SELECT name FROM files WHERE parent_id = $1 AND deleted_at IS NULL`, parentID.Int64)
}

// siblingFolderNames is siblingFileNames for folders.
func siblingFolderNames(q sqlx.Queryer, parentID sql.NullInt64, ownerID int64) (map[string]struct{}, error) {
	if !parentID.Valid {
		return queryNames(q, `SELECT name FROM folders WHERE parent_id IS NULL AND owner_id = $1 AND deleted_at IS NULL`, ownerID)
	}
	return queryNames(q, `SELECT name FROM folders WHERE parent_id = $1 AND deleted_at IS NULL`, parentID.Int64)
}

func queryNames(q sqlx.Queryer, query string, args ...any) (map[string]struct{}, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("unable to list sibling names: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	names := make(map[string]struct{})
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("unable to list sibling names: %w", err)
		}
		names[name] = struct{}{}
	}
	return names, rows.Err()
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
