package handlers

import (
	"strings"
	"testing"

	"github.com/gin-gonic/gin/binding"

	"github.com/binary141/avenue/sdk"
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
		{name: "login ok", req: &sdk.LoginRequest{Email: "a@b.c", Password: "password1"}},
		{name: "login missing email", req: &sdk.LoginRequest{Password: "password1"}, wantErr: true},
		{name: "login short email", req: &sdk.LoginRequest{Email: "a@b", Password: "password1"}, wantErr: true},
		{name: "login short password", req: &sdk.LoginRequest{Email: "a@b.c", Password: "short"}, wantErr: true},
		{name: "login password at max", req: &sdk.LoginRequest{Email: "a@b.c", Password: long(128)}},
		{name: "login password over max", req: &sdk.LoginRequest{Email: "a@b.c", Password: long(129)}, wantErr: true},

		{name: "register ok", req: &sdk.RegisterRequest{Email: "a@b.c", Password: "password1"}},
		{name: "register long first name", req: &sdk.RegisterRequest{Email: "a@b.c", Password: "password1", FirstName: long(65)}, wantErr: true},
		{name: "register missing password", req: &sdk.RegisterRequest{Email: "a@b.c"}, wantErr: true},

		{name: "create user ok with invite email and no password", req: &sdk.CreateUserRequest{Email: "a@b.c", FirstName: "A", LastName: "B", SendEmail: true}},
		{name: "create user without password or invite email", req: &sdk.CreateUserRequest{Email: "a@b.c", FirstName: "A", LastName: "B"}, wantErr: true},
		{name: "create user bad email", req: &sdk.CreateUserRequest{Email: "not-an-email", FirstName: "A", LastName: "B", SendEmail: true}, wantErr: true},
		{name: "create user short password", req: &sdk.CreateUserRequest{Email: "a@b.c", FirstName: "A", LastName: "B", Password: strPtr("short")}, wantErr: true},
		{name: "create user empty first name", req: &sdk.CreateUserRequest{Email: "a@b.c", LastName: "B"}, wantErr: true},

		{name: "update profile ok", req: &sdk.UpdateProfileRequest{ID: 1}},
		{name: "update profile with only a first name", req: &sdk.UpdateProfileRequest{ID: 1, FirstName: strPtr("A")}},
		{name: "update profile with an empty name", req: &sdk.UpdateProfileRequest{ID: 1, FirstName: strPtr("")}},
		{name: "update profile with a too long name", req: &sdk.UpdateProfileRequest{ID: 1, LastName: strPtr(long(65))}, wantErr: true},
		{name: "update profile missing id", req: &sdk.UpdateProfileRequest{}, wantErr: true},
		{name: "update profile bad email", req: &sdk.UpdateProfileRequest{ID: 1, Email: strPtr("not-an-email")}, wantErr: true},
		{name: "update profile negative quota", req: &sdk.UpdateProfileRequest{ID: 1, Quota: int64Ptr(-1)}, wantErr: true},
		{name: "update profile zero quota", req: &sdk.UpdateProfileRequest{ID: 1, Quota: int64Ptr(0)}},
		{name: "update profile short password", req: &sdk.UpdateProfileRequest{ID: 1, Password: strPtr("short")}, wantErr: true},

		{name: "update password ok", req: &sdk.UpdatePasswordRequest{Password: "password1", CurrentPassword: "old"}},
		{name: "update password missing current", req: &sdk.UpdatePasswordRequest{Password: "password1"}, wantErr: true},

		{name: "forgot password ok", req: &sdk.ForgotPasswordRequest{Email: "a@b.c"}},
		{name: "forgot password empty", req: &sdk.ForgotPasswordRequest{}, wantErr: true},
		{name: "forgot password not an email", req: &sdk.ForgotPasswordRequest{Email: "plain"}, wantErr: true},

		{name: "reset password ok", req: &sdk.ResetPasswordRequest{Token: "t", NewPassword: "password1"}},
		{name: "reset password missing token", req: &sdk.ResetPasswordRequest{NewPassword: "password1"}, wantErr: true},
		{name: "reset password short", req: &sdk.ResetPasswordRequest{Token: "t", NewPassword: "short"}, wantErr: true},

		{name: "create folder ok", req: &sdk.CreateFolderRequest{Name: "docs"}},
		{name: "create folder missing name", req: &sdk.CreateFolderRequest{Parent: "p"}, wantErr: true},
		{name: "create folder with a slash", req: &sdk.CreateFolderRequest{Name: "a/b"}, wantErr: true},
		{name: "create folder named ..", req: &sdk.CreateFolderRequest{Name: ".."}, wantErr: true},
		{name: "create folder named .", req: &sdk.CreateFolderRequest{Name: "."}, wantErr: true},
		{name: "create folder with dots inside", req: &sdk.CreateFolderRequest{Name: "a..b"}},

		{name: "share link ok", req: &sdk.CreateShareLinkRequest{MaxFileSize: 10}},
		{name: "share link negative max file size", req: &sdk.CreateShareLinkRequest{MaxFileSize: -1}, wantErr: true},
		{name: "share link without password", req: &sdk.CreateShareLinkRequest{}},
		{name: "share link with minimum password", req: &sdk.CreateShareLinkRequest{Password: "abcd"}},
		{name: "share link password too short", req: &sdk.CreateShareLinkRequest{Password: "abc"}, wantErr: true},
		{name: "share link password too long", req: &sdk.CreateShareLinkRequest{Password: long(129)}, wantErr: true},

		{name: "user share viewer", req: &sdk.CreateUserShareRequest{Email: "a@b.c", Role: sdk.UserShareRoleViewer}},
		{name: "user share editor", req: &sdk.CreateUserShareRequest{Email: "a@b.c", Role: sdk.UserShareRoleEditor}},
		{name: "user share owner role", req: &sdk.CreateUserShareRequest{Email: "a@b.c", Role: "owner"}, wantErr: true},
		{name: "user share wrong case role", req: &sdk.CreateUserShareRequest{Email: "a@b.c", Role: "Viewer"}, wantErr: true},
		{name: "user share missing role", req: &sdk.CreateUserShareRequest{Email: "a@b.c"}, wantErr: true},
		{name: "user share missing email", req: &sdk.CreateUserShareRequest{Role: sdk.UserShareRoleViewer}, wantErr: true},
		{name: "update user share editor", req: &sdk.UpdateUserShareRequest{Role: sdk.UserShareRoleEditor}},
		{name: "update user share bad role", req: &sdk.UpdateUserShareRequest{Role: "viewer,editor"}, wantErr: true},
		{name: "update user share missing role", req: &sdk.UpdateUserShareRequest{}, wantErr: true},

		{name: "zip request ok", req: &sdk.DownloadFilesZipRequest{FileIDs: []string{"11111111-1111-4111-8111-111111111111"}}},
		{name: "zip request empty", req: &sdk.DownloadFilesZipRequest{}, wantErr: true},
		{name: "zip request folder only", req: &sdk.DownloadFilesZipRequest{FolderIDs: []string{"11111111-1111-4111-8111-111111111111"}}},
		{name: "zip request non uuid file id", req: &sdk.DownloadFilesZipRequest{FileIDs: []string{"nope"}}, wantErr: true},
		{name: "zip request non uuid folder id", req: &sdk.DownloadFilesZipRequest{FolderIDs: []string{"nope"}}, wantErr: true},
		{name: "zip request at the id limit", req: &sdk.DownloadFilesZipRequest{FileIDs: repeatUUID(sdk.MaxZipDownloadIDs)}},
		{name: "zip request over the id limit", req: &sdk.DownloadFilesZipRequest{FileIDs: repeatUUID(sdk.MaxZipDownloadIDs + 1)}, wantErr: true},

		{name: "move request with a strategy", req: &sdk.BulkMoveRequest{Conflict: sdk.ConflictSkip}},
		{name: "move request with an unknown strategy", req: &sdk.BulkMoveRequest{Conflict: "overwrite"}, wantErr: true},
		{name: "move file request with a strategy", req: &sdk.MoveFileRequest{Conflict: sdk.ConflictReplace}},
		{name: "move file request with an unknown strategy", req: &sdk.MoveFileRequest{Conflict: "overwrite"}, wantErr: true},
		{name: "init upload with replace", req: &sdk.InitUploadRequest{Name: "a", Size: 1, Conflict: sdk.ConflictReplace}},
		{name: "init upload can't skip", req: &sdk.InitUploadRequest{Name: "a", Size: 1, Conflict: sdk.ConflictSkip}, wantErr: true},
		{name: "upload query with fail", req: &sdk.UploadFileQuery{Conflict: sdk.ConflictFail}},
		{name: "upload query can't skip", req: &sdk.UploadFileQuery{Conflict: sdk.ConflictSkip}, wantErr: true},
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
