package sdk

import (
	"strings"
	"testing"

	"github.com/gin-gonic/gin/binding"
)

// The handlers bind these structs with gin, so the `binding` tags are the
// server's validation contract. These tests run the same validator gin uses.
func TestRequestBindingTags(t *testing.T) {
	t.Parallel()

	long := func(n int) string { return strings.Repeat("a", n) }
	strPtr := func(s string) *string { return &s }
	int64Ptr := func(n int64) *int64 { return &n }
	names := func(r UpdateProfileRequest) *UpdateProfileRequest { return &r }

	tests := []struct {
		name    string
		req     any
		wantErr bool
	}{
		{name: "login ok", req: &LoginRequest{Email: "a@b.c", Password: "password1"}},
		{name: "login missing email", req: &LoginRequest{Password: "password1"}, wantErr: true},
		{name: "login short email", req: &LoginRequest{Email: "a@b", Password: "password1"}, wantErr: true},
		{name: "login short password", req: &LoginRequest{Email: "a@b.c", Password: "short"}, wantErr: true},
		{name: "login password at max", req: &LoginRequest{Email: "a@b.c", Password: long(128)}},
		{name: "login password over max", req: &LoginRequest{Email: "a@b.c", Password: long(129)}, wantErr: true},

		{name: "register ok", req: &RegisterRequest{Email: "a@b.c", Password: "password1"}},
		{name: "register long first name", req: &RegisterRequest{Email: "a@b.c", Password: "password1", FirstName: long(65)}, wantErr: true},
		{name: "register missing password", req: &RegisterRequest{Email: "a@b.c"}, wantErr: true},

		{name: "create user ok without password", req: &CreateUserRequest{Email: "a@b.c", FirstName: "A", LastName: "B"}},
		{name: "create user short password", req: &CreateUserRequest{Email: "a@b.c", FirstName: "A", LastName: "B", Password: strPtr("short")}, wantErr: true},
		{name: "create user empty first name", req: &CreateUserRequest{Email: "a@b.c", LastName: "B"}, wantErr: true},

		{name: "update profile ok", req: names(UpdateProfileRequest{ID: 1})},
		{name: "update profile with only a first name", req: &UpdateProfileRequest{ID: 1, FirstName: strPtr("A")}},
		{name: "update profile with an empty name", req: &UpdateProfileRequest{ID: 1, FirstName: strPtr("")}},
		{name: "update profile with a too long name", req: &UpdateProfileRequest{ID: 1, LastName: strPtr(long(65))}, wantErr: true},
		{name: "update profile missing id", req: names(UpdateProfileRequest{}), wantErr: true},
		{name: "update profile bad email", req: names(UpdateProfileRequest{ID: 1, Email: strPtr("not-an-email")}), wantErr: true},
		{name: "update profile negative quota", req: names(UpdateProfileRequest{ID: 1, Quota: int64Ptr(-1)}), wantErr: true},
		{name: "update profile zero quota", req: names(UpdateProfileRequest{ID: 1, Quota: int64Ptr(0)})},

		{name: "update password ok", req: &UpdatePasswordRequest{Password: "password1", CurrentPassword: "old"}},
		{name: "update password missing current", req: &UpdatePasswordRequest{Password: "password1"}, wantErr: true},

		{name: "forgot password ok", req: &ForgotPasswordRequest{Email: "a@b.c"}},
		{name: "forgot password empty", req: &ForgotPasswordRequest{}, wantErr: true},

		{name: "reset password ok", req: &ResetPasswordRequest{Token: "t", NewPassword: "password1"}},
		{name: "reset password missing token", req: &ResetPasswordRequest{NewPassword: "password1"}, wantErr: true},
		{name: "reset password short", req: &ResetPasswordRequest{Token: "t", NewPassword: "short"}, wantErr: true},

		{name: "create folder ok", req: &CreateFolderRequest{Name: "docs"}},
		{name: "create folder missing name", req: &CreateFolderRequest{Parent: "p"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := binding.Validator.ValidateStruct(tt.req)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateStruct() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
