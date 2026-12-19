package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// ErrCopyIntoSelf is returned by LoadCopyPlan when a folder would be copied
// into itself or one of its own descendants.
var ErrCopyIntoSelf = errors.New("cannot copy a folder into itself or one of its own subfolders")

// NoParent is the Folder and Parent index of a CopyFolder or CopyFile that
// goes straight into the copy's destination instead of into another copy.
const NoParent = -1

// CopyFolder is a folder a copy will create.
type CopyFolder struct {
	SrcUUID string
	NewUUID string
	Name    string
	// Parent is the index in CopyPlan.Folders of the copy this one goes
	// inside, or NoParent for a top-level copy.
	Parent int
}

// CopyFile is a file a copy will create. NewUUID names the blob the copy's
// data must be written to before ApplyCopyPlan runs.
type CopyFile struct {
	SrcUUID   string
	NewUUID   string
	Name      string
	Extension string
	MimeType  string
	Checksum  string
	FileSize  int64
	// Folder is the index in CopyPlan.Folders of the copied folder this file
	// goes inside, or NoParent for a top-level copy.
	Folder int
}

// CopyPlan is everything a copy will create, worked out before any data is
// copied. Folders are ordered parents-first. The top-level items come first in
// Folders and Files, in the order they were requested.
type CopyPlan struct {
	Folders   []CopyFolder
	Files     []CopyFile
	TotalSize int64
}

type copyFolderRow struct {
	ID       int64  `db:"id"`
	UUID     string `db:"uuid"`
	Name     string `db:"name"`
	ParentID int64  `db:"parent_id"`
	RootID   int64  `db:"root_id"`
	Depth    int    `db:"depth"`
}

type copyFileRow struct {
	UUID      string `db:"uuid"`
	Name      string `db:"name"`
	Extension string `db:"extension"`
	MimeType  string `db:"mime_type"`
	FileSize  int64  `db:"file_size"`
	Checksum  string `db:"checksum"`
	ParentID  int64  `db:"parent_id"`
}

// copyKey identifies one folder within one requested tree. The same folder is
// copied twice, as two separate trees, if the request names both it and one of
// its ancestors.
type copyKey struct {
	root   int64
	folder int64
}

// LoadCopyPlan works out what copying the given files and folders (and
// everything inside the folders) into parent would create, for userID. userID
// needs at least view access to everything named. It returns sql.ErrNoRows if
// any of it doesn't exist or isn't visible to them, and ErrCopyIntoSelf if
// parent is one of the folders being copied or inside one.
//
// It only reads. Nothing is created until ApplyCopyPlan.
func LoadCopyPlan(fileIDs, folderIDs []string, parent, userID string) (*CopyPlan, error) {
	fileIDs = uniqueStrings(fileIDs)
	folderIDs = uniqueStrings(folderIDs)

	folderRows, err := loadCopyFolderRows(folderIDs, userID)
	if err != nil {
		return nil, err
	}

	roots := make(map[string]copyFolderRow, len(folderIDs))
	for _, r := range folderRows {
		if r.Depth == 0 {
			roots[r.UUID] = r
		}
		if parent != "" && r.UUID == parent {
			return nil, ErrCopyIntoSelf
		}
	}
	if len(roots) != len(folderIDs) {
		return nil, fmt.Errorf("unable to load copy plan (userID '%s'): %w", userID, sql.ErrNoRows)
	}

	topFiles, err := loadTopLevelCopyFiles(fileIDs, userID)
	if err != nil {
		return nil, err
	}
	if len(topFiles) != len(fileIDs) {
		return nil, fmt.Errorf("unable to load copy plan (userID '%s'): %w", userID, sql.ErrNoRows)
	}

	plan := &CopyPlan{}

	// Requested roots first, in request order, then everything nested in them.
	// The rows come back shallowest-first, so a folder's parent always has an
	// earlier index than it does.
	ordered := make([]copyFolderRow, 0, len(folderRows))
	for _, id := range folderIDs {
		ordered = append(ordered, roots[id])
	}
	for _, r := range folderRows {
		if r.Depth > 0 {
			ordered = append(ordered, r)
		}
	}

	index := make(map[copyKey]int, len(ordered))
	srcFolderIDs := make([]int64, 0, len(ordered))
	for i, r := range ordered {
		parentIdx := NoParent
		if r.Depth > 0 {
			parentIdx = index[copyKey{root: r.RootID, folder: r.ParentID}]
		}
		index[copyKey{root: r.RootID, folder: r.ID}] = i
		srcFolderIDs = append(srcFolderIDs, r.ID)
		plan.Folders = append(plan.Folders, CopyFolder{
			SrcUUID: r.UUID,
			NewUUID: uuid.NewString(),
			Name:    r.Name,
			Parent:  parentIdx,
		})
	}

	for _, id := range fileIDs {
		plan.addFile(topFiles[id], NoParent)
	}

	nested, err := loadCopyFilesInFolders(srcFolderIDs)
	if err != nil {
		return nil, err
	}
	for i, r := range ordered {
		for _, f := range nested[r.ID] {
			plan.addFile(f, i)
		}
	}

	return plan, nil
}

func (p *CopyPlan) addFile(f copyFileRow, folderIdx int) {
	p.TotalSize += f.FileSize
	p.Files = append(p.Files, CopyFile{
		SrcUUID:   f.UUID,
		NewUUID:   uuid.NewString(),
		Name:      f.Name,
		Extension: f.Extension,
		MimeType:  f.MimeType,
		Checksum:  f.Checksum,
		FileSize:  f.FileSize,
		Folder:    folderIdx,
	})
}

// loadCopyFolderRows returns the requested folders (depth 0) that userID can
// view, followed by every live folder nested under them, shallowest first.
func loadCopyFolderRows(folderIDs []string, userID string) ([]copyFolderRow, error) {
	var rows []copyFolderRow
	err := DB.Select(&rows, `
		WITH RECURSIVE subtree AS (
			SELECT id, uuid, name, 0::BIGINT AS parent_id, id AS root_id, 0 AS depth
			FROM folders
			WHERE uuid = ANY($1::text[]) AND deleted_at IS NULL AND folder_access(id, $2::BIGINT) >= $3
			UNION ALL
			SELECT f.id, f.uuid, f.name, f.parent_id, s.root_id, s.depth + 1
			FROM folders f
			INNER JOIN subtree s ON f.parent_id = s.id
			WHERE f.deleted_at IS NULL
		)
		SELECT id, uuid, name, parent_id, root_id, depth FROM subtree ORDER BY depth, id
	`, pq.Array(folderIDs), userID, AccessViewer)
	if err != nil {
		return nil, fmt.Errorf("unable to load folders to copy (userID '%s'): %w", userID, err)
	}
	return rows, nil
}

// loadTopLevelCopyFiles returns the requested files that userID can view,
// keyed by uuid.
func loadTopLevelCopyFiles(fileIDs []string, userID string) (map[string]copyFileRow, error) {
	var rows []copyFileRow
	err := DB.Select(&rows, `
		SELECT uuid, name, extension, mime_type, file_size, COALESCE(checksum, '') AS checksum, 0::BIGINT AS parent_id
		FROM files
		WHERE uuid = ANY($1::text[]) AND deleted_at IS NULL AND file_access(id, $2::BIGINT) >= $3
	`, pq.Array(fileIDs), userID, AccessViewer)
	if err != nil {
		return nil, fmt.Errorf("unable to load files to copy (userID '%s'): %w", userID, err)
	}

	files := make(map[string]copyFileRow, len(rows))
	for _, r := range rows {
		files[r.UUID] = r
	}
	return files, nil
}

// loadCopyFilesInFolders returns the live files directly inside each of the
// given folders, keyed by the folder's id. The caller has already checked that
// the folders are visible to the requester.
func loadCopyFilesInFolders(folderIDs []int64) (map[int64][]copyFileRow, error) {
	var rows []copyFileRow
	err := DB.Select(&rows, `
		SELECT uuid, name, extension, mime_type, file_size, COALESCE(checksum, '') AS checksum, parent_id
		FROM files
		WHERE parent_id = ANY($1::BIGINT[]) AND deleted_at IS NULL
		ORDER BY id
	`, pq.Array(folderIDs))
	if err != nil {
		return nil, fmt.Errorf("unable to load files in folders to copy: %w", err)
	}

	files := make(map[int64][]copyFileRow)
	for _, r := range rows {
		files[r.ParentID] = append(files[r.ParentID], r)
	}
	return files, nil
}

// ApplyCopyPlan creates everything in plan inside parent (a folder UUID, or ""
// for userID's root), in one transaction. Each file's data must already be
// written to the blob named by its NewUUID.
//
// The copies belong to whoever owns the destination, and their size counts
// against that owner's quota. userID needs edit access to parent. A top-level
// item whose name is already taken in parent is renamed with a " (N)" suffix,
// as an upload would be. Returns sql.ErrNoRows if parent doesn't exist or
// userID can't edit it, and ErrQuotaExceeded if the owner has no room.
func ApplyCopyPlan(plan *CopyPlan, parent, userID string) error {
	tx, err := DB.Beginx()
	if err != nil {
		return fmt.Errorf("unable to apply copy (parent '%s', userID '%s'): %w", parent, userID, err)
	}
	defer func() { _ = tx.Rollback() }()

	var parentID sql.NullInt64
	var destOwner int64
	if parent != "" {
		var id int64
		if err := tx.QueryRow(
			`SELECT id, owner_id FROM folders WHERE uuid=$1 AND deleted_at IS NULL AND folder_access(id, $2::BIGINT) >= $3`,
			parent, userID, AccessEditor,
		).Scan(&id, &destOwner); err != nil {
			return fmt.Errorf("unable to apply copy (parent '%s', userID '%s'): %w", parent, userID, err)
		}
		parentID = sql.NullInt64{Int64: id, Valid: true}
	} else {
		destOwner, err = strconv.ParseInt(userID, 10, 64)
		if err != nil {
			return fmt.Errorf("unable to apply copy (parent '%s', userID '%s'): %w", parent, userID, err)
		}
	}

	if err := lockSiblings(tx, parentID, destOwner); err != nil {
		return err
	}

	// The check and the update are one statement, so the check holds when the
	// usage is applied.
	res, err := tx.Exec(`
		UPDATE users SET space_used = space_used + $2, updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL
		  AND CASE WHEN quota = 0 THEN true ELSE space_used + $2 <= quota END
	`, destOwner, plan.TotalSize)
	if err != nil {
		return fmt.Errorf("unable to apply copy usage (ownerID '%d'): %w", destOwner, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("unable to apply copy usage (ownerID '%d'): %w", destOwner, err)
	} else if n == 0 {
		return ErrQuotaExceeded
	}

	takenFolders, err := siblingFolderNames(tx, parentID, destOwner)
	if err != nil {
		return err
	}
	takenFiles, err := siblingFileNames(tx, parentID, destOwner)
	if err != nil {
		return err
	}

	newIDs := make([]int64, len(plan.Folders))
	for i, f := range plan.Folders {
		folderParent := parentID
		name := f.Name
		if f.Parent == NoParent {
			name = uniqueName(takenFolders, f.Name, "")
			takenFolders[name] = struct{}{}
		} else {
			folderParent = sql.NullInt64{Int64: newIDs[f.Parent], Valid: true}
		}

		if err := tx.QueryRow(
			`INSERT INTO folders (uuid, name, parent_id, owner_id) VALUES ($1, $2, $3, $4) RETURNING id`,
			f.NewUUID, name, folderParent, destOwner,
		).Scan(&newIDs[i]); err != nil {
			return fmt.Errorf("unable to copy folder '%s': %w", f.SrcUUID, err)
		}
	}

	for _, f := range plan.Files {
		fileParent := parentID
		name := f.Name
		if f.Folder == NoParent {
			name = uniqueName(takenFiles, f.Name, f.Extension)
			takenFiles[name] = struct{}{}
		} else {
			fileParent = sql.NullInt64{Int64: newIDs[f.Folder], Valid: true}
		}

		if _, err := tx.Exec(`
			INSERT INTO files (uuid, name, extension, mime_type, file_size, parent_id, created_by, created_at, checksum)
			VALUES ($1, $2, $3, $4, $5, $6, $7, now(), NULLIF($8, ''))
		`, f.NewUUID, name, f.Extension, f.MimeType, f.FileSize, fileParent, destOwner, f.Checksum); err != nil {
			return fmt.Errorf("unable to copy file '%s': %w", f.SrcUUID, err)
		}
	}

	return tx.Commit()
}

// uniqueStrings returns s without repeats, keeping the first occurrence of
// each in order.
func uniqueStrings(s []string) []string {
	seen := make(map[string]struct{}, len(s))
	out := make([]string, 0, len(s))
	for _, v := range s {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

// CheckQuotaRoom returns ErrQuotaExceeded if adding size bytes would take
// ownerID over their storage quota. It's a cheap early check; the usage update
// that actually applies the bytes repeats it atomically.
func CheckQuotaRoom(ownerID, size int64) error {
	var fits bool
	err := DB.QueryRow(`
		SELECT CASE WHEN quota = 0 THEN true ELSE space_used + $2 <= quota END
		FROM users WHERE id = $1 AND deleted_at IS NULL
	`, ownerID, size).Scan(&fits)
	if err != nil {
		return fmt.Errorf("unable to check quota room (ownerID '%d', size '%d'): %w", ownerID, size, err)
	}
	if !fits {
		return ErrQuotaExceeded
	}
	return nil
}

// TopLevelCopies returns the new IDs of the plan's top-level copies, in
// request order: files first, then folders.
func (p *CopyPlan) TopLevelCopies() ([]string, []string) {
	var fileIDs, folderIDs []string
	for _, f := range p.Files {
		if f.Folder == NoParent {
			fileIDs = append(fileIDs, f.NewUUID)
		}
	}
	for _, f := range p.Folders {
		if f.Parent == NoParent {
			folderIDs = append(folderIDs, f.NewUUID)
		}
	}
	return fileIDs, folderIDs
}
