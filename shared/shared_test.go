package shared

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/spf13/afero"
)

func TestCheckBlobRootWritable(t *testing.T) {
	t.Parallel()
	t.Run("writable", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		if err := CheckBlobRootWritable(fs); err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
		exists, err := afero.Exists(fs, ".avenue-write-check")
		if err != nil {
			t.Fatalf("afero.Exists: %v", err)
		}
		if exists {
			t.Error("probe file was not removed")
		}
	})

	t.Run("read-only", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewReadOnlyFs(afero.NewMemMapFs())
		if err := CheckBlobRootWritable(fs); err == nil {
			t.Fatal("expected error for read-only filesystem, got nil")
		}
	})
}

func TestParsePagination(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		pageStr    string
		limitStr   string
		wantPage   int
		wantLimit  int
		wantOffset int
	}{
		{
			name:       "valid page and limit",
			pageStr:    "2",
			limitStr:   "10",
			wantPage:   2,
			wantLimit:  10,
			wantOffset: 10,
		},
		{
			name:       "empty page and limit default",
			pageStr:    "",
			limitStr:   "",
			wantPage:   DEFAULTPAGE,
			wantLimit:  DEFAULTPAGELIMIT,
			wantOffset: 0,
		},
		{
			name:       "non-numeric page and limit default",
			pageStr:    "abc",
			limitStr:   "xyz",
			wantPage:   DEFAULTPAGE,
			wantLimit:  DEFAULTPAGELIMIT,
			wantOffset: 0,
		},
		{
			name:       "zero or negative page defaults",
			pageStr:    "0",
			limitStr:   "10",
			wantPage:   DEFAULTPAGE,
			wantLimit:  10,
			wantOffset: 0,
		},
		{
			name:       "negative limit defaults",
			pageStr:    "1",
			limitStr:   "-5",
			wantPage:   1,
			wantLimit:  DEFAULTPAGELIMIT,
			wantOffset: 0,
		},
		{
			name:       "limit above max is clamped",
			pageStr:    "1",
			limitStr:   "1000",
			wantPage:   1,
			wantLimit:  MAXPAGELIMIT,
			wantOffset: 0,
		},
		{
			name:       "offset computed from page and limit",
			pageStr:    "3",
			limitStr:   "25",
			wantPage:   3,
			wantLimit:  25,
			wantOffset: 50,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			page, limit, offset := ParsePagination(tt.pageStr, tt.limitStr)
			if page != tt.wantPage {
				t.Errorf("page = %d, want %d", page, tt.wantPage)
			}
			if limit != tt.wantLimit {
				t.Errorf("limit = %d, want %d", limit, tt.wantLimit)
			}
			if offset != tt.wantOffset {
				t.Errorf("offset = %d, want %d", offset, tt.wantOffset)
			}
		})
	}
}

// The env helper tests use t.Setenv, so they must not run in parallel.

func TestGetEnv(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "unset returns default", value: "", want: "fallback"},
		{name: "set returns value", value: "custom", want: "custom"},
		{name: "whitespace is preserved", value: " x ", want: " x "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AVENUE_TEST_GETENV", tt.value)
			if got := GetEnv("AVENUE_TEST_GETENV", "fallback"); got != tt.want {
				t.Errorf("GetEnv() = %q, want %q", got, tt.want)
			}
		})
	}
}

// Not parallel: t.Setenv mutates process environment.
func TestGetEnvBool(t *testing.T) {
	tests := []struct {
		name       string
		value      string
		defaultVal bool
		want       bool
	}{
		{name: "unset uses default true", value: "", defaultVal: true, want: true},
		{name: "unset uses default false", value: "", defaultVal: false, want: false},
		{name: "true", value: "true", want: true},
		{name: "TRUE", value: "TRUE", want: true},
		{name: "1", value: "1", want: true},
		{name: "false overrides default true", value: "false", defaultVal: true, want: false},
		{name: "0 overrides default true", value: "0", defaultVal: true, want: false},
		{name: "invalid falls back to default true", value: "maybe", defaultVal: true, want: true},
		{name: "invalid falls back to default false", value: "yes", defaultVal: false, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AVENUE_TEST_BOOL", tt.value)
			if got := GetEnvBool("AVENUE_TEST_BOOL", tt.defaultVal); got != tt.want {
				t.Errorf("GetEnvBool(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

// Not parallel: t.Setenv mutates process environment.
func TestGetEnvInt64(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  int64
	}{
		{name: "unset uses default", value: "", want: 42},
		{name: "valid", value: "1000", want: 1000},
		{name: "negative", value: "-5", want: -5},
		{name: "zero is honoured", value: "0", want: 0},
		{name: "beyond int32", value: "9000000000", want: 9000000000},
		{name: "non-numeric uses default", value: "abc", want: 42},
		{name: "float uses default", value: "1.5", want: 42},
		{name: "overflow uses default", value: "99999999999999999999", want: 42},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AVENUE_TEST_INT", tt.value)
			if got := GetEnvInt64("AVENUE_TEST_INT", 42); got != tt.want {
				t.Errorf("GetEnvInt64(%q) = %d, want %d", tt.value, got, tt.want)
			}
		})
	}
}

// Not parallel: t.Setenv mutates process environment.
func TestGetEnvDuration(t *testing.T) {
	tests := []struct {
		name       string
		value      string
		defaultVal time.Duration
		want       time.Duration
	}{
		{name: "unset uses default", value: "", defaultVal: 5 * time.Minute, want: 5 * time.Minute},
		{name: "valid", value: "720h", defaultVal: 5 * time.Minute, want: 720 * time.Hour},
		{name: "compound", value: "1h30m", defaultVal: 5 * time.Minute, want: 90 * time.Minute},
		{name: "invalid uses default", value: "soon", defaultVal: 5 * time.Minute, want: 5 * time.Minute},
		{name: "missing unit uses default", value: "10", defaultVal: 2 * time.Second, want: 2 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AVENUE_TEST_DURATION", tt.value)
			if got := GetEnvDuration("AVENUE_TEST_DURATION", tt.defaultVal); got != tt.want {
				t.Errorf("GetEnvDuration(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestContextGetters(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		ctx     context.Context
		wantUID string
		wantSID string
		wantErr bool
	}{
		{name: "empty context", ctx: context.Background(), wantErr: true},
		{
			name: "both values present",
			ctx: context.WithValue(context.WithValue(context.Background(), USERCOOKIENAME, int64(7)),
				SESSIONCOOKIENAME, "tok"),
			wantUID: "7", wantSID: "tok",
		},
		{
			name:    "plain string key does not collide with typed key",
			ctx:     context.WithValue(context.Background(), "user_id", "7"), //nolint:staticcheck // SA1029: the plain string key is the point of this case
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			uid, uerr := GetUserIDFromContext(tt.ctx)
			sid, serr := GetSessionIDFromContext(tt.ctx)
			if (uerr != nil) != tt.wantErr || (serr != nil) != tt.wantErr {
				t.Fatalf("errors = (%v, %v), wantErr %v", uerr, serr, tt.wantErr)
			}
			if uid != tt.wantUID || sid != tt.wantSID {
				t.Errorf("got (%q, %q), want (%q, %q)", uid, sid, tt.wantUID, tt.wantSID)
			}
		})
	}
}

func TestBlobPath(t *testing.T) {
	t.Parallel()

	const id = "abcd1234-0000-0000-0000-000000000000"
	if got, want := BlobPath(id), "/ab/cd/"+id; got != want {
		t.Errorf("BlobPath() = %q, want %q", got, want)
	}
	if got := BlobPath(ROOTFOLDERID); !strings.HasPrefix(got, "/c3/2a/") {
		t.Errorf("BlobPath(ROOTFOLDERID) = %q, want /c3/2a/ prefix", got)
	}
}

func TestEnsureBlobDir(t *testing.T) {
	t.Parallel()

	t.Run("creates the shard directory", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		if err := EnsureBlobDir(fs, "abcd1234"); err != nil {
			t.Fatalf("EnsureBlobDir: %v", err)
		}
		ok, err := afero.DirExists(fs, "/ab/cd")
		if err != nil {
			t.Fatalf("afero.DirExists: %v", err)
		}
		if !ok {
			t.Error("/ab/cd was not created")
		}
	})

	t.Run("is idempotent", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		for i := 0; i < 2; i++ {
			if err := EnsureBlobDir(fs, "abcd1234"); err != nil {
				t.Fatalf("EnsureBlobDir call %d: %v", i, err)
			}
		}
	})

	t.Run("read-only filesystem errors", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewReadOnlyFs(afero.NewMemMapFs())
		if err := EnsureBlobDir(fs, "abcd1234"); err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("blob path lives inside the ensured directory", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		const id = "abcd1234-xyz"
		if err := EnsureBlobDir(fs, id); err != nil {
			t.Fatal(err)
		}
		if err := afero.WriteFile(fs, BlobPath(id), []byte("x"), 0600); err != nil {
			t.Fatalf("write blob: %v", err)
		}
	})
}

func TestBlobPathShortIDDoesNotPanic(t *testing.T) {
	t.Parallel()

	tests := []struct {
		id   string
		want string
	}{
		{id: "", want: "/__/__/"},
		{id: "a", want: "/a_/__/a"},
		{id: "abc", want: "/ab/c_/abc"},
		{id: "abcd", want: "/ab/cd/abcd"},
	}

	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			t.Parallel()

			if got := BlobPath(tt.id); got != tt.want {
				t.Errorf("BlobPath(%q) = %q, want %q", tt.id, got, tt.want)
			}
			if err := EnsureBlobDir(afero.NewMemMapFs(), tt.id); err != nil {
				t.Errorf("EnsureBlobDir(%q): %v", tt.id, err)
			}
		})
	}
}

func TestGetEnvList(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want []string
	}{
		{name: "unset is empty", env: "", want: []string{}},
		{name: "blank entries are dropped", env: " , ,", want: []string{}},
		{name: "entries are trimmed", env: "10.0.0.1, 192.168.0.0/16", want: []string{"10.0.0.1", "192.168.0.0/16"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AVENUE_TEST_LIST", tt.env)
			got := GetEnvList("AVENUE_TEST_LIST")
			// gin treats a nil trusted-proxy list as "trust everything", so
			// the result must be non-nil even when empty.
			if got == nil {
				t.Fatal("GetEnvList() = nil, want a non-nil slice")
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("GetEnvList() = %v, want %v", got, tt.want)
			}
		})
	}
}
