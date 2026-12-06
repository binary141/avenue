package db

import (
	"strings"
	"testing"
	"time"
)

func TestGenerateTokenLengthAndCharset(t *testing.T) {
	t.Parallel()
	for i := 0; i < 100; i++ {
		token, err := generateToken()
		if err != nil {
			t.Fatalf("generateToken() error = %v", err)
		}
		if len(token) != 32 {
			t.Fatalf("generateToken() len = %d, want 32", len(token))
		}
		for _, c := range token {
			if !strings.ContainsRune(charset, c) {
				t.Fatalf("generateToken() produced out-of-charset rune %q in %q", c, token)
			}
		}
	}
}

func TestGenerateTokenIsRandom(t *testing.T) {
	t.Parallel()
	seen := make(map[string]bool)
	for i := 0; i < 50; i++ {
		token, err := generateToken()
		if err != nil {
			t.Fatalf("generateToken() error = %v", err)
		}
		if seen[token] {
			t.Fatalf("generateToken() produced a duplicate token: %q", token)
		}
		seen[token] = true
	}
}

func TestUTCOrNil(t *testing.T) {
	t.Parallel()

	if utcOrNil(nil) != nil {
		t.Fatal("utcOrNil(nil) != nil")
	}

	mst := time.FixedZone("MST", -7*60*60)
	in := time.Date(2026, 1, 2, 15, 0, 0, 0, mst)
	got := utcOrNil(&in)

	if got.Location() != time.UTC {
		t.Errorf("location = %v, want UTC", got.Location())
	}
	if !got.Equal(in) {
		t.Errorf("instant changed: got %v, want %v", got, in)
	}
	if got.Hour() != 22 {
		t.Errorf("hour = %d, want 22 (15:00 MST is 22:00 UTC)", got.Hour())
	}
}
