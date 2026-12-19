package apitests

import (
	"net/http"
	"testing"
	"time"

	"github.com/binary141/avenue/sdk"
)

// Admin soft-delete and restore of a user account. The subtests build on each
// other: the account is created, deleted, refused on the second delete, then
// restored, and its files and sessions are checked at each step.
func TestAdminDeletesAndRestoresUser(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	adminH := uaAdmin(t, client)
	admin, err := client.GetProfile(adminH)
	if err != nil {
		t.Fatalf("GetProfile(admin): %v", err)
	}

	_, created := adminCreateUser(t, client, adminH)
	email := created.Email
	target, targetH := uaLogin(t, client, email, uaPassword, false)

	// A bystander is a live non-admin for the permission checks, since the
	// target's own session is revoked by its deletion. The folder is created
	// without a cleanup because that cleanup would use the revoked session.
	_, bystander := adminCreateUser(t, client, adminH)
	_, bystanderH := uaLogin(t, client, bystander.Email, uaPassword, false)

	folderName := uniqueName("delete-folder")
	if err := client.CreateFolder(targetH, folderName, ""); err != nil {
		t.Fatalf("CreateFolder: %v", err)
	}
	fileName := uniqueName("delete-file") + ".txt"
	file := mustUpload(t, client, targetH, fileName, "owned by the deleted user", "")
	link, err := client.CreateShareLink(targetH, file.UUID, sdk.CreateShareLinkRequest{})
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}

	// Trashed before the account is deleted, so restoring the account must
	// leave it in the trash.
	trashedEarlier := uniqueName("trashed-earlier") + ".txt"
	earlier := mustUpload(t, client, targetH, trashedEarlier, "already in the trash", "")
	if err := client.DeleteFile(targetH, earlier.UUID); err != nil {
		t.Fatalf("DeleteFile (trash before account delete): %v", err)
	}

	t.Run("non-admin cannot delete a user", func(t *testing.T) {
		wantStatus(t, "delete by non-admin", client.DeleteUser(bystanderH, admin.ID), http.StatusForbidden)
	})

	t.Run("admin cannot delete their own account", func(t *testing.T) {
		wantStatus(t, "self delete", client.DeleteUser(adminH, admin.ID), http.StatusConflict)
	})

	t.Run("admin deletes the user", func(t *testing.T) {
		if err := client.DeleteUser(adminH, target.UserID); err != nil {
			t.Fatalf("DeleteUser: %v", err)
		}
	})

	t.Run("the deleted user's sessions stop working", func(t *testing.T) {
		_, err := client.GetProfile(targetH)
		wantStatus(t, "profile after delete", err, http.StatusUnauthorized)
	})

	t.Run("the deleted user cannot sign in", func(t *testing.T) {
		_, err := uaTryLogin(t, client, sdk.LoginRequest{Email: email, Password: uaPassword}, false)
		wantStatus(t, "login after delete", err, http.StatusUnauthorized)
	})

	t.Run("the deleted user's share links are revoked", func(t *testing.T) {
		_, err := client.GetShareLinkMeta(http.Header{}, link.Token)
		wantStatus(t, "share link after delete", err, http.StatusNotFound)
	})

	t.Run("deleted accounts are listed for admins", func(t *testing.T) {
		deleted, err := client.GetDeletedUsers(adminH)
		if err != nil {
			t.Fatalf("GetDeletedUsers: %v", err)
		}
		found := false
		for _, u := range deleted {
			if u.ID != target.UserID {
				continue
			}
			found = true
			if u.DeletedAt == nil {
				t.Errorf("deleted user has nil DeletedAt")
			}
		}
		if !found {
			t.Errorf("deleted user %d not in GetDeletedUsers", target.UserID)
		}
	})

	t.Run("deleting again is not found", func(t *testing.T) {
		wantStatus(t, "second delete", client.DeleteUser(adminH, target.UserID), http.StatusNotFound)
	})

	t.Run("non-admin cannot restore a user", func(t *testing.T) {
		_, err := client.RestoreUser(bystanderH, target.UserID)
		wantStatus(t, "restore by non-admin", err, http.StatusForbidden)
	})

	t.Run("admin restores the user", func(t *testing.T) {
		restored, err := client.RestoreUser(adminH, target.UserID)
		if err != nil {
			t.Fatalf("RestoreUser: %v", err)
		}
		if restored.DeletedAt != nil {
			t.Errorf("DeletedAt = %v after restore, want nil", restored.DeletedAt)
		}
	})

	t.Run("sessions revoked by the delete stay revoked", func(t *testing.T) {
		_, err := client.GetProfile(targetH)
		wantStatus(t, "old session after restore", err, http.StatusUnauthorized)
	})

	t.Run("restored user signs in and sees their files again", func(t *testing.T) {
		_, restoredH := uaLogin(t, client, email, uaPassword, false)
		items := listRoot(t, client, restoredH)
		if findItem(items, "folder", folderName) == nil {
			t.Errorf("folder %q missing after restore", folderName)
		}
		if findItem(items, "file", fileName) == nil {
			t.Errorf("file %q missing after restore", fileName)
		}
		if findItem(items, "file", trashedEarlier) != nil {
			t.Errorf("file %q trashed before the delete came back on restore", trashedEarlier)
		}
		trash, err := client.ListTrash(restoredH, sdk.ListOptions{Page: 1, Limit: 200})
		if err != nil {
			t.Fatalf("ListTrash: %v", err)
		}
		if findItem(trash.Items, "file", trashedEarlier) == nil {
			t.Errorf("file %q trashed before the delete is no longer in the trash", trashedEarlier)
		}
	})

	t.Run("restoring a live user is not found", func(t *testing.T) {
		_, err := client.RestoreUser(adminH, target.UserID)
		wantStatus(t, "restore live user", err, http.StatusNotFound)
	})
}

// Permanent deletion started by an admin. The purge runs in the background, so
// the test polls until the account has dropped off the deleted list.
func TestAdminPurgesDeletedUserNow(t *testing.T) {
	t.Parallel()
	client := testClient(t)
	adminH := uaAdmin(t, client)

	_, doomed := adminCreateUser(t, client, adminH)
	_, bystander := adminCreateUser(t, client, adminH)
	_, doomedH := uaLogin(t, client, doomed.Email, uaPassword, false)
	_, bystanderH := uaLogin(t, client, bystander.Email, uaPassword, false)

	folderName := uniqueName("purge-now-folder")
	if err := client.CreateFolder(doomedH, folderName, ""); err != nil {
		t.Fatalf("CreateFolder: %v", err)
	}
	mustUpload(t, client, doomedH, uniqueName("purge-now-file")+".txt", "to be purged now", "")

	if err := client.DeleteUser(adminH, doomed.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	t.Run("non-admin cannot purge", func(t *testing.T) {
		wantStatus(t, "purge by non-admin", client.PurgeUser(bystanderH, doomed.ID), http.StatusForbidden)
	})

	t.Run("a live user can't be purged", func(t *testing.T) {
		wantStatus(t, "purge live user", client.PurgeUser(adminH, bystander.ID), http.StatusNotFound)
	})

	t.Run("admin starts the purge", func(t *testing.T) {
		if err := client.PurgeUser(adminH, doomed.ID); err != nil {
			t.Fatalf("PurgeUser: %v", err)
		}
	})

	t.Run("the account is removed in the background", func(t *testing.T) {
		waitUntil(t, 30*time.Second, 300*time.Millisecond, "deleted user to be purged", func() bool {
			deleted, err := client.GetDeletedUsers(adminH)
			if err != nil {
				t.Fatalf("GetDeletedUsers: %v", err)
			}
			for _, u := range deleted {
				if u.ID == doomed.ID {
					return false
				}
			}
			return true
		})
	})

	t.Run("the purge is audited with the admin as actor", func(t *testing.T) {
		admin, err := client.GetProfile(adminH)
		if err != nil {
			t.Fatalf("GetProfile(admin): %v", err)
		}
		// The event is written just after the account row is removed, so poll.
		waitUntil(t, 10*time.Second, 200*time.Millisecond, "user.purge audit event", func() bool {
			events, err := client.ListAuditEvents(adminH, sdk.ListAuditEventsRequest{Type: "user.purge", Limit: 100})
			if err != nil {
				t.Fatalf("ListAuditEvents: %v", err)
			}
			for _, e := range events.Events {
				if e.Body["user_id"] == float64(doomed.ID) {
					if e.UserID != admin.ID {
						t.Errorf("purge audit actor = %d, want admin %d", e.UserID, admin.ID)
					}
					if e.Body["trigger"] != "admin" {
						t.Errorf("purge audit trigger = %v, want admin", e.Body["trigger"])
					}
					return true
				}
			}
			return false
		})
	})

	t.Run("a purged account can't sign in", func(t *testing.T) {
		_, err := uaTryLogin(t, client, sdk.LoginRequest{Email: doomed.Email, Password: uaPassword}, false)
		wantStatus(t, "login after purge", err, http.StatusUnauthorized)
	})

	t.Run("purging again is not found", func(t *testing.T) {
		wantStatus(t, "second purge", client.PurgeUser(adminH, doomed.ID), http.StatusNotFound)
	})
}
