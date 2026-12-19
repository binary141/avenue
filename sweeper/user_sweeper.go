// Account purging: permanently deletes soft-deleted user accounts and everything
// they owned. It runs when an admin purges an account now (StartUserPurge), and
// for accounts deleted more than userPurgeRetention ago (the sweeper). Both use
// purgeUser: files and folders go first, in batches, and the account row last.
package sweeper

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/binary141/avenue/audit"
	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/shared"

	"github.com/spf13/afero"
)

const (
	// userPurgeRetention is how long a deleted account is kept, so an admin
	// has time to restore it, before its data is removed for good.
	userPurgeRetention = 14 * 24 * time.Hour
	userPurgeInterval  = time.Hour

	// auditTimeout bounds the write of a purge's audit event.
	auditTimeout = 10 * time.Second

	// userPurgeBatchSize bounds the files removed per transaction, so a large
	// account doesn't hold row locks for long.
	userPurgeBatchSize = 500

	// Trigger values in the user.purge audit event's body.
	triggerAdmin     = "admin"
	triggerRetention = "retention"
)

// purgesInProgress holds the accounts this process is purging, so one account
// isn't purged twice at once.
var (
	purgesMu         sync.Mutex
	purgesInProgress = make(map[int64]struct{})
)

// StartUserPurgeSweeper launches a background goroutine that purges accounts
// deleted more than userPurgeRetention ago, checking hourly.
func StartUserPurgeSweeper(fs afero.Fs) {
	go func() {
		ticker := time.NewTicker(userPurgeInterval)
		defer ticker.Stop()

		sweepDeletedUsers(fs, userPurgeRetention)
		for range ticker.C {
			sweepDeletedUsers(fs, userPurgeRetention)
		}
	}()
}

// StartUserPurge purges a soft-deleted account in the background and returns
// straight away. requestedBy is the admin who asked for it, recorded in the
// audit event. It returns false if a purge of that account is already running
// in this process.
func StartUserPurge(fs afero.Fs, userID, requestedBy int64) bool {
	if !claimPurge(userID) {
		return false
	}
	go purgeAndRelease(fs, userID, requestedBy)
	return true
}

// IsPurging reports whether this process is purging the account. A restore is
// refused meanwhile, since the purge would take some of the account's files.
func IsPurging(userID int64) bool {
	purgesMu.Lock()
	defer purgesMu.Unlock()
	_, ok := purgesInProgress[userID]
	return ok
}

func claimPurge(userID int64) bool {
	purgesMu.Lock()
	defer purgesMu.Unlock()
	if _, ok := purgesInProgress[userID]; ok {
		return false
	}
	purgesInProgress[userID] = struct{}{}
	return true
}

// purgeAndRelease purges an account the caller has claimed and releases the
// claim when done. requestedBy is 0 for the sweeper. It recovers panics because
// it runs in a goroutine, which the HTTP recovery middleware doesn't cover.
func purgeAndRelease(fs afero.Fs, userID, requestedBy int64) {
	defer func() {
		purgesMu.Lock()
		delete(purgesInProgress, userID)
		purgesMu.Unlock()
	}()
	defer func() {
		if r := recover(); r != nil {
			logger.Errorf("account purge: user %d panicked: %v", userID, r)
		}
	}()

	if err := purgeUser(fs, userID); err != nil {
		logger.Errorf("account purge: user %d: %v", userID, err)
		return
	}
	recordPurge(userID, requestedBy)
}

// recordPurge writes the audit event for a completed purge. An admin's purge
// names the admin as the actor; the sweeper's has no actor, so it's stored
// without a user. A failed write is logged, since the purge has already happened.
func recordPurge(userID, requestedBy int64) {
	trigger := triggerRetention
	if requestedBy != 0 {
		trigger = triggerAdmin
	}

	ctx, cancel := context.WithTimeout(context.Background(), auditTimeout)
	defer cancel()
	event := audit.Event{
		Type:   audit.UserPurge,
		UserID: requestedBy,
		Body:   map[string]any{"user_id": userID, "trigger": trigger},
	}
	if err := audit.New(db.DB).Record(ctx, event); err != nil {
		logger.Errorf("account purge: record audit event for user %d: %v", userID, err)
	}
}

func sweepDeletedUsers(fs afero.Fs, retention time.Duration) {
	cutoff := time.Now().Add(-retention)

	ids, err := db.ListExpiredDeletedUsers(cutoff)
	if err != nil {
		logger.Errorf("account sweeper: list expired deleted users: %v", err)
		return
	}

	for _, id := range ids {
		// An admin may already be purging this account; that run finishes it.
		if !claimPurge(id) {
			continue
		}
		purgeAndRelease(fs, id, 0)
	}
}

// purgeUser removes a deleted account and everything it owns. Files go first,
// in batches, each with its blob and quota released, until none are left. Then
// the account's remaining rows and the account itself are deleted, and any
// partial upload blobs are removed. It stops quietly if the account was restored
// or purged by another node.
func purgeUser(fs afero.Fs, userID int64) error {
	for {
		files, err := db.PurgeUserFilesBatch(userID, userPurgeBatchSize)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, f := range files {
			if err := ReleasePurgedFile(fs, f); err != nil {
				logger.Errorf("account purge: %v", err)
			}
		}
		if len(files) > 0 {
			continue
		}

		uploadSessionIDs, err := db.PurgeUserRecord(userID)
		if errors.Is(err, db.ErrFilesRemain) {
			continue
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}

		for _, sessionID := range uploadSessionIDs {
			if err := fs.Remove(shared.BlobPath(sessionID)); err != nil && !errors.Is(err, afero.ErrFileNotFound) {
				logger.Errorf("account purge: remove upload blob %s: %v", sessionID, err)
			}
		}
		logger.Infof("account purge: removed user %d", userID)
		return nil
	}
}
