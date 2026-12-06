package handlers

import (
	"strings"
	"testing"
)

func TestEmailTemplates(t *testing.T) {
	t.Parallel()

	renderers := map[string]string{
		"user created":    "user_created.html",
		"forgot password": "forgot_password.html",
	}

	tests := []struct {
		name         string
		url          string
		wantContains []string
		wantAbsent   []string
	}{
		{
			name:         "plain https link appears as href and as visible text",
			url:          "https://avenue.example.com/reset-password?token=abc-123",
			wantContains: []string{`href="https://avenue.example.com/reset-password?token=abc-123"`, `>https://avenue.example.com/reset-password?token=abc-123<`},
		},
		{
			name:         "markup in the URL is escaped",
			url:          `https://x.example.com/"><script>alert(1)</script>`,
			wantAbsent:   []string{`<script>alert(1)</script>`},
			wantContains: []string{"&lt;script&gt;"},
		},
		{
			name:       "javascript scheme is neutralised in the href",
			url:        "javascript:alert(1)",
			wantAbsent: []string{`href="javascript:`},
		},
	}

	for name, tmpl := range renderers {
		for _, tt := range tests {
			t.Run(name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				got := renderEmailHTML(tmpl, tt.url)
				if got == "" {
					t.Fatal("rendered HTML is empty")
				}
				for _, want := range tt.wantContains {
					if !strings.Contains(got, want) {
						t.Errorf("output does not contain %q", want)
					}
				}
				for _, absent := range tt.wantAbsent {
					if strings.Contains(got, absent) {
						t.Errorf("output unexpectedly contains %q", absent)
					}
				}
			})
		}
	}
}
