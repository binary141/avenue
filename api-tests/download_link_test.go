package apitests

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/binary141/avenue/sdk"
)

// downloadWithLink downloads through a download link and returns the status
// and, on 200, the body.
func downloadWithLink(t *testing.T, client *sdk.Client, token string) (int, string) {
	t.Helper()
	resp, err := client.DownloadWithLink(token)
	var apiErr *sdk.APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode, ""
	}
	if err != nil {
		t.Fatalf("DownloadWithLink: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read download body: %v", err)
	}
	return resp.StatusCode, string(body)
}

func TestDownloadLink(t *testing.T) {
	t.Parallel()
	client, alice, bob, _ := sharedUsers(t)

	const content = "downloaded through a link"
	file := mustUpload(t, client, alice.h, uniqueName("dl-link")+".txt", content, "")
	t.Cleanup(func() { cleanupFile(t, client, alice.h, file.UUID) })

	t.Run("downloads once without a session", func(t *testing.T) {
		t.Parallel()
		link, err := client.CreateFileDownloadLink(alice.h, file.UUID)
		if err != nil {
			t.Fatalf("CreateFileDownloadLink: %v", err)
		}
		if until := time.Until(link.ExpiresAt); until <= 0 || until > 2*time.Minute {
			t.Errorf("link expires in %s, want a short positive lifetime", until)
		}

		status, body := downloadWithLink(t, client, link.Token)
		if status != http.StatusOK || body != content {
			t.Fatalf("first use = %d %q, want 200 %q", status, body, content)
		}

		if status, _ := downloadWithLink(t, client, link.Token); status != http.StatusNotFound {
			t.Errorf("second use status = %d, want 404 (links are single-use)", status)
		}
	})

	t.Run("unknown token", func(t *testing.T) {
		t.Parallel()
		if status, _ := downloadWithLink(t, client, "00000000-0000-0000-0000-000000000000"); status != http.StatusNotFound {
			t.Errorf("status = %d, want 404", status)
		}
	})

	t.Run("not issued for a file the caller can't view", func(t *testing.T) {
		t.Parallel()
		_, err := client.CreateFileDownloadLink(bob.h, file.UUID)
		wantStatus(t, "CreateFileDownloadLink for someone else's file", err, http.StatusNotFound)
	})

	t.Run("requires a session to issue", func(t *testing.T) {
		t.Parallel()
		_, err := client.CreateFileDownloadLink(http.Header{}, file.UUID)
		wantStatus(t, "CreateFileDownloadLink without a session", err, http.StatusUnauthorized)
	})
}

// Access is checked again when the link is used, so losing access between
// issuing and using a link stops the download.
func TestDownloadLinkRechecksAccess(t *testing.T) {
	t.Parallel()
	client, alice, _, carol := sharedUsers(t)

	file := mustUpload(t, client, alice.h, uniqueName("dl-revoke")+".txt", "no longer yours", "")
	t.Cleanup(func() { cleanupFile(t, client, alice.h, file.UUID) })

	share, err := client.CreateFileUserShare(alice.h, file.UUID, sdk.CreateUserShareRequest{Email: carol.email, Role: "viewer"})
	if err != nil {
		t.Fatalf("CreateFileUserShare: %v", err)
	}
	link, err := client.CreateFileDownloadLink(carol.h, file.UUID)
	if err != nil {
		t.Fatalf("viewer CreateFileDownloadLink: %v", err)
	}

	if err := client.DeleteUserShare(alice.h, share.ID); err != nil {
		t.Fatalf("DeleteUserShare: %v", err)
	}

	if status, body := downloadWithLink(t, client, link.Token); status != http.StatusNotFound || strings.Contains(body, "no longer yours") {
		t.Errorf("download after the share was revoked = %d, want 404", status)
	}
}
