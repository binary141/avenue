package handlers

import (
	"testing"
	"time"

	"github.com/binary141/avenue/db"
)

func TestSessionWindow(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		clientType string
		want       time.Duration
	}{
		{name: "web", clientType: db.ClientTypeWeb, want: SessionRollingWindow},
		{name: "mobile", clientType: db.ClientTypeMobile, want: MobileSessionRollingWindow},
		{name: "web window is 15 minutes", clientType: db.ClientTypeWeb, want: 15 * time.Minute},
		{name: "mobile window is 90 days", clientType: db.ClientTypeMobile, want: 90 * 24 * time.Hour},
		{name: "cli", clientType: db.ClientTypeCLI, want: CLISessionRollingWindow},
		{name: "cli window is 90 days", clientType: db.ClientTypeCLI, want: 90 * 24 * time.Hour},
		// Anything unexpected gets the web window, the shorter of the two.
		{name: "empty falls back to web", clientType: "", want: SessionRollingWindow},
		{name: "unknown falls back to web", clientType: "desktop", want: SessionRollingWindow},
		{name: "match is case sensitive", clientType: "Mobile", want: SessionRollingWindow},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := sessionWindow(tt.clientType); got != tt.want {
				t.Errorf("sessionWindow(%q) = %v, want %v", tt.clientType, got, tt.want)
			}
		})
	}
}
