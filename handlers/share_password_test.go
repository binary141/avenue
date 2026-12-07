package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// hashForTest uses bcrypt.MinCost so the tests stay fast. The production hash
// is DefaultCost; checkSharePassword only reads the cost from the hash.
func hashForTest(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	return string(hash)
}

func TestCheckSharePassword(t *testing.T) {
	t.Parallel()

	const correct = "correct-horse"
	hash := hashForTest(t, correct)

	tests := []struct {
		name     string
		hash     string
		password string
		wantErr  error
	}{
		{name: "no password on the link allows any caller", hash: "", password: "", wantErr: nil},
		{name: "no password on the link ignores a supplied one", hash: "", password: "anything", wantErr: nil},
		{name: "protected link without a password", hash: hash, password: "", wantErr: errSharePasswordRequired},
		{name: "protected link with the wrong password", hash: hash, password: "wrong-guess", wantErr: errSharePasswordIncorrect},
		{name: "protected link with the right password", hash: hash, password: correct, wantErr: nil},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// Each subtest gets its own token so limiter state doesn't leak between cases.
			token := fmt.Sprintf("password-test-%d", i)
			err := checkSharePassword(token, tt.hash, tt.password)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("checkSharePassword() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestCheckSharePasswordRateLimit(t *testing.T) {
	t.Parallel()

	const (
		token   = "password-test-ratelimit"
		correct = "correct-horse"
	)
	hash := hashForTest(t, correct)

	for i := range sharePasswordMaxAttempts {
		if err := checkSharePassword(token, hash, "wrong-guess"); !errors.Is(err, errSharePasswordIncorrect) {
			t.Fatalf("attempt %d: error = %v, want %v", i+1, err, errSharePasswordIncorrect)
		}
	}

	// Once the window is full even the correct password is refused, so
	// guessing can't continue by hoping to hit it.
	if err := checkSharePassword(token, hash, correct); !errors.Is(err, errSharePasswordRateLimited) {
		t.Errorf("correct password after the limit: error = %v, want %v", err, errSharePasswordRateLimited)
	}
}

func TestCheckSharePasswordSuccessClearsRateLimit(t *testing.T) {
	t.Parallel()

	const (
		token   = "password-test-clear"
		correct = "correct-horse"
	)
	hash := hashForTest(t, correct)

	// One short of the limit, then a success, which should reset the count.
	for range sharePasswordMaxAttempts - 1 {
		_ = checkSharePassword(token, hash, "wrong-guess")
	}
	if err := checkSharePassword(token, hash, correct); err != nil {
		t.Fatalf("correct password before the limit: %v", err)
	}
	for i := range sharePasswordMaxAttempts {
		if err := checkSharePassword(token, hash, "wrong-guess"); !errors.Is(err, errSharePasswordIncorrect) {
			t.Fatalf("attempt %d after reset: error = %v, want %v", i+1, err, errSharePasswordIncorrect)
		}
	}
}

func TestSharePasswordStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want int
	}{
		{name: "missing password is forbidden, not unauthorized", err: errSharePasswordRequired, want: http.StatusForbidden},
		{name: "wrong password is forbidden", err: errSharePasswordIncorrect, want: http.StatusForbidden},
		{name: "rate limited", err: errSharePasswordRateLimited, want: http.StatusTooManyRequests},
		{name: "unexpected failure is a server error", err: errors.New("bcrypt broke"), want: http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := sharePasswordStatus(tt.err); got != tt.want {
				t.Errorf("sharePasswordStatus(%v) = %d, want %d", tt.err, got, tt.want)
			}
		})
	}
}
