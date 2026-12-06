package sweeper

import (
	"testing"
	"time"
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
