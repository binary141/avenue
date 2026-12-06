package handlers

import "testing"

func TestComputeUploadLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		quota         int64
		used          int64
		envMax        int64
		wantLimit     int64
		wantOverQuota bool
	}{
		{
			name:          "unlimited quota uses env max",
			quota:         0,
			used:          1_000_000,
			envMax:        500,
			wantLimit:     500,
			wantOverQuota: false,
		},
		{
			name:          "used equal to quota is over quota",
			quota:         100,
			used:          100,
			envMax:        500,
			wantLimit:     0,
			wantOverQuota: true,
		},
		{
			name:          "used beyond quota is over quota",
			quota:         100,
			used:          150,
			envMax:        500,
			wantLimit:     0,
			wantOverQuota: true,
		},
		{
			name:          "remaining quota smaller than env max is clamped",
			quota:         100,
			used:          80,
			envMax:        500,
			wantLimit:     20,
			wantOverQuota: false,
		},
		{
			name:          "env max smaller than remaining quota wins",
			quota:         1000,
			used:          10,
			envMax:        500,
			wantLimit:     500,
			wantOverQuota: false,
		},
		{
			name:          "remaining quota exactly equal to env max",
			quota:         600,
			used:          100,
			envMax:        500,
			wantLimit:     500,
			wantOverQuota: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			limit, overQuota := computeUploadLimit(tt.quota, tt.used, tt.envMax)
			if overQuota != tt.wantOverQuota {
				t.Errorf("overQuota = %v, want %v", overQuota, tt.wantOverQuota)
			}
			if limit != tt.wantLimit {
				t.Errorf("limit = %d, want %d", limit, tt.wantLimit)
			}
		})
	}
}

func TestUniqueZipEntryName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		names []string
		want  []string
	}{
		{
			name:  "first occurrence is unchanged",
			names: []string{"a.txt"},
			want:  []string{"a.txt"},
		},
		{
			name:  "duplicates get an incrementing suffix before the extension",
			names: []string{"a.txt", "a.txt", "a.txt"},
			want:  []string{"a.txt", "a (1).txt", "a (2).txt"},
		},
		{
			name:  "name without extension gets the suffix at the end",
			names: []string{"README", "README"},
			want:  []string{"README", "README (1)"},
		},
		{
			name:  "only the last extension is split off",
			names: []string{"backup.tar.gz", "backup.tar.gz"},
			want:  []string{"backup.tar.gz", "backup.tar (1).gz"},
		},
		{
			name:  "directory paths are preserved",
			names: []string{"docs/a.txt", "docs/a.txt"},
			want:  []string{"docs/a.txt", "docs/a (1).txt"},
		},
		{
			name:  "distinct names do not collide",
			names: []string{"a.txt", "b.txt", "a.txt"},
			want:  []string{"a.txt", "b.txt", "a (1).txt"},
		},
		{
			name:  "dotfile is treated as all extension (current behavior)",
			names: []string{".env", ".env"},
			want:  []string{".env", " (1).env"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			seen := make(map[string]int)
			for i, name := range tt.names {
				if got := uniqueZipEntryName(seen, name); got != tt.want[i] {
					t.Errorf("call %d: uniqueZipEntryName(%q) = %q, want %q", i, name, got, tt.want[i])
				}
			}
		})
	}
}
