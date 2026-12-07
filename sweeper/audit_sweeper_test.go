package sweeper

import "testing"

// Not parallel: t.Setenv can't be used with t.Parallel.
func TestAuditRetentionDays(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want int
	}{
		{name: "unset keeps audit events indefinitely", env: "", want: 0},
		{name: "whole number of days", env: "365", want: 365},
		{name: "one day is the minimum", env: "1", want: 1},
		{name: "zero is not a retention period", env: "0", want: 0},
		{name: "negative is ignored", env: "-7", want: 0},
		{name: "duration syntax is rejected", env: "720h", want: 0},
		{name: "non-numeric is ignored", env: "forever", want: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(auditRetentionEnvKey, tc.env)
			if got := AuditRetentionDays(); got != tc.want {
				t.Errorf("AuditRetentionDays() with %s=%q = %d, want %d", auditRetentionEnvKey, tc.env, got, tc.want)
			}
		})
	}
}
