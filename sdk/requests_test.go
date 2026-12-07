package sdk

import (
	"strings"
	"testing"

	"github.com/gin-gonic/gin/binding"
)

func repeatUUID(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = "11111111-1111-4111-8111-111111111111"
	}
	return ids
}

// The handlers bind these structs with gin, so the `binding` tags are the
// server's validation contract. The table runs the validator gin uses; it
// also stands in for the handler-level "reject before the DB" tests.
func TestRequestBindingTags(t *testing.T) {
	t.Parallel()

	long := func(n int) string { return strings.Repeat("a", n) }
	strPtr := func(s string) *string { return &s }
	int64Ptr := func(n int64) *int64 { return &n }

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

		{name: "create user ok with invite email and no password", req: &CreateUserRequest{Email: "a@b.c", FirstName: "A", LastName: "B", SendEmail: true}},
		{name: "create user without password or invite email", req: &CreateUserRequest{Email: "a@b.c", FirstName: "A", LastName: "B"}, wantErr: true},
		{name: "create user bad email", req: &CreateUserRequest{Email: "not-an-email", FirstName: "A", LastName: "B", SendEmail: true}, wantErr: true},
		{name: "create user short password", req: &CreateUserRequest{Email: "a@b.c", FirstName: "A", LastName: "B", Password: strPtr("short")}, wantErr: true},
		{name: "create user empty first name", req: &CreateUserRequest{Email: "a@b.c", LastName: "B"}, wantErr: true},

		{name: "update profile ok", req: &UpdateProfileRequest{ID: 1}},
		{name: "update profile with only a first name", req: &UpdateProfileRequest{ID: 1, FirstName: strPtr("A")}},
		{name: "update profile with an empty name", req: &UpdateProfileRequest{ID: 1, FirstName: strPtr("")}},
		{name: "update profile with a too long name", req: &UpdateProfileRequest{ID: 1, LastName: strPtr(long(65))}, wantErr: true},
		{name: "update profile missing id", req: &UpdateProfileRequest{}, wantErr: true},
		{name: "update profile bad email", req: &UpdateProfileRequest{ID: 1, Email: strPtr("not-an-email")}, wantErr: true},
		{name: "update profile negative quota", req: &UpdateProfileRequest{ID: 1, Quota: int64Ptr(-1)}, wantErr: true},
		{name: "update profile zero quota", req: &UpdateProfileRequest{ID: 1, Quota: int64Ptr(0)}},
		{name: "update profile short password", req: &UpdateProfileRequest{ID: 1, Password: strPtr("short")}, wantErr: true},

		{name: "update password ok", req: &UpdatePasswordRequest{Password: "password1", CurrentPassword: "old"}},
		{name: "update password missing current", req: &UpdatePasswordRequest{Password: "password1"}, wantErr: true},

		{name: "forgot password ok", req: &ForgotPasswordRequest{Email: "a@b.c"}},
		{name: "forgot password empty", req: &ForgotPasswordRequest{}, wantErr: true},
		{name: "forgot password not an email", req: &ForgotPasswordRequest{Email: "plain"}, wantErr: true},

		{name: "reset password ok", req: &ResetPasswordRequest{Token: "t", NewPassword: "password1"}},
		{name: "reset password missing token", req: &ResetPasswordRequest{NewPassword: "password1"}, wantErr: true},
		{name: "reset password short", req: &ResetPasswordRequest{Token: "t", NewPassword: "short"}, wantErr: true},

		{name: "create folder ok", req: &CreateFolderRequest{Name: "docs"}},
		{name: "create folder missing name", req: &CreateFolderRequest{Parent: "p"}, wantErr: true},
		{name: "create folder with a slash", req: &CreateFolderRequest{Name: "a/b"}, wantErr: true},
		{name: "create folder named ..", req: &CreateFolderRequest{Name: ".."}, wantErr: true},
		{name: "create folder named .", req: &CreateFolderRequest{Name: "."}, wantErr: true},
		{name: "create folder with dots inside", req: &CreateFolderRequest{Name: "a..b"}},

		{name: "share link ok", req: &CreateShareLinkRequest{MaxFileSize: 10}},
		{name: "share link negative max file size", req: &CreateShareLinkRequest{MaxFileSize: -1}, wantErr: true},
		{name: "share link without password", req: &CreateShareLinkRequest{}},
		{name: "share link with minimum password", req: &CreateShareLinkRequest{Password: "abcd"}},
		{name: "share link password too short", req: &CreateShareLinkRequest{Password: "abc"}, wantErr: true},
		{name: "share link password too long", req: &CreateShareLinkRequest{Password: long(129)}, wantErr: true},

		{name: "user share viewer", req: &CreateUserShareRequest{Email: "a@b.c", Role: UserShareRoleViewer}},
		{name: "user share editor", req: &CreateUserShareRequest{Email: "a@b.c", Role: UserShareRoleEditor}},
		{name: "user share owner role", req: &CreateUserShareRequest{Email: "a@b.c", Role: "owner"}, wantErr: true},
		{name: "user share wrong case role", req: &CreateUserShareRequest{Email: "a@b.c", Role: "Viewer"}, wantErr: true},
		{name: "user share missing role", req: &CreateUserShareRequest{Email: "a@b.c"}, wantErr: true},
		{name: "user share missing email", req: &CreateUserShareRequest{Role: UserShareRoleViewer}, wantErr: true},
		{name: "update user share editor", req: &UpdateUserShareRequest{Role: UserShareRoleEditor}},
		{name: "update user share bad role", req: &UpdateUserShareRequest{Role: "viewer,editor"}, wantErr: true},
		{name: "update user share missing role", req: &UpdateUserShareRequest{}, wantErr: true},

		{name: "zip request ok", req: &DownloadFilesZipRequest{FileIDs: []string{"11111111-1111-4111-8111-111111111111"}}},
		{name: "zip request empty", req: &DownloadFilesZipRequest{}, wantErr: true},
		{name: "zip request folder only", req: &DownloadFilesZipRequest{FolderIDs: []string{"11111111-1111-4111-8111-111111111111"}}},
		{name: "zip request non uuid file id", req: &DownloadFilesZipRequest{FileIDs: []string{"nope"}}, wantErr: true},
		{name: "zip request non uuid folder id", req: &DownloadFilesZipRequest{FolderIDs: []string{"nope"}}, wantErr: true},
		{name: "zip request at the id limit", req: &DownloadFilesZipRequest{FileIDs: repeatUUID(MaxZipDownloadIDs)}},
		{name: "zip request over the id limit", req: &DownloadFilesZipRequest{FileIDs: repeatUUID(MaxZipDownloadIDs + 1)}, wantErr: true},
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
