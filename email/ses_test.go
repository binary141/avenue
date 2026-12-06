package email

import (
	"strings"
	"testing"
)

// t.Setenv can't be combined with t.Parallel.
func TestNewSESSenderRequiresFrom(t *testing.T) {
	t.Setenv("SES_FROM", "")

	sender, err := NewSESSender()
	if err == nil {
		t.Fatal("err = nil, want an error when SES_FROM is unset")
	}
	if sender != nil {
		t.Errorf("sender = %v, want nil on error", sender)
	}
	if !strings.Contains(err.Error(), "SES_FROM") {
		t.Errorf("err = %q, want it to name SES_FROM", err.Error())
	}
}
