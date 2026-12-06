package sweeper

import (
	"testing"
	"time"

	"avenue/backend/sdk"
	"avenue/backend/shared"

	"github.com/spf13/afero"
)

// Not parallel: t.Setenv can't be used with t.Parallel.
func TestRetention(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want time.Duration
	}{
		{name: "unset uses 30 day default", env: "", want: 720 * time.Hour},
		{name: "custom duration", env: "36h", want: 36 * time.Hour},
		{name: "short duration", env: "90s", want: 90 * time.Second},
		{name: "invalid value falls back to default", env: "soon", want: 720 * time.Hour},
		{name: "bare number without unit falls back to default", env: "30", want: 720 * time.Hour},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(retentionEnvKey, tc.env)
			if got := Retention(); got != tc.want {
				t.Errorf("Retention() with %s=%q = %v, want %v", retentionEnvKey, tc.env, got, tc.want)
			}
		})
	}
}

func TestRemoveBlob(t *testing.T) {
	t.Parallel()

	const id = "ab12cdef-0000-4000-8000-000000000001"

	tests := []struct {
		name        string
		seed        bool
		wantRemoved bool
	}{
		{name: "existing blob is deleted", seed: true, wantRemoved: true},
		{name: "missing blob is tolerated", seed: false, wantRemoved: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fs := afero.NewMemMapFs()
			other := shared.BlobPath("ab12ffff-0000-4000-8000-000000000002")
			if err := afero.WriteFile(fs, other, []byte("keep"), 0o644); err != nil {
				t.Fatalf("seed other blob: %v", err)
			}
			if tc.seed {
				if err := afero.WriteFile(fs, shared.BlobPath(id), []byte("data"), 0o644); err != nil {
					t.Fatalf("seed blob: %v", err)
				}
			}

			removeBlob(fs, sdk.File{UUID: id})

			exists, err := afero.Exists(fs, shared.BlobPath(id))
			if err != nil {
				t.Fatalf("exists: %v", err)
			}
			if exists == tc.wantRemoved {
				t.Errorf("blob exists = %v after removeBlob, want %v", exists, !tc.wantRemoved)
			}
			if kept, _ := afero.Exists(fs, other); !kept {
				t.Errorf("removeBlob deleted an unrelated blob")
			}
		})
	}
}
