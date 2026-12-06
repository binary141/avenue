package db

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/lib/pq"
)

// applyMigration wraps every migration in its own transaction, so a migration
// that issues BEGIN/COMMIT itself would end that transaction early and fail
// the commit.
func TestEmbeddedMigrationsDoNotManageTransactions(t *testing.T) {
	t.Parallel()

	txStatement := regexp.MustCompile(`(?im)^\s*(begin|commit|rollback)\s*;`)

	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	for _, entry := range entries {
		t.Run(entry.Name(), func(t *testing.T) {
			t.Parallel()
			body, err := migrationFS.ReadFile("migrations/" + entry.Name())
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if m := txStatement.FindString(string(body)); m != "" {
				t.Errorf("migration contains %q; the runner already wraps it in a transaction", strings.TrimSpace(m))
			}
		})
	}
}

// Not parallel: t.Setenv mutates process environment.
func TestRequireEnvUnlessDev(t *testing.T) {
	tests := []struct {
		name    string
		appEnv  string
		value   string
		want    string
		wantErr bool
	}{
		{name: "set value wins in production", appEnv: "production", value: "real", want: "real"},
		{name: "set value wins in dev", appEnv: "dev", value: "real", want: "real"},
		{name: "unset falls back in dev", appEnv: "dev", want: "fallback"},
		{name: "unset is an error in production", appEnv: "production", wantErr: true},
		{name: "unset is an error when APP_ENV is empty", appEnv: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("APP_ENV", tt.appEnv)
			t.Setenv("AVENUE_TEST_CRED", tt.value)

			got, err := requireEnvUnlessDev("AVENUE_TEST_CRED", "fallback")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// Not parallel: t.Setenv mutates process environment.
func TestConnectRefusesDefaultCredentialsOutsideDev(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("DB_USER", "")
	t.Setenv("DB_PASSWORD", "")

	err := Connect()
	if err == nil || !strings.Contains(err.Error(), "DB_USER must be set") {
		t.Fatalf("Connect() err = %v, want a DB_USER must be set error", err)
	}
}

// Not parallel: t.Setenv mutates process environment.
func TestUpsertRootUserRefusesDefaultCredentialsOutsideDev(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("ROOT_USER_EMAIL", "")
	t.Setenv("ROOT_USER_PASSWORD", "")

	err := UpsertRootUser()
	if err == nil || !strings.Contains(err.Error(), "ROOT_USER_EMAIL must be set") {
		t.Fatalf("UpsertRootUser() err = %v, want a ROOT_USER_EMAIL must be set error", err)
	}
}

func TestWrapEmailTaken(t *testing.T) {
	t.Parallel()

	other := errors.New("boom")
	foreignKey := &pq.Error{Code: "23503"}
	tests := []struct {
		name string
		err  error
		want error
	}{
		{name: "nil stays nil", err: nil, want: nil},
		{name: "unique violation becomes ErrEmailTaken", err: &pq.Error{Code: pgUniqueViolation}, want: ErrEmailTaken},
		{name: "other postgres errors pass through", err: foreignKey, want: foreignKey},
		{name: "other errors pass through", err: other, want: other},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := wrapEmailTaken(tt.err)
			if !errors.Is(got, tt.want) && got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}
