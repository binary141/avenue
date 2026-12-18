// Audit log retention: periodically deletes audit events older than
// AUDIT_RETENTION_DAYS. When that variable is unset, events are kept forever.
package sweeper

import (
	"strconv"
	"time"

	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/shared"
)

const (
	auditRetentionEnvKey = "AUDIT_RETENTION_DAYS"
	auditSweepInterval   = time.Hour
	hoursPerDay          = 24

	// auditSweepBatchSize bounds each DELETE. The first sweep after retention
	// is enabled can face a large backlog, and one unbounded statement would
	// hold locks on audit_events for a long time.
	auditSweepBatchSize = 5000
)

// AuditRetentionDays returns the audit log retention in whole days, or 0 when
// events are kept indefinitely. An invalid or non-positive value is logged and
// treated as unset, so a typo never deletes audit history.
func AuditRetentionDays() int {
	raw := shared.GetEnv(auditRetentionEnvKey, "")
	if raw == "" {
		return 0
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days < 1 {
		logger.Warnf("env %s=%q is not a positive whole number of days, keeping audit events indefinitely", auditRetentionEnvKey, raw)
		return 0
	}
	return days
}

// StartAuditSweeper launches a background goroutine that deletes audit events
// older than AUDIT_RETENTION_DAYS, checking hourly. It does nothing when
// retention is unset.
func StartAuditSweeper() {
	days := AuditRetentionDays()
	if days == 0 {
		logger.Infof("audit sweeper: %s not set, audit events are kept indefinitely", auditRetentionEnvKey)
		return
	}
	retention := time.Duration(days) * hoursPerDay * time.Hour

	go func() {
		ticker := time.NewTicker(auditSweepInterval)
		defer ticker.Stop()

		sweepAuditEvents(retention)
		for range ticker.C {
			sweepAuditEvents(retention)
		}
	}()
}

func sweepAuditEvents(retention time.Duration) {
	cutoff := time.Now().Add(-retention)

	var total int64
	for {
		removed, err := db.DeleteAuditEventsBatch(cutoff, auditSweepBatchSize)
		total += removed
		if err != nil {
			logger.Errorf("audit sweeper: %v", err)
			break
		}
		if removed < auditSweepBatchSize {
			break
		}
	}

	if total > 0 {
		logger.Infof("audit sweeper: removed %d audit event(s) older than %s", total, cutoff.Format(time.RFC3339))
	}
}
