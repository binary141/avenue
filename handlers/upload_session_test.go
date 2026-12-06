package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestParseContentRange(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		header    string
		wantStart int64
		wantEnd   int64
		wantTotal int64
		wantErr   bool
	}{
		{name: "first chunk", header: "bytes 0-9/25", wantStart: 0, wantEnd: 9, wantTotal: 25},
		{name: "last chunk", header: "bytes 20-24/25", wantStart: 20, wantEnd: 24, wantTotal: 25},
		{name: "single byte", header: "bytes 0-0/1", wantStart: 0, wantEnd: 0, wantTotal: 1},
		{name: "large offsets", header: "bytes 4294967296-8589934591/8589934592", wantStart: 4294967296, wantEnd: 8589934591, wantTotal: 8589934592},
		{name: "empty header", header: "", wantErr: true},
		{name: "missing prefix", header: "0-9/25", wantErr: true},
		{name: "wrong unit", header: "items 0-9/25", wantErr: true},
		{name: "prefix without space", header: "bytes0-9/25", wantErr: true},
		{name: "missing total", header: "bytes 0-9", wantErr: true},
		{name: "wildcard total", header: "bytes 0-9/*", wantErr: true},
		{name: "non numeric", header: "bytes a-b/c", wantErr: true},
		{name: "negative start", header: "bytes -1-9/25", wantErr: true},
		{name: "end before start", header: "bytes 10-9/25", wantErr: true},
		{name: "zero total", header: "bytes 0-0/0", wantErr: true},
		{name: "negative total", header: "bytes 0-9/-5", wantErr: true},
		{name: "overflowing number", header: "bytes 0-99999999999999999999/25", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			start, end, total, err := parseContentRange(tc.header)
			if (err != nil) != tc.wantErr {
				t.Fatalf("parseContentRange(%q) err = %v, wantErr %v", tc.header, err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if start != tc.wantStart || end != tc.wantEnd || total != tc.wantTotal {
				t.Errorf("parseContentRange(%q) = (%d, %d, %d), want (%d, %d, %d)",
					tc.header, start, end, total, tc.wantStart, tc.wantEnd, tc.wantTotal)
			}
		})
	}
}

func TestParseChunkChecksum(t *testing.T) {
	t.Parallel()

	sum := sha256.Sum256([]byte("chunk"))
	validHex := hex.EncodeToString(sum[:])

	tests := []struct {
		name    string
		header  string
		want    string
		wantErr bool
	}{
		{name: "valid lowercase digest", header: "sha256:" + validHex, want: validHex},
		{name: "valid uppercase digest", header: "sha256:" + strings.ToUpper(validHex), want: strings.ToUpper(validHex)},
		{name: "empty header", header: "", wantErr: true},
		{name: "missing prefix", header: validHex, wantErr: true},
		{name: "wrong algorithm", header: "md5:" + validHex, wantErr: true},
		{name: "empty digest", header: "sha256:", wantErr: true},
		{name: "too short", header: "sha256:" + validHex[:62], wantErr: true},
		{name: "too long", header: "sha256:" + validHex + "00", wantErr: true},
		{name: "non hex characters", header: "sha256:" + strings.Repeat("z", 64), wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := parseChunkChecksum(tc.header)
			if (err != nil) != tc.wantErr {
				t.Fatalf("parseChunkChecksum(%q) err = %v, wantErr %v", tc.header, err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("parseChunkChecksum(%q) = %q, want %q", tc.header, got, tc.want)
			}
		})
	}
}

// Every handler that takes an existing session goes through loadUploadSession,
// which must refuse a request with no usable user before querying the DB.
func TestLoadUploadSessionRejectsBadUser(t *testing.T) {
	t.Parallel()

	s := &Server{}
	handlers := map[string]gin.HandlerFunc{
		"UploadStatus":   s.UploadStatus,
		"UploadChunk":    s.UploadChunk,
		"CompleteUpload": s.CompleteUpload,
		"CancelUpload":   s.CancelUpload,
	}
	users := map[string]string{"no user": "", "non numeric user": "abc"}

	for hName, handler := range handlers {
		for uName, user := range users {
			t.Run(hName+"/"+uName, func(t *testing.T) {
				t.Parallel()

				c, w := newTestContext(http.MethodGet, "/v1/upload", "", user, nil)
				handler(c)
				if w.Code != http.StatusInternalServerError {
					t.Errorf("status = %d, want %d", w.Code, http.StatusInternalServerError)
				}
			})
		}
	}
}
