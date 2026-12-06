package handlers

import "testing"

func TestUniqueZipEntryName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		names []string
		want  []string
	}{
		{
			name:  "distinct names are untouched",
			names: []string{"a.txt", "b.txt"},
			want:  []string{"a.txt", "b.txt"},
		},
		{
			name:  "duplicates get a counter before the extension",
			names: []string{"a.txt", "a.txt", "a.txt"},
			want:  []string{"a.txt", "a (1).txt", "a (2).txt"},
		},
		{
			name:  "names without an extension get the counter appended",
			names: []string{"README", "README"},
			want:  []string{"README", "README (1)"},
		},
		{
			name:  "only the last extension is split off",
			names: []string{"archive.tar.gz", "archive.tar.gz"},
			want:  []string{"archive.tar.gz", "archive.tar (1).gz"},
		},
		{
			name:  "dotfiles are not treated as a bare extension",
			names: []string{".env", ".env"},
			want:  []string{".env", ".env (1)"},
		},
		{
			name:  "counters are tracked per name",
			names: []string{"a.txt", "b.txt", "a.txt", "b.txt"},
			want:  []string{"a.txt", "b.txt", "a (1).txt", "b (1).txt"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if len(tt.names) != len(tt.want) {
				t.Fatalf("bad test case: %d names, %d wants", len(tt.names), len(tt.want))
			}
			seen := map[string]int{}
			for i, name := range tt.names {
				if got := uniqueZipEntryName(seen, name); got != tt.want[i] {
					t.Errorf("call %d uniqueZipEntryName(%q) = %q, want %q", i, name, got, tt.want[i])
				}
			}
		})
	}
}
