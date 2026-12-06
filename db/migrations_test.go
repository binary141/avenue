package db

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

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
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Errorf("migration %q: bad number %q: %v", entry.Name(), m[1], err)
			continue
		}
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
