package db

import (
	"testing"
)

func TestAccessRole(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		level int
		want  string
	}{
		{name: "owner", level: AccessOwner, want: "owner"},
		{name: "editor", level: AccessEditor, want: "editor"},
		{name: "viewer", level: AccessViewer, want: "viewer"},
		{name: "none has no role", level: AccessNone, want: ""},
		{name: "negative level has no role", level: -1, want: ""},
		{name: "level above owner has no role", level: AccessOwner + 1, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := AccessRole(tt.level); got != tt.want {
				t.Errorf("AccessRole(%d) = %q, want %q", tt.level, got, tt.want)
			}
		})
	}
}

func TestAccessLevelsAreOrdered(t *testing.T) {
	t.Parallel()

	// Callers compare levels with < and >=, so the ordering is load bearing.
	if !(AccessNone < AccessViewer && AccessViewer < AccessEditor && AccessEditor < AccessOwner) {
		t.Fatalf("access levels must be strictly increasing: none=%d viewer=%d editor=%d owner=%d",
			AccessNone, AccessViewer, AccessEditor, AccessOwner)
	}
}

func TestCombineQueries(t *testing.T) {
	t.Parallel()

	const folderQ, fileQ = "FOLDERS", "FILES"

	tests := []struct {
		name           string
		includeFolders bool
		includeFiles   bool
		want           string
	}{
		{name: "both are unioned folders first", includeFolders: true, includeFiles: true, want: "FOLDERS UNION ALL FILES"},
		{name: "folders only", includeFolders: true, want: "FOLDERS"},
		{name: "files only", includeFiles: true, want: "FILES"},
		{name: "neither falls back to files", want: "FILES"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := combineQueries(tt.includeFolders, tt.includeFiles, folderQ, fileQ); got != tt.want {
				t.Errorf("combineQueries() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEscapeLikePattern(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain text unchanged", in: "report", want: "report"},
		{name: "empty", in: "", want: ""},
		{name: "percent is escaped", in: "100%", want: `100\%`},
		{name: "underscore is escaped", in: "a_b", want: `a\_b`},
		{name: "backslash is escaped first", in: `a\b`, want: `a\\b`},
		{name: "all wildcards together", in: `%_\`, want: `\%\_\\`},
		{name: "unicode untouched", in: "résumé", want: "résumé"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := escapeLikePattern(tt.in); got != tt.want {
				t.Errorf("escapeLikePattern(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
