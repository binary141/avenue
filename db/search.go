package db

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/binary141/avenue/sdk"

	"github.com/lib/pq"
)

// searchSortColumns are the columns SearchFiles can order by. They name the
// query's output columns, so "name" is the file's, not its folder's.
var searchSortColumns = map[string]struct{}{"name": {}, "file_size": {}, "created_at": {}}

// SearchFiles returns one page of the non-trashed files matching req, with
// the total number of matches. Without req.FolderID it searches the files
// userID's drive owns; with it, everything under that folder. The caller must
// check that userID may see the folder. req's paging and sort fields are
// ignored in favour of sortColumn (one of searchSortColumns), sortDir, limit
// and offset, which the caller has already defaulted.
func SearchFiles(userID int64, req sdk.SearchFilesRequest, sortColumn string, sortDir sdk.SortDirection, limit, offset int) ([]sdk.SearchResult, int, error) {
	sortClause, err := orderByClause(sortColumn, searchSortColumns, sortDir)
	if err != nil {
		return nil, 0, fmt.Errorf("unable to search files (userID '%d'): %w", userID, err)
	}

	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}

	// scope is every folder under req.FolderID, itself included. Trashing a
	// folder trashes everything under it, so the walk stops at trashed ones.
	// Each branch adds only the arguments its SQL uses: Postgres rejects a
	// parameter that appears nowhere in the query.
	var cte string
	var conds []string
	if req.FolderID == "" {
		conds = []string{"f.created_by = " + arg(userID)}
	} else {
		cte = `
		WITH RECURSIVE scope AS (
			SELECT id FROM folders WHERE uuid = ` + arg(req.FolderID) + ` AND deleted_at IS NULL
			UNION ALL
			SELECT c.id FROM folders c JOIN scope s ON c.parent_id = s.id WHERE c.deleted_at IS NULL
		)`
		conds = []string{"f.parent_id IN (SELECT id FROM scope)"}
	}

	// An empty query becomes '%%', which matches every name.
	conds = append(conds,
		"f.deleted_at IS NULL",
		"f.name ILIKE "+arg("%"+escapeLikePattern(req.Query)+"%")+` ESCAPE '\'`,
		"f.file_size >= "+arg(req.MinSize),
	)
	if req.MaxSize != nil {
		conds = append(conds, "f.file_size <= "+arg(*req.MaxSize))
	}
	if len(req.Extensions) > 0 {
		conds = append(conds, "f.extension = ANY("+arg(pq.Array(req.Extensions))+")")
	}
	// created_at is a TIMESTAMP holding UTC, so the bounds are converted to
	// UTC wall time before comparing.
	if !req.CreatedAfter.IsZero() {
		conds = append(conds, "f.created_at >= ("+arg(req.CreatedAfter)+"::TIMESTAMPTZ AT TIME ZONE 'UTC')")
	}
	if !req.CreatedBefore.IsZero() {
		conds = append(conds, "f.created_at < ("+arg(req.CreatedBefore)+"::TIMESTAMPTZ AT TIME ZONE 'UTC')")
	}

	fromWhere := `
		FROM files f
		LEFT JOIN folders p ON p.id = f.parent_id
		WHERE ` + strings.Join(conds, " AND ")
	filterArgs := len(args)

	query := cte + `
		SELECT f.id, f.uuid, f.name AS name, f.extension, f.mime_type, f.file_size AS file_size,
		       COALESCE(f.checksum, ''), f.created_by, f.created_at AS created_at,
		       COALESCE(p.uuid, ''), COALESCE(p.name, ''), COUNT(*) OVER ()
		` + fromWhere + `
		ORDER BY ` + sortClause + `, f.id
		LIMIT ` + arg(limit) + ` OFFSET ` + arg(offset)

	rows, err := DB.Query(query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("unable to search files (userID '%d', folderID '%s'): %w", userID, req.FolderID, err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	results := make([]sdk.SearchResult, 0, limit)
	total := 0
	for rows.Next() {
		var r sdk.SearchResult
		if err := rows.Scan(&r.ID, &r.UUID, &r.Name, &r.Extension, &r.MimeType, &r.FileSize,
			&r.Checksum, &r.CreatedBy, &r.CreatedAt, &r.Parent, &r.FolderName, &total); err != nil {
			return nil, 0, fmt.Errorf("unable to search files (userID '%d', folderID '%s'): %w", userID, req.FolderID, err)
		}
		results = append(results, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("unable to search files (userID '%d', folderID '%s'): %w", userID, req.FolderID, err)
	}

	// A page past the end has no rows to carry the window count, so only then
	// is the total counted on its own.
	if len(results) == 0 && offset > 0 {
		if err := DB.QueryRow(cte+` SELECT COUNT(*) `+fromWhere, args[:filterArgs]...).Scan(&total); err != nil {
			return nil, 0, fmt.Errorf("unable to count search results (userID '%d', folderID '%s'): %w", userID, req.FolderID, err)
		}
	}
	return results, total, nil
}
