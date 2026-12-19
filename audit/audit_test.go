package audit

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The validation tests run without a database: every check they cover
// happens before the first query, so a nil DB is never touched.

func TestRecordRejectsUnknownType(t *testing.T) {
	t.Parallel()
	a := New(nil)

	err := a.Record(context.Background(), Event{Type: EventType("file.explode"), UserID: 1})
	if err == nil {
		t.Fatal("Record() with unknown type returned nil error, want error")
	}
	if !strings.Contains(err.Error(), "file.explode") {
		t.Errorf("Record() error = %q, want it to name the bad type", err)
	}
}

func TestRecordRejectsEmptyType(t *testing.T) {
	t.Parallel()
	err := New(nil).Record(context.Background(), Event{UserID: 1})
	if err == nil {
		t.Fatal("Record() with empty type returned nil error, want error")
	}
}

func TestListLimit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		limit   int
		want    int
		wantErr bool
	}{
		{name: "zero uses default", limit: 0, want: DefaultListLimit},
		{name: "within range", limit: 42, want: 42},
		{name: "at max", limit: MaxListLimit, want: MaxListLimit},
		{name: "negative", limit: -1, wantErr: true},
		{name: "above max", limit: MaxListLimit + 1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := listLimit(tt.limit)
			if (err != nil) != tt.wantErr {
				t.Fatalf("listLimit(%d) error = %v, wantErr %v", tt.limit, err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("listLimit(%d) = %d, want %d", tt.limit, got, tt.want)
			}
		})
	}
}

func TestListRejectsBadFilter(t *testing.T) {
	t.Parallel()
	now := time.Now()
	tests := []struct {
		name   string
		filter Filter
	}{
		{name: "unknown type", filter: Filter{Type: EventType("nope")}},
		{name: "to equal from", filter: Filter{From: now, To: now}},
		{name: "to before from", filter: Filter{From: now, To: now.Add(-time.Hour)}},
		{name: "limit above max", filter: Filter{Limit: MaxListLimit + 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(nil).List(context.Background(), tt.filter); err == nil {
				t.Fatalf("List(%+v) returned nil error, want error", tt.filter)
			}
		})
	}
}

// TestEventTypesMatchSeededRows keeps the Go constants and the seed rows in
// the migrations from drifting apart: a constant with no row fails every insert
// of that type on the foreign key. Seeds may be spread over several migrations.
func TestEventTypesMatchSeededRows(t *testing.T) {
	t.Parallel()
	migrations, err := filepath.Glob("../db/migrations/*.sql")
	if err != nil {
		t.Fatalf("list migrations: %v", err)
	}

	var names []string
	for _, path := range migrations {
		migration, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read migration %s: %v", path, err)
		}
		if !strings.Contains(string(migration), "INSERT INTO audit_event_types") {
			continue
		}
		for _, m := range regexp.MustCompile(`\('([a-z_.]+)'\)`).FindAllStringSubmatch(string(migration), -1) {
			names = append(names, m[1])
		}
	}
	if len(names) != len(eventTypes) {
		t.Fatalf("migrations seed %d event types, Go constants define %d", len(names), len(eventTypes))
	}
	for _, et := range eventTypes {
		if !slices.Contains(names, string(et)) {
			t.Errorf("event type %q has no seed row in any migration", et)
		}
	}
}

func TestCursorRoundTrip(t *testing.T) {
	t.Parallel()
	want := Cursor{
		OccurredAt: time.Date(2026, 12, 6, 11, 30, 15, 123456000, time.UTC),
		ID:         9001,
	}

	got, err := DecodeCursor(want.Encode())
	if err != nil {
		t.Fatalf("DecodeCursor(Encode()) error = %v", err)
	}
	if !got.OccurredAt.Equal(want.OccurredAt) || got.ID != want.ID {
		t.Errorf("round trip = %+v, want %+v", got, want)
	}
}

func TestDecodeCursorRejectsBadTokens(t *testing.T) {
	t.Parallel()
	valid := Cursor{OccurredAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ID: 1}
	tests := []struct {
		name  string
		token string
	}{
		{name: "not base64", token: "!!!"},
		{name: "no separator", token: "MjAyNi0wMS0wMVQwMDowMDowMFo"},
		{name: "bad time", token: encodeRaw("yesterday|1")},
		{name: "bad id", token: encodeRaw("2026-01-01T00:00:00Z|abc")},
		{name: "zero id", token: encodeRaw("2026-01-01T00:00:00Z|0")},
		{name: "trailing junk id", token: encodeRaw("2026-01-01T00:00:00Z|1x")},
		{name: "empty", token: ""},
	}
	if _, err := DecodeCursor(valid.Encode()); err != nil {
		t.Fatalf("valid cursor failed to decode: %v", err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := DecodeCursor(tt.token); err == nil {
				t.Errorf("DecodeCursor(%q) error = nil, want error", tt.token)
			}
		})
	}
}

// encodeRaw builds a cursor token from an arbitrary payload, to test how
// DecodeCursor handles payloads Encode would never produce.
func encodeRaw(payload string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(payload))
}
