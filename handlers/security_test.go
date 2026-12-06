package handlers

import (
	"strings"
	"testing"
)

func TestSanitizeZipComponent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain name is untouched", in: "report.pdf", want: "report.pdf"},
		{name: "dotfile is untouched", in: ".env", want: ".env"},
		{name: "double dot is neutralized", in: "..", want: "_"},
		{name: "single dot is neutralized", in: ".", want: "_"},
		{name: "empty becomes a placeholder", in: "", want: "_"},
		{name: "slashes are replaced", in: "../../etc/passwd", want: ".._.._etc_passwd"},
		{name: "backslashes are replaced", in: `..\..\evil`, want: ".._.._evil"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := sanitizeZipComponent(tt.in); got != tt.want {
				t.Errorf("sanitizeZipComponent(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestSanitizeZipPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "nested folders are kept", in: "root/sub/deeper", want: "root/sub/deeper"},
		{name: "parent traversal is neutralized", in: "root/../../x", want: "root/_/_/x"},
		{name: "backslashes cannot smuggle separators", in: `root\..\x`, want: "root_.._x"},
		{name: "empty elements are filled", in: "root//x", want: "root/_/x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := sanitizeZipPath(tt.in)
			if got != tt.want {
				t.Errorf("sanitizeZipPath(%q) = %q, want %q", tt.in, got, tt.want)
			}
			for _, part := range strings.Split(got, "/") {
				if part == ".." || part == "." || part == "" {
					t.Errorf("sanitizeZipPath(%q) = %q still has an unsafe element %q", tt.in, got, part)
				}
			}
		})
	}
}

// Not parallel: t.Setenv mutates process environment.
func TestTrustedProxies(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want []string
	}{
		{name: "unset trusts nothing", env: "", want: []string{}},
		{name: "blank entries are dropped", env: " , ,", want: []string{}},
		{name: "entries are trimmed", env: "10.0.0.1, 192.168.0.0/16", want: []string{"10.0.0.1", "192.168.0.0/16"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXIES", tt.env)
			got := trustedProxies()
			if got == nil {
				t.Fatal("trustedProxies() = nil, which gin treats as trust-everything")
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("trustedProxies() = %v, want %v", got, tt.want)
			}
		})
	}
}
