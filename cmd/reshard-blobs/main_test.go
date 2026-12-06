package main

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/spf13/afero"
)

func sha(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

// blobExists reports whether path exists in fs, failing the test on a
// filesystem error rather than treating it as "absent".
func blobExists(t *testing.T, fs afero.Fs, path string) bool {
	t.Helper()
	ok, err := afero.Exists(fs, path)
	if err != nil {
		t.Fatalf("Exists(%s): %v", path, err)
	}
	return ok
}

func TestMoveBlob(t *testing.T) {
	t.Parallel()

	const (
		oldPath = "/7/abcd1234"
		newPath = "/ab/cd/abcd1234"
		content = "blob contents"
	)

	t.Run("moves the blob and returns its checksum", func(t *testing.T) {
		t.Parallel()

		fs := afero.NewMemMapFs()
		if err := afero.WriteFile(fs, oldPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}

		got, err := moveBlob(fs, oldPath, newPath, false)
		if err != nil {
			t.Fatalf("moveBlob: %v", err)
		}
		if got != sha(content) {
			t.Errorf("checksum = %q, want %q", got, sha(content))
		}
		data, err := afero.ReadFile(fs, newPath)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", newPath, err)
		}
		if string(data) != content {
			t.Errorf("new blob = %q, want %q", data, content)
		}
		if blobExists(t, fs, oldPath) {
			t.Error("old blob should have been removed")
		}
	})

	t.Run("dry run hashes but touches nothing", func(t *testing.T) {
		t.Parallel()

		fs := afero.NewMemMapFs()
		if err := afero.WriteFile(fs, oldPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}

		got, err := moveBlob(fs, oldPath, newPath, true)
		if err != nil {
			t.Fatalf("moveBlob: %v", err)
		}
		if got != sha(content) {
			t.Errorf("checksum = %q, want %q", got, sha(content))
		}
		if !blobExists(t, fs, oldPath) {
			t.Error("dry run must leave the old blob in place")
		}
		if blobExists(t, fs, newPath) {
			t.Error("dry run must not create the new blob")
		}
	})

	t.Run("empty blob has the empty-input checksum", func(t *testing.T) {
		t.Parallel()

		fs := afero.NewMemMapFs()
		if err := afero.WriteFile(fs, oldPath, nil, 0o644); err != nil {
			t.Fatal(err)
		}

		got, err := moveBlob(fs, oldPath, newPath, false)
		if err != nil {
			t.Fatalf("moveBlob: %v", err)
		}
		if got != sha("") {
			t.Errorf("checksum = %q, want %q", got, sha(""))
		}
	})

	t.Run("missing source is an error", func(t *testing.T) {
		t.Parallel()

		fs := afero.NewMemMapFs()
		if _, err := moveBlob(fs, oldPath, newPath, false); err == nil {
			t.Fatal("expected an error for a missing source blob")
		}
		if blobExists(t, fs, newPath) {
			t.Error("no destination should be created when the source is missing")
		}
	})

	t.Run("read-only filesystem fails and keeps the source", func(t *testing.T) {
		t.Parallel()

		mem := afero.NewMemMapFs()
		if err := afero.WriteFile(mem, oldPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		fs := afero.NewReadOnlyFs(mem)

		if _, err := moveBlob(fs, oldPath, newPath, false); err == nil {
			t.Fatal("expected an error on a read-only filesystem")
		}
		if !blobExists(t, mem, oldPath) {
			t.Error("source blob must survive a failed move")
		}
	})
}

func TestHashBlob(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
	}{
		{name: "regular content", content: "hello world"},
		{name: "empty content", content: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fs := afero.NewMemMapFs()
			if err := afero.WriteFile(fs, "/blob", []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}

			got, err := hashBlob(fs, "/blob")
			if err != nil {
				t.Fatalf("hashBlob: %v", err)
			}
			if got != sha(tt.content) {
				t.Errorf("checksum = %q, want %q", got, sha(tt.content))
			}
		})
	}

	t.Run("missing blob is an error", func(t *testing.T) {
		t.Parallel()

		if _, err := hashBlob(afero.NewMemMapFs(), "/nope"); err == nil {
			t.Fatal("expected an error for a missing blob")
		}
	})
}
