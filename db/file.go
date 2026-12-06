package db

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"avenue/backend/sdk"
	"avenue/backend/shared"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// FileBlobRef is the minimal info needed to locate and reshard a file's blob
// on disk. Used by blob-storage maintenance tasks (see cmd/reshard-blobs)
// rather than normal request handling.
type FileBlobRef struct {
	UUID      string
	CreatedBy int64
	FileSize  int64
	Checksum  string
}

// nextAvailableFileName returns name unchanged if no non-deleted sibling in
// parentID has the same (name, extension), otherwise appends " (N)" using the
// lowest N not already taken by a sibling — the same scheme desktop file
// managers use for duplicate uploads.
func nextAvailableFileName(q sqlx.Queryer, parentID, name, extension string) (string, error) {
	query := `
		SELECT name FROM files
		WHERE parent_id = (SELECT id FROM folders WHERE uuid = $2) AND extension=$1 AND deleted_at IS NULL
	`
	args := []any{extension, parentID}
	if parentID == "" {
		query = `
		SELECT name FROM files WHERE parent_id IS NULL AND extension=$1 AND deleted_at IS NULL
	`
		args = []any{extension}
	}
	rows, err := q.Query(query, args...)
	if err != nil {
		return "", fmt.Errorf("unable to find next available file name: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	existing := make(map[string]struct{})
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return "", fmt.Errorf("unable to find next available file name: %w", err)
		}
		existing[n] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("unable to find next available file name: %w", err)
	}

	if _, ok := existing[name]; !ok {
		return name, nil
	}

	// name already includes ".extension" (e.g. "file.pdf"), so the " (N)"
	// suffix needs to land before that, not after.
	base := name
	suffix := ""
	if extension != "" {
		base = strings.TrimSuffix(name, "."+extension)
		suffix = "." + extension
	}

	for n := 1; ; n++ {
		candidate := fmt.Sprintf("%s (%d)%s", base, n, suffix)
		if _, ok := existing[candidate]; !ok {
			return candidate, nil
		}
	}
}

// CreateFile inserts file (de-duplicating its name against its siblings) and
// adds its size to the creator's usage, in one transaction. A non-empty
// file.Checksum is stored with the row.
func CreateFile(file *sdk.File) (string, error) {
	tx, err := DB.Beginx()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	if err := createFileTx(tx, file); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return file.UUID, nil
}

func createFileTx(tx *sqlx.Tx, file *sdk.File) error {
	if file.UUID == "" {
		file.UUID = uuid.NewString()
	}

	name, err := nextAvailableFileName(tx, file.Parent, file.Name, file.Extension)
	if err != nil {
		return fmt.Errorf("unable to create file: %w", err)
	}
	file.Name = name

	err = tx.QueryRow(`
		INSERT INTO files (uuid, name, extension, mime_type, file_size, parent_id, created_by, created_at, checksum)
		VALUES ($1, $2, $3, $4, $5,
			CASE WHEN $6 = '' THEN NULL
			     ELSE (SELECT id FROM folders WHERE uuid = $6)
			END,
			$7, now(), NULLIF($8, ''))
		RETURNING id
	`, file.UUID, file.Name, file.Extension, file.MimeType, file.FileSize, file.Parent, file.CreatedBy, file.Checksum).Scan(&file.ID)
	if err != nil {
		return fmt.Errorf("unable to create file: %w", err)
	}

	_, err = tx.Exec(
		`UPDATE users SET space_used = GREATEST(0, space_used + $2), updated_at=now() WHERE id=$1 AND deleted_at IS NULL`,
		file.CreatedBy, file.FileSize,
	)
	if err != nil {
		return fmt.Errorf("unable to update usage for created file: %w", err)
	}
	return nil
}

func GetFileByID(id, creatorID string) (*sdk.File, error) {
	var f sdk.File
	var checksum sql.NullString
	err := DB.QueryRow(`
		SELECT id, uuid, name, extension, mime_type, file_size, checksum, created_by, created_at
		FROM files WHERE uuid=$1 AND created_by=$2::BIGINT AND deleted_at IS NULL
	`, id, creatorID).Scan(&f.ID, &f.UUID, &f.Name, &f.Extension, &f.MimeType, &f.FileSize, &checksum, &f.CreatedBy, &f.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("unable to get file by id: %w", err)
	}
	f.Checksum = checksum.String
	return &f, nil
}

// GetFileByIDForUser returns a file if the user can see it: they created it,
// own the folder it lives in, or it (or a folder above it) has been shared
// with them. Callers that go on to change the file must enforce a higher
// access level themselves — UpdateFile and the Trash/Purge functions do.
//
// The parent folder's UUID is included (via a join) so callers that fetch a
// file and pass it straight to UpdateFile don't accidentally null out
// parent_id — UpdateFile treats an empty Parent as "move to root".
func GetFileByIDForUser(id, userID string) (*sdk.File, error) {
	var f sdk.File
	var parent, checksum sql.NullString
	err := DB.QueryRow(`
		SELECT f.id, f.uuid, f.name, f.extension, f.mime_type, f.file_size, f.checksum, f.created_by, f.created_at, p.uuid
		FROM files f
		LEFT JOIN folders p ON p.id = f.parent_id
		WHERE f.uuid=$1 AND f.deleted_at IS NULL
		  AND file_access(f.id, $2::BIGINT) >= $3
	`, id, userID, AccessViewer).Scan(&f.ID, &f.UUID, &f.Name, &f.Extension, &f.MimeType, &f.FileSize, &checksum, &f.CreatedBy, &f.CreatedAt, &parent)
	if err != nil {
		return nil, fmt.Errorf("unable to get file by id for user: %w", err)
	}
	f.Parent = parent.String
	f.Checksum = checksum.String
	return &f, nil
}

func GetFileByIDPublic(id string) (*sdk.File, error) {
	var f sdk.File
	var checksum sql.NullString
	err := DB.QueryRow(`
		SELECT id, uuid, name, extension, mime_type, file_size, checksum, created_by, created_at
		FROM files WHERE uuid=$1 AND deleted_at IS NULL
	`, id).Scan(&f.ID, &f.UUID, &f.Name, &f.Extension, &f.MimeType, &f.FileSize, &checksum, &f.CreatedBy, &f.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("unable to get file by id public: %w", err)
	}
	f.Checksum = checksum.String
	return &f, nil
}

func ListFiles(creatorID string) ([]sdk.File, error) {
	rows, err := DB.Query(`
		SELECT id, uuid, name, extension, mime_type, file_size, checksum, created_by, created_at
		FROM files WHERE created_by=$1::BIGINT AND deleted_at IS NULL
		ORDER BY name, id
	`, creatorID)
	if err != nil {
		return nil, fmt.Errorf("unable to list files: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var files []sdk.File
	for rows.Next() {
		var f sdk.File
		var checksum sql.NullString
		if err := rows.Scan(&f.ID, &f.UUID, &f.Name, &f.Extension, &f.MimeType, &f.FileSize, &checksum, &f.CreatedBy, &f.CreatedAt); err != nil {
			return nil, fmt.Errorf("unable to list files: %w", err)
		}
		f.Checksum = checksum.String
		files = append(files, f)
	}
	return files, rows.Err()
}

// DeleteFile hard-deletes a file record. This is only meant for rolling back
// a file record created during an upload that failed partway through — user
// facing deletes go through TrashFile/TrashFileForUser instead.
func DeleteFile(id, creatorID string) error {
	_, err := DB.Exec(`DELETE FROM files WHERE uuid=$1 AND created_by=$2::BIGINT`, id, creatorID)
	if err != nil {
		return fmt.Errorf("unable to delete file (id '%s', creatorID '%s'): %w", id, creatorID, err)
	}
	return nil
}

// TrashFileForUser soft-deletes a file if the user owns it or has edit access
// to the folder it lives in (see file_can_restructure), and revokes any share
// links pointing at it. A trashed file lands in its owner's trash.
func TrashFileForUser(id, userID string) error {
	tx, err := DB.Beginx()
	if err != nil {
		return fmt.Errorf("unable to trash file for user (id '%s', userID '%s'): %w", id, userID, err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(`
		UPDATE files SET deleted_at = now() WHERE uuid=$1 AND deleted_at IS NULL
		  AND file_can_restructure(id, $2::BIGINT)
	`, id, userID)
	if err != nil {
		return fmt.Errorf("unable to trash file for user (id '%s', userID '%s'): %w", id, userID, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("unable to trash file for user (id '%s', userID '%s'): %w", id, userID, err)
	} else if n == 0 {
		return sql.ErrNoRows
	}

	if _, err := tx.Exec(`DELETE FROM share_links WHERE file_id = (SELECT id FROM files WHERE uuid=$1)`, id); err != nil {
		return fmt.Errorf("unable to trash file for user (id '%s', userID '%s'): %w", id, userID, err)
	}

	return tx.Commit()
}

// RestoreFileForUser un-trashes a file if the user owns it.
func RestoreFileForUser(id, userID string) error {
	res, err := DB.Exec(`
		UPDATE files SET deleted_at = NULL WHERE uuid=$1 AND deleted_at IS NOT NULL
		  AND file_access(id, $2::BIGINT) = $3
	`, id, userID, AccessOwner)
	if err != nil {
		return fmt.Errorf("unable to restore file for user (id '%s', userID '%s'): %w", id, userID, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("unable to restore file for user (id '%s', userID '%s'): %w", id, userID, err)
	} else if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// PurgeFileForUser permanently deletes a trashed file if the user owns it,
// and returns the deleted row so the caller can remove its blob from the
// filesystem and reconcile quota usage.
func PurgeFileForUser(id, userID string) (*sdk.File, error) {
	var f sdk.File
	err := DB.QueryRow(`
		DELETE FROM files WHERE uuid=$1 AND deleted_at IS NOT NULL
		  AND file_access(id, $2::BIGINT) = $3
		RETURNING uuid, created_by, file_size
	`, id, userID, AccessOwner).Scan(&f.UUID, &f.CreatedBy, &f.FileSize)
	if err != nil {
		return nil, fmt.Errorf("unable to purge file for user: %w", err)
	}
	return &f, nil
}

// ListTrashedFiles returns the files the user explicitly trashed — i.e.
// trashed files whose parent folder is not itself trashed. Files that are
// only in the trash because their parent folder was trashed are omitted;
// they come back into view when that folder is restored.
func ListTrashedFiles(userID string) ([]sdk.File, error) {
	rows, err := DB.Query(`
		SELECT f.id, f.uuid, f.name, f.extension, f.mime_type, f.file_size, f.checksum, f.created_by, f.created_at, f.deleted_at
		FROM files f
		LEFT JOIN folders p ON p.id = f.parent_id
		WHERE f.created_by = $1::BIGINT AND f.deleted_at IS NOT NULL
		  AND p.deleted_at IS NULL -- also true when the LEFT JOIN found no parent row
		ORDER BY f.deleted_at DESC, f.id DESC
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("unable to list trashed files: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var files []sdk.File
	for rows.Next() {
		var f sdk.File
		var checksum sql.NullString
		if err := rows.Scan(&f.ID, &f.UUID, &f.Name, &f.Extension, &f.MimeType, &f.FileSize, &checksum, &f.CreatedBy, &f.CreatedAt, &f.DeletedAt); err != nil {
			return nil, fmt.Errorf("unable to list trashed files: %w", err)
		}
		f.Checksum = checksum.String
		files = append(files, f)
	}
	return files, rows.Err()
}

// CountTrashedFiles returns the total number of trashed files for userID,
// for computing pagination totals alongside db.ListTrashedItems.
func CountTrashedFiles(userID string) (int, error) {
	var count int
	err := DB.QueryRow(`
		SELECT COUNT(*)
		FROM files f
		LEFT JOIN folders p ON p.id = f.parent_id
		WHERE f.created_by = $1::BIGINT AND f.deleted_at IS NOT NULL
		  AND p.deleted_at IS NULL -- also true when the LEFT JOIN found no parent row
	`, userID).Scan(&count)
	if err != nil {
		return count, fmt.Errorf("unable to count trashed files: %w", err)
	}
	return count, nil
}

// ListExpiredTrashedFiles returns files that have been sitting in the trash
// longer than cutoff and are eligible for a system-wide sweep — i.e. trashed
// files whose parent folder is not itself trashed. Files only in the trash
// because their parent folder was trashed get purged when that folder is
// swept instead (see ListExpiredTrashedFolders).
func ListExpiredTrashedFiles(cutoff time.Time) ([]sdk.File, error) {
	rows, err := DB.Query(`
		SELECT f.uuid, f.created_by, f.file_size
		FROM files f
		LEFT JOIN folders p ON p.id = f.parent_id
		WHERE f.deleted_at IS NOT NULL AND f.deleted_at < $1
		  AND p.deleted_at IS NULL -- also true when the LEFT JOIN found no parent row
		ORDER BY f.id
	`, cutoff)
	if err != nil {
		return nil, fmt.Errorf("unable to list expired trashed files: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var files []sdk.File
	for rows.Next() {
		var f sdk.File
		if err := rows.Scan(&f.UUID, &f.CreatedBy, &f.FileSize); err != nil {
			return nil, fmt.Errorf("unable to list expired trashed files: %w", err)
		}
		files = append(files, f)
	}
	return files, rows.Err()
}

// ListChildFilePublic lists all files in a folder regardless of who created them.
// Used by public shared folder endpoints.
func ListChildFilePublic(parentID string) ([]sdk.File, error) {
	rows, err := DB.Query(`
		SELECT id, uuid, name, extension, mime_type, file_size, checksum, created_by, created_at
		FROM files
		WHERE parent_id = (SELECT id FROM folders WHERE uuid = $1 AND deleted_at IS NULL) AND deleted_at IS NULL
		ORDER BY name, id
	`, parentID)
	if err != nil {
		return nil, fmt.Errorf("unable to list child file public: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var files []sdk.File
	for rows.Next() {
		var f sdk.File
		var checksum sql.NullString
		if err := rows.Scan(&f.ID, &f.UUID, &f.Name, &f.Extension, &f.MimeType, &f.FileSize, &checksum, &f.CreatedBy, &f.CreatedAt); err != nil {
			return nil, fmt.Errorf("unable to list child file public: %w", err)
		}
		f.Checksum = checksum.String
		files = append(files, f)
	}
	return files, rows.Err()
}

// CountChildFiles returns the total number of (non-deleted) files in
// parentID that userID can see, for computing pagination totals alongside
// db.ListFolderItems.
func CountChildFiles(parentID, userID string) (int, error) {
	var count int

	if parentID == "" || parentID == shared.ROOTFOLDERID {
		err := DB.QueryRow(`
			SELECT COUNT(*) FROM files WHERE parent_id IS NULL AND created_by=$1::BIGINT AND deleted_at IS NULL
		`, userID).Scan(&count)
		if err != nil {
			return count, fmt.Errorf("unable to count child files: %w", err)
		}
		return count, nil
	}

	err := DB.QueryRow(`
		SELECT COUNT(*) FROM files
		WHERE parent_id = (SELECT id FROM folders WHERE uuid = $1 AND folder_access(id, $2::BIGINT) >= $3)
		  AND deleted_at IS NULL
	`, parentID, userID, AccessViewer).Scan(&count)
	if err != nil {
		return count, fmt.Errorf("unable to count child files: %w", err)
	}
	return count, nil
}

// escapeLikePattern escapes LIKE wildcard characters so user input is
// matched literally except for the trailing '%' SearchChildFiles appends.
func escapeLikePattern(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(s)
}

// SearchChildFiles returns files directly inside parentID (or the root, if
// parentID is "") that userID can see and whose name starts with namePrefix.
func SearchChildFiles(parentID, userID, namePrefix string) ([]sdk.File, error) {
	pattern := escapeLikePattern(namePrefix) + "%"

	query := `
		SELECT id, uuid, name, extension, mime_type, file_size, checksum, created_by, created_at
		FROM files
		WHERE parent_id = (SELECT id FROM folders WHERE uuid = $1 AND folder_access(id, $3::BIGINT) >= $4)
		  AND name LIKE $2 ESCAPE '\' AND deleted_at IS NULL
		ORDER BY name, id
	`
	args := []any{parentID, pattern, userID, AccessViewer}
	if parentID == "" {
		query = `
		SELECT id, uuid, name, extension, mime_type, file_size, checksum, created_by, created_at
		FROM files
		WHERE parent_id IS NULL AND created_by=$1::BIGINT AND name LIKE $2 ESCAPE '\' AND deleted_at IS NULL
		ORDER BY name, id
	`
		args = []any{userID, pattern}
	}
	rows, err := DB.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("unable to search child files: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var files []sdk.File
	for rows.Next() {
		var f sdk.File
		var checksum sql.NullString
		if err := rows.Scan(&f.ID, &f.UUID, &f.Name, &f.Extension, &f.MimeType, &f.FileSize, &checksum, &f.CreatedBy, &f.CreatedAt); err != nil {
			return nil, fmt.Errorf("unable to search child files: %w", err)
		}
		f.Checksum = checksum.String
		files = append(files, f)
	}
	return files, rows.Err()
}

// UpdateFile updates a file's metadata if userID has edit access to it (owns
// it, or has an editor grant on it or a folder above it). It does not check
// access to a new parent, so callers that move a file must do that
// themselves — see BulkMove.
func UpdateFile(f sdk.File, userID string) error {
	res, err := DB.Exec(`
		UPDATE files SET name=$2, extension=$3, mime_type=$4, file_size=$5, checksum=$7,
			parent_id = CASE WHEN $6 = '' THEN NULL
			                 ELSE (SELECT id FROM folders WHERE uuid = $6)
			            END
		WHERE uuid=$1
		  AND file_access(id, $8::BIGINT) >= $9
	`, f.UUID, f.Name, f.Extension, f.MimeType, f.FileSize, f.Parent, sql.NullString{String: f.Checksum, Valid: f.Checksum != ""}, userID, AccessEditor)
	if err != nil {
		return fmt.Errorf("unable to update file (userID '%s'): %w", userID, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("unable to update file (userID '%s'): %w", userID, err)
	} else if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListAllFileBlobRefs returns every file row, including trashed ones whose
// blob hasn't been purged yet, for blob-storage maintenance tasks.
func ListAllFileBlobRefs() ([]FileBlobRef, error) {
	rows, err := DB.Query(`SELECT uuid, created_by, file_size, checksum FROM files`)
	if err != nil {
		return nil, fmt.Errorf("unable to list all file blob refs: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	var refs []FileBlobRef
	for rows.Next() {
		var ref FileBlobRef
		var checksum sql.NullString
		if err := rows.Scan(&ref.UUID, &ref.CreatedBy, &ref.FileSize, &checksum); err != nil {
			return nil, fmt.Errorf("unable to list all file blob refs: %w", err)
		}
		ref.Checksum = checksum.String
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}

// SetFileChecksum backfills the checksum for a single file by uuid. Used by
// blob-storage maintenance tasks.
func SetFileChecksum(uuid, checksum string) error {
	_, err := DB.Exec(`UPDATE files SET checksum=$2 WHERE uuid=$1`, uuid, checksum)
	if err != nil {
		return fmt.Errorf("unable to set file checksum (uuid '%s', checksum '%s'): %w", uuid, checksum, err)
	}
	return nil
}
