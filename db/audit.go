package db

import (
	"fmt"
	"time"
)

// DeleteAuditEventsBatch deletes up to limit audit events that occurred before
// cutoff, oldest first, and returns how many rows were removed. Callers loop
// on it so a large backlog is removed in bounded statements.
func DeleteAuditEventsBatch(cutoff time.Time, limit int) (int64, error) {
	res, err := DB.Exec(`
		DELETE FROM audit_events
		WHERE id IN (
			SELECT id FROM audit_events
			WHERE occurred_at < $1
			ORDER BY occurred_at, id
			LIMIT $2
		)`, cutoff, limit)
	if err != nil {
		return 0, fmt.Errorf("unable to delete audit events before '%s': %w", cutoff.Format(time.RFC3339), err)
	}
	removed, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("unable to read rows deleted from audit events: %w", err)
	}
	return removed, nil
}
