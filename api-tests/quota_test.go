package apitests

import (
	"bytes"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/binary141/avenue/sdk"
)

// setQuota has an admin set h's user's storage quota (0 is unlimited),
// skipping the test when no admin can log in.
func setQuota(t *testing.T, client *sdk.Client, h http.Header, quota int64) {
	t.Helper()

	adminH := uaAdmin(t, client)
	profile, err := client.GetProfile(h)
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	update := sdk.UpdateProfileRequest{ID: profile.ID, FirstName: &profile.FirstName, LastName: &profile.LastName, Quota: &quota}
	if _, err := client.UpdateProfileByID(adminH, strconv.FormatInt(profile.ID, 10), update); err != nil {
		t.Skipf("skipping: admin could not set the user's quota: %v", err)
	}
}

// Unfinished uploads reserve their size, so several of them can't together
// promise more than the quota (and fill the disk before any completes).
func TestOpenUploadsReserveQuota(t *testing.T) {
	t.Parallel()
	client, h, _ := authedUser(t)
	const quota = int64(10)
	setQuota(t, client, h, quota)

	first := initUpload(t, client, h, uniqueName("reserve")+".bin", 6, "")

	_, err := client.InitUpload(h, sdk.InitUploadRequest{Name: "no-room.bin", Size: 5})
	wantStatus(t, "init larger than what open uploads leave", err, http.StatusRequestEntityTooLarge)

	initUpload(t, client, h, uniqueName("reserve-rest")+".bin", 4, "")

	_, err = client.InitUpload(h, sdk.InitUploadRequest{Name: "full.bin", Size: 1})
	wantStatus(t, "init once open uploads reserve the whole quota", err, http.StatusUnprocessableEntity)

	// Cancelling an upload releases its reservation.
	if err := client.CancelUpload(h, first.UploadID); err != nil {
		t.Fatalf("CancelUpload: %v", err)
	}
	initUpload(t, client, h, uniqueName("reserve-again")+".bin", 6, "")
}

// Even with no quota, one user can't hold more than maxOpenUploadSessions
// unfinished uploads on disk.
func TestOpenUploadSessionsAreCapped(t *testing.T) {
	t.Parallel()
	client, h, _ := authedUser(t)
	const maxOpen = 20

	sessions := make([]sdk.UploadSessionStatus, 0, maxOpen)
	for range maxOpen {
		sessions = append(sessions, initUpload(t, client, h, uniqueName("open")+".bin", 1, ""))
	}

	_, err := client.InitUpload(h, sdk.InitUploadRequest{Name: "one-too-many.bin", Size: 1})
	wantStatus(t, "init past the open upload cap", err, http.StatusTooManyRequests)

	if err := client.CancelUpload(h, sessions[0].UploadID); err != nil {
		t.Fatalf("CancelUpload: %v", err)
	}
	initUpload(t, client, h, uniqueName("open-again")+".bin", 1, "")
}

// Concurrent single-shot uploads each pass the up-front quota check on their
// own. Applying usage must re-check it, so together they can't overshoot.
func TestConcurrentUploadsCannotExceedQuota(t *testing.T) {
	t.Parallel()
	client, h, _ := authedUser(t)
	const (
		quota    = int64(100)
		size     = int64(60)
		attempts = 8
	)
	setQuota(t, client, h, quota)

	var wg sync.WaitGroup
	var mu sync.Mutex
	var uploaded []string
	for range attempts {
		wg.Go(func() {
			file, err := client.UploadFile(h, uniqueName("race")+".bin", bytes.NewReader(testData(size)), "")
			if err != nil {
				return
			}
			mu.Lock()
			uploaded = append(uploaded, file.UUID)
			mu.Unlock()
		})
	}
	wg.Wait()
	for _, id := range uploaded {
		cleanupFile(t, client, h, id)
	}

	if len(uploaded) > 1 {
		t.Errorf("%d concurrent %d-byte uploads succeeded under a %d-byte quota, want at most 1", len(uploaded), size, quota)
	}
	profile, err := client.GetProfile(h)
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	if profile.SpaceUsed > quota {
		t.Errorf("space used = %d, over the %d-byte quota", profile.SpaceUsed, quota)
	}
}
