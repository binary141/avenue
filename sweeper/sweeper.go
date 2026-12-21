// Package sweeper periodically hard-deletes files and folders that have
// been sitting in the trash longer than a configured retention period.
package sweeper

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/spf13/afero"
)

const (
	retentionEnvKey      = "TRASH_RETENTION"
	defaultRetention     = 720 * time.Hour // 30 days
	intervalEnvKey       = "TRASH_SWEEP_INTERVAL"
	defaultSweepInterval = 5 * time.Minute

	sessionSweepIntervalEnvKey  = "SESSION_SWEEP_INTERVAL"
	defaultSessionSweepInterval = time.Hour
)

// Retention returns the configured trash retention period — how long an
// item sits in the trash before the sweeper permanently deletes it.
func Retention() time.Duration {
	return shared.GetEnvDuration(retentionEnvKey, defaultRetention)
}

// Start launches a background goroutine that sweeps the trash on a fixed
// interval, hard-deleting anything trashed for longer than the retention
// period. Both are configurable via env vars (Go duration strings, e.g.
// "5m", "720h"): TRASH_SWEEP_INTERVAL (default 5m) and TRASH_RETENTION
// (default 720h, i.e. 30 days).
func Start(fs afero.Fs) {
	interval := shared.GetEnvDuration(intervalEnvKey, defaultSweepInterval)
	retention := Retention()

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		sweep(fs, retention)
		for range ticker.C {
			sweep(fs, retention)
		}
	}()
}

// StartSessionSweeper launches a background goroutine that deletes expired
// or invalidated sessions, and expired download links, on a fixed interval, configurable via the
// SESSION_SWEEP_INTERVAL env var (a Go duration string; default "1h").
func StartSessionSweeper() {
	interval := shared.GetEnvDuration(sessionSweepIntervalEnvKey, defaultSessionSweepInterval)

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		sweepSessions()
		for range ticker.C {
			sweepSessions()
		}
	}()
}

func sweepSessions() {
	removed, err := db.DeleteExpiredSessions()
	if err != nil {
		logger.Errorf("session sweeper: delete expired sessions: %v", err)
		return
	}
	if removed > 0 {
		logger.Infof("session sweeper: removed %d expired session(s)", removed)
	}

	removed, err = db.DeleteExpiredDownloadLinks()
	if err != nil {
		logger.Errorf("session sweeper: delete expired download links: %v", err)
		return
	}
	if removed > 0 {
		logger.Infof("session sweeper: removed %d expired download link(s)", removed)
	}

	removed, err = db.DeleteExpiredAPITokens()
	if err != nil {
		logger.Errorf("session sweeper: delete expired api tokens: %v", err)
		return
	}
	if removed > 0 {
		logger.Infof("session sweeper: removed %d expired api token(s)", removed)
	}
}

func sweep(fs afero.Fs, retention time.Duration) {
	cutoff := time.Now().Add(-retention)

	folders, err := db.ListExpiredTrashedFolders(cutoff)
	if err != nil {
		logger.Errorf("trash sweeper: list expired folders: %v", err)
		return
	}
	for _, folder := range folders {
		files, err := db.PurgeFolder(folder.UUID, strconv.FormatInt(folder.OwnerID, 10))
		if err != nil {
			logger.Errorf("trash sweeper: purge folder %s: %v", folder.UUID, err)
			continue
		}
		for _, f := range files {
			if err := ReleasePurgedFile(fs, f); err != nil {
				logger.Errorf("trash sweeper: %v", err)
			}
		}
	}

	files, err := db.ListExpiredTrashedFiles(cutoff)
	if err != nil {
		logger.Errorf("trash sweeper: list expired files: %v", err)
		return
	}
	for _, f := range files {
		purged, err := db.PurgeFileForUser(f.UUID, strconv.FormatInt(f.CreatedBy, 10))
		if err != nil {
			logger.Errorf("trash sweeper: purge file %s: %v", f.UUID, err)
			continue
		}
		if err := ReleasePurgedFile(fs, *purged); err != nil {
			logger.Errorf("trash sweeper: %v", err)
		}
	}
}

// ReleasePurgedFile frees the resources of a file whose db row has already
// been purged: it removes the blob from disk and returns the file's size to
// its owner's quota. A blob that can't be removed is only logged (the row is
// gone, so there's nothing left to retry from); a usage update failure is
// returned.
func ReleasePurgedFile(fs afero.Fs, f sdk.File) error {
	if err := fs.Remove(shared.BlobPath(f.UUID)); err != nil && !errors.Is(err, afero.ErrFileNotFound) {
		logger.Errorf("remove blob %s: %v", f.UUID, err)
	}
	if err := db.UpdateUsage(f.CreatedBy, -f.FileSize); err != nil {
		return fmt.Errorf("update usage for user %d: %w", f.CreatedBy, err)
	}
	return nil
}
