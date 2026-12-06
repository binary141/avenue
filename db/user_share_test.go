package db

import (
	"database/sql"
	"errors"
	"testing"
)

type fakeResult struct {
	rows    int64
	rowsErr error
}

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return r.rows, r.rowsErr }

func TestRequireRowsAffected(t *testing.T) {
	t.Parallel()

	execErr := errors.New("connection reset")
	rowsErr := errors.New("rows affected unsupported")

	tests := []struct {
		name    string
		res     sql.Result
		err     error
		wantErr error
	}{
		{"one row affected is success", fakeResult{rows: 1}, nil, nil},
		{"many rows affected is success", fakeResult{rows: 3}, nil, nil},
		{"zero rows maps to ErrNoRows", fakeResult{rows: 0}, nil, sql.ErrNoRows},
		{"exec error is returned unchanged", nil, execErr, execErr},
		{"exec error wins over a result", fakeResult{rows: 1}, execErr, execErr},
		{"RowsAffected error is returned", fakeResult{rowsErr: rowsErr}, nil, rowsErr},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := requireRowsAffected(tt.res, tt.err); !errors.Is(got, tt.wantErr) {
				t.Errorf("requireRowsAffected() = %v, want %v", got, tt.wantErr)
			}
		})
	}
}
