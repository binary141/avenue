package db

import (
	"testing"

	"github.com/binary141/avenue/sdk"
)

func TestOrderByClause(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		sortBy  string
		sortDir sdk.SortDirection
		want    string
		wantErr bool
	}{
		{name: "asc", sortBy: "name", sortDir: sdk.SortAsc, want: "name ASC"},
		{name: "desc", sortBy: "file_size", sortDir: sdk.SortDesc, want: "file_size DESC"},
		{name: "unknown column", sortBy: "name; DROP TABLE files", sortDir: sdk.SortAsc, wantErr: true},
		{name: "column not allowed for list", sortBy: "deleted_at", sortDir: sdk.SortAsc, wantErr: true},
		{name: "unknown direction", sortBy: "name", sortDir: sdk.SortDirection("asc; --"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := orderByClause(tt.sortBy, folderItemSortColumns, tt.sortDir)
			if (err != nil) != tt.wantErr {
				t.Fatalf("orderByClause() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("orderByClause() = %q, want %q", got, tt.want)
			}
		})
	}
}
