package db

import "testing"

func TestEscapeLikePattern(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "plain text unchanged", input: "report", want: "report"},
		{name: "empty", input: "", want: ""},
		{name: "percent escaped", input: "100%", want: `100\%`},
		{name: "underscore escaped", input: "my_file", want: `my\_file`},
		{name: "backslash escaped", input: `a\b`, want: `a\\b`},
		{name: "backslash escaped before wildcard", input: `\%`, want: `\\\%`},
		{name: "all wildcards", input: `%_\`, want: `\%\_\\`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := escapeLikePattern(tt.input); got != tt.want {
				t.Errorf("escapeLikePattern(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}
