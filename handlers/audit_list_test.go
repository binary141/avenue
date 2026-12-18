package handlers

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/binary141/avenue/audit"
	"github.com/binary141/avenue/sdk"
)

// auditEventsAt returns n events, newest first, one second apart, with IDs
// counting down from n so every event has a distinct position.
func auditEventsAt(n int) []audit.Event {
	base := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	events := make([]audit.Event, 0, n)
	for i := range n {
		events = append(events, audit.Event{
			ID:         int64(n - i),
			Type:       audit.FileUpload,
			UserID:     1,
			OccurredAt: base.Add(-time.Duration(i) * time.Second),
		})
	}
	return events
}

func listAuditEvents(t *testing.T, fake *fakeAuditor, target string) (*http.Response, sdk.ListAuditEventsResponse) {
	t.Helper()
	c, w := newTestContext(http.MethodGet, target, "", "1", nil)
	s := &Server{audit: fake}
	s.ListAuditEvents(c)

	var resp sdk.ListAuditEventsResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unable to decode response body %q: %v", w.Body.String(), err)
		}
	}
	return w.Result(), resp
}

func TestListAuditEventsDefaultsToFirstPageOfTwentyFive(t *testing.T) {
	t.Parallel()
	fake := &fakeAuditor{listEvents: auditEventsAt(26)}

	res, resp := listAuditEvents(t, fake, "/v1/audit/events")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", res.StatusCode, http.StatusOK)
	}
	const wantPageSize = 25
	if got := fake.lastFilter.Limit; got != wantPageSize+1 {
		t.Errorf("List limit = %d, want %d (page size plus one to detect a next page)", got, wantPageSize+1)
	}
	if len(resp.Events) != wantPageSize {
		t.Errorf("returned %d events, want %d", len(resp.Events), wantPageSize)
	}
	if resp.NextCursor == "" {
		t.Fatal("NextCursor is empty, want a cursor because an older page exists")
	}
	wantCursor := resp.Events[wantPageSize-1]
	cursor, err := audit.DecodeCursor(resp.NextCursor)
	if err != nil {
		t.Fatalf("NextCursor does not decode: %v", err)
	}
	if cursor.ID != wantCursor.ID {
		t.Errorf("NextCursor ID = %d, want the last returned event's ID %d", cursor.ID, wantCursor.ID)
	}
}

func TestListAuditEventsLastPageHasNoCursor(t *testing.T) {
	t.Parallel()
	fake := &fakeAuditor{listEvents: auditEventsAt(3)}

	_, resp := listAuditEvents(t, fake, "/v1/audit/events")
	if len(resp.Events) != 3 {
		t.Errorf("returned %d events, want 3", len(resp.Events))
	}
	if resp.NextCursor != "" {
		t.Errorf("NextCursor = %q, want empty on the last page", resp.NextCursor)
	}
}

func TestListAuditEventsPassesFiltersAndCursor(t *testing.T) {
	t.Parallel()
	fake := &fakeAuditor{}
	before := audit.Cursor{OccurredAt: time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC), ID: 42}

	listAuditEvents(t, fake, "/v1/audit/events?type=share_link.access&userId=7&limit=10&before="+before.Encode())

	got := fake.lastFilter
	if got.Type != audit.ShareLinkAccess {
		t.Errorf("Type = %q, want %q", got.Type, audit.ShareLinkAccess)
	}
	if got.UserID != 7 {
		t.Errorf("UserID = %d, want 7", got.UserID)
	}
	if got.Limit != 11 {
		t.Errorf("Limit = %d, want 11", got.Limit)
	}
	if got.Before == nil || *got.Before != before {
		t.Errorf("Before = %+v, want %+v", got.Before, before)
	}
}

func TestListAuditEventsRejectsBadInput(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		target string
	}{
		{name: "unknown type", target: "/v1/audit/events?type=file.explode"},
		{name: "malformed cursor", target: "/v1/audit/events?before=not-a-cursor"},
		{name: "limit above max", target: "/v1/audit/events?limit=101"},
		{name: "limit zero", target: "/v1/audit/events?limit=0"},
		{name: "non-numeric user", target: "/v1/audit/events?userId=abc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAuditor{}

			res, _ := listAuditEvents(t, fake, tt.target)
			if res.StatusCode != http.StatusBadRequest {
				t.Errorf("status = %d, want %d", res.StatusCode, http.StatusBadRequest)
			}
			if fake.lastFilter.Limit != 0 {
				t.Errorf("List was called for invalid input; filter = %+v", fake.lastFilter)
			}
		})
	}
}

func TestListAuditEventTypesMatchesPackage(t *testing.T) {
	t.Parallel()
	c, w := newTestContext(http.MethodGet, "/v1/audit/event-types", "", "1", nil)
	(&Server{}).ListAuditEventTypes(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	var names []string
	if err := json.Unmarshal(w.Body.Bytes(), &names); err != nil {
		t.Fatalf("unable to decode response body %q: %v", w.Body.String(), err)
	}
	if len(names) != len(audit.EventTypes()) {
		t.Errorf("returned %d types, want %d", len(names), len(audit.EventTypes()))
	}
}
