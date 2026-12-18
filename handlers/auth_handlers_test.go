package handlers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/binary141/avenue/shared"
)

func TestLogoutWithoutSessionClearsCookies(t *testing.T) {
	t.Parallel()

	c, w := newTestContext(http.MethodPost, "/logout", "", "", nil)
	(&Server{}).Logout(c)
	c.Writer.WriteHeaderNow()

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}

	cleared := map[string]bool{}
	for _, ck := range w.Result().Cookies() {
		if ck.Value == "" && ck.MaxAge < 0 {
			cleared[ck.Name] = true
		}
	}
	for _, name := range []string{string(shared.USERCOOKIENAME), string(shared.SESSIONCOOKIENAME)} {
		if !cleared[name] {
			t.Errorf("cookie %q was not cleared", name)
		}
	}
}

// Not parallel: t.Setenv mutates process environment.
func TestLoginMetaReportsRegistrationSetting(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want string
	}{
		{name: "enabled", env: "true", want: `"true"`},
		{name: "disabled", env: "false", want: `"false"`},
		{name: "unset defaults to disabled", env: "", want: `"false"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("REGISTRATION_ENABLED", tt.env)

			c, w := newTestContext(http.MethodGet, "/login-meta", "", "", nil)
			(&Server{}).LoginMeta(c)
			c.Writer.WriteHeaderNow()

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
			}
			if !strings.Contains(w.Body.String(), tt.want) {
				t.Errorf("body = %q, want it to contain %s", w.Body.String(), tt.want)
			}
		})
	}
}
