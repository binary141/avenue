package db

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestGetenv(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "unset returns fallback", value: "", want: "fallback"},
		{name: "set returns value", value: "db.internal", want: "db.internal"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AVENUE_TEST_DB_GETENV", tt.value)
			if got := getenv("AVENUE_TEST_DB_GETENV", "fallback"); got != tt.want {
				t.Errorf("getenv() = %q, want %q", got, tt.want)
			}
		})
	}
}

// RunMigrations applies files in lexical order, so the numeric prefixes must
// be unique, zero-padded to the same width, and contiguous; a gap or a
// duplicate means a migration would be skipped or ordered unexpectedly.
func TestEmbeddedMigrationsAreOrderedAndContiguous(t *testing.T) {
	t.Parallel()

	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("no migrations embedded")
	}

	namePattern := regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)
	for i, entry := range entries {
		m := namePattern.FindStringSubmatch(entry.Name())
		if m == nil {
			t.Errorf("migration %q does not match NNNN_snake_case.sql", entry.Name())
			continue
		}
		n, _ := strconv.Atoi(m[1])
		if want := i + 1; n != want {
			t.Errorf("migration %q has number %d, want %d (gap or duplicate)", entry.Name(), n, want)
		}
	}
}

func TestEmbeddedMigrationsAreNotEmpty(t *testing.T) {
	t.Parallel()

	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	for _, entry := range entries {
		t.Run(entry.Name(), func(t *testing.T) {
			t.Parallel()
			body, err := migrationFS.ReadFile("migrations/" + entry.Name())
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if strings.TrimSpace(string(body)) == "" {
				t.Error("migration file is empty")
			}
		})
	}
}
