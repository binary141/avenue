package db

import (
	"slices"
	"testing"

	"github.com/binary141/avenue/sdk"
)

func TestUniqueName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		taken     []string
		input     string
		extension string
		want      string
	}{
		{name: "free name is unchanged", taken: []string{"other.txt"}, input: "a.txt", extension: "txt", want: "a.txt"},
		{name: "suffix goes before the extension", taken: []string{"a.txt"}, input: "a.txt", extension: "txt", want: "a (1).txt"},
		{name: "lowest free suffix", taken: []string{"a.txt", "a (1).txt", "a (3).txt"}, input: "a.txt", extension: "txt", want: "a (2).txt"},
		{name: "folder has no extension", taken: []string{"docs"}, input: "docs", want: "docs (1)"},
		{name: "folder with a dot in its name", taken: []string{"v1.2"}, input: "v1.2", want: "v1.2 (1)"},
		{name: "no extension on a file", taken: []string{"Makefile"}, input: "Makefile", want: "Makefile (1)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			taken := make(siblings)
			for _, n := range tt.taken {
				taken[n] = []int64{1}
			}
			if got := uniqueName(taken, tt.input, tt.extension); got != tt.want {
				t.Errorf("uniqueName(%v, %q, %q) = %q, want %q", tt.taken, tt.input, tt.extension, got, tt.want)
			}
		})
	}
}

func TestResolveName(t *testing.T) {
	t.Parallel()

	existing := func() siblings { return siblings{"a.txt": {7}, "a (1).txt": {8}} }

	tests := []struct {
		name     string
		strategy sdk.ConflictStrategy
		input    string
		want     nameOutcome
	}{
		{name: "free name, any strategy", strategy: sdk.ConflictFail, input: "new.txt", want: nameOutcome{Name: "new.txt"}},
		{name: "default keeps both", strategy: "", input: "a.txt", want: nameOutcome{Name: "a (2).txt"}},
		{name: "keep both", strategy: sdk.ConflictKeepBoth, input: "a.txt", want: nameOutcome{Name: "a (2).txt"}},
		{name: "fail reports the clash", strategy: sdk.ConflictFail, input: "a.txt", want: nameOutcome{Name: "a.txt", Conflict: true}},
		{name: "skip leaves the item out", strategy: sdk.ConflictSkip, input: "a.txt", want: nameOutcome{Name: "a.txt", Skip: true}},
		{name: "replace takes the name and trashes the old item", strategy: sdk.ConflictReplace, input: "a.txt", want: nameOutcome{Name: "a.txt", Replace: []int64{7}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := resolveName(existing(), tt.input, "txt", tt.strategy)
			if got.Name != tt.want.Name || got.Skip != tt.want.Skip || got.Conflict != tt.want.Conflict || !slices.Equal(got.Replace, tt.want.Replace) {
				t.Errorf("resolveName(%q, %q) = %+v, want %+v", tt.input, tt.strategy, got, tt.want)
			}
		})
	}
}

// Items placed earlier in one operation hold their names, so two incoming
// items with the same name never end up sharing it, and a replace never trashes
// an item the same operation just placed.
func TestResolveNameWithinOneOperation(t *testing.T) {
	t.Parallel()

	for _, strategy := range []sdk.ConflictStrategy{sdk.ConflictKeepBoth, sdk.ConflictReplace} {
		t.Run(string(strategy), func(t *testing.T) {
			t.Parallel()
			taken := make(siblings)

			first := resolveName(taken, "a.txt", "txt", strategy)
			second := resolveName(taken, "a.txt", "txt", strategy)

			if first.Name != "a.txt" {
				t.Errorf("first item = %q, want %q", first.Name, "a.txt")
			}
			if second.Name != "a (1).txt" {
				t.Errorf("second item with the same name = %q, want %q", second.Name, "a (1).txt")
			}
			if len(second.Replace) != 0 {
				t.Errorf("second item would trash %v, want nothing: the first one is part of this operation", second.Replace)
			}
		})
	}
}

func TestResolveNameReplaceTakesTheNameOnce(t *testing.T) {
	t.Parallel()

	taken := siblings{"a.txt": {7, 9}} // legacy data can hold duplicate names

	got := resolveName(taken, "a.txt", "txt", sdk.ConflictReplace)

	if got.Name != "a.txt" || !slices.Equal(got.Replace, []int64{7, 9}) {
		t.Fatalf("resolveName = %+v, want name %q replacing both existing items", got, "a.txt")
	}
}
