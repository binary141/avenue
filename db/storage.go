package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/binary141/avenue/sdk"

	"github.com/jmoiron/sqlx"
)

// GetStorageSummary breaks down the storage of the files ownerID's drive
// owns (files.created_by is the drive owner, who the file counts against).
// The Quota field is left for the caller to fill in.
//
// The queries run in one repeatable-read transaction so the parts add up even
// while files are uploaded or deleted.
func GetStorageSummary(ctx context.Context, ownerID int64) (sdk.V1StorageResponse, error) {
	out := sdk.V1StorageResponse{}

	tx, err := DB.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return out, fmt.Errorf("unable to begin storage summary (ownerID '%d'): %w", ownerID, err)
	}
	defer func() { _ = tx.Rollback() }() // read-only; nothing to undo

	err = tx.QueryRowContext(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE deleted_at IS NULL),
			COALESCE(SUM(file_size) FILTER (WHERE deleted_at IS NULL), 0),
			COUNT(*) FILTER (WHERE deleted_at IS NOT NULL),
			COALESCE(SUM(file_size) FILTER (WHERE deleted_at IS NOT NULL), 0),
			COUNT(*) FILTER (WHERE deleted_at IS NULL AND parent_id IS NULL),
			COALESCE(SUM(file_size) FILTER (WHERE deleted_at IS NULL AND parent_id IS NULL), 0)
		FROM files
		WHERE created_by = $1
	`, ownerID).Scan(
		&out.Active.FileCount, &out.Active.Bytes,
		&out.Trash.FileCount, &out.Trash.Bytes,
		&out.RootFiles.FileCount, &out.RootFiles.Bytes,
	)
	if err != nil {
		return out, fmt.Errorf("unable to total storage (ownerID '%d'): %w", ownerID, err)
	}

	if out.ByType, err = storageByType(ctx, tx, ownerID); err != nil {
		return out, err
	}
	if out.ByFolder, err = storageByFolder(ctx, tx, ownerID); err != nil {
		return out, err
	}
	if out.LargestFiles, err = largestFiles(ctx, tx, ownerID); err != nil {
		return out, err
	}
	return out, nil
}

func storageByType(ctx context.Context, tx *sqlx.Tx, ownerID int64) ([]sdk.StorageTypeUsage, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT extension, COUNT(*), SUM(file_size)
		FROM files
		WHERE created_by = $1 AND deleted_at IS NULL
		GROUP BY extension
		ORDER BY SUM(file_size) DESC, extension
		LIMIT $2
	`, ownerID, sdk.StorageMaxTypes)
	if err != nil {
		return nil, fmt.Errorf("unable to group storage by type (ownerID '%d'): %w", ownerID, err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	out := make([]sdk.StorageTypeUsage, 0, sdk.StorageMaxTypes)
	for rows.Next() {
		var u sdk.StorageTypeUsage
		if err := rows.Scan(&u.Extension, &u.FileCount, &u.Bytes); err != nil {
			return nil, fmt.Errorf("unable to group storage by type (ownerID '%d'): %w", ownerID, err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// storageByFolder walks each root folder's subtree, tagging every folder in
// it with the root folder's id, then totals the files under each root folder.
// Trashing a folder trashes everything below it, so the walk can stop at
// trashed folders.
func storageByFolder(ctx context.Context, tx *sqlx.Tx, ownerID int64) ([]sdk.StorageFolderUsage, error) {
	rows, err := tx.QueryContext(ctx, `
		WITH RECURSIVE tree AS (
			SELECT id, id AS top_id
			FROM folders
			WHERE parent_id IS NULL AND owner_id = $1 AND deleted_at IS NULL
			UNION ALL
			SELECT f.id, t.top_id
			FROM folders f
			JOIN tree t ON f.parent_id = t.id
			WHERE f.deleted_at IS NULL
		)
		SELECT top.uuid, top.name, COUNT(fi.id), SUM(fi.file_size)
		FROM tree t
		JOIN files fi ON fi.parent_id = t.id AND fi.created_by = $1 AND fi.deleted_at IS NULL
		JOIN folders top ON top.id = t.top_id
		GROUP BY top.id, top.uuid, top.name
		ORDER BY SUM(fi.file_size) DESC, top.id
		LIMIT $2
	`, ownerID, sdk.StorageMaxFolders)
	if err != nil {
		return nil, fmt.Errorf("unable to group storage by folder (ownerID '%d'): %w", ownerID, err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	out := make([]sdk.StorageFolderUsage, 0, sdk.StorageMaxFolders)
	for rows.Next() {
		var u sdk.StorageFolderUsage
		if err := rows.Scan(&u.FolderID, &u.Name, &u.FileCount, &u.Bytes); err != nil {
			return nil, fmt.Errorf("unable to group storage by folder (ownerID '%d'): %w", ownerID, err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func largestFiles(ctx context.Context, tx *sqlx.Tx, ownerID int64) ([]sdk.StorageFile, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT f.id, f.uuid, f.name, f.extension, f.mime_type, f.file_size, COALESCE(f.checksum, ''),
		       f.created_by, f.created_at, COALESCE(p.uuid, ''), COALESCE(p.name, '')
		FROM files f
		LEFT JOIN folders p ON p.id = f.parent_id
		WHERE f.created_by = $1 AND f.deleted_at IS NULL
		ORDER BY f.file_size DESC, f.id
		LIMIT $2
	`, ownerID, sdk.StorageMaxLargestFiles)
	if err != nil {
		return nil, fmt.Errorf("unable to list largest files (ownerID '%d'): %w", ownerID, err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	out := make([]sdk.StorageFile, 0, sdk.StorageMaxLargestFiles)
	for rows.Next() {
		var f sdk.StorageFile
		if err := rows.Scan(&f.ID, &f.UUID, &f.Name, &f.Extension, &f.MimeType, &f.FileSize, &f.Checksum,
			&f.CreatedBy, &f.CreatedAt, &f.Parent, &f.FolderName); err != nil {
			return nil, fmt.Errorf("unable to list largest files (ownerID '%d'): %w", ownerID, err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
