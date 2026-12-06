package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"avenue/backend/db"
	"avenue/backend/sdk"
	"avenue/backend/shared"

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

// uploadRequest runs handler against a request carrying the given user id in
// its context (omitted when userID is nil) and returns the recorded response.
func uploadRequest(t *testing.T, handler gin.HandlerFunc, method, body string, userID any) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(method, "/v1/upload", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if userID != nil {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), shared.USERCOOKIENAME, userID))
	}
	handler(c)
	return rec
}

// These cases all fail before the handler touches the database, so they run
// without one; paths that need db.* are covered by api-tests.
func TestInitUploadRejectsBeforeDB(t *testing.T) {
	t.Parallel()

	s := &Server{}
	tests := []struct {
		name       string
		userID     any
		body       string
		wantStatus int
	}{
		{name: "no user in context", userID: nil, body: `{"name":"a.txt","size":1}`, wantStatus: http.StatusInternalServerError},
		{name: "non numeric user id", userID: "abc", body: `{"name":"a.txt","size":1}`, wantStatus: http.StatusInternalServerError},
		{name: "malformed json", userID: "1", body: `{`, wantStatus: http.StatusBadRequest},
		{name: "missing name", userID: "1", body: `{"size":1}`, wantStatus: http.StatusBadRequest},
		{name: "empty name", userID: "1", body: `{"name":"","size":1}`, wantStatus: http.StatusBadRequest},
		{name: "missing size", userID: "1", body: `{"name":"a.txt"}`, wantStatus: http.StatusBadRequest},
		{name: "zero size", userID: "1", body: `{"name":"a.txt","size":0}`, wantStatus: http.StatusBadRequest},
		{name: "negative size", userID: "1", body: `{"name":"a.txt","size":-5}`, wantStatus: http.StatusBadRequest},
		{name: "size wrong type", userID: "1", body: `{"name":"a.txt","size":"big"}`, wantStatus: http.StatusBadRequest},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := uploadRequest(t, s.InitUpload, http.MethodPost, tc.body, tc.userID)
			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d (body %s)", rec.Code, tc.wantStatus, rec.Body.String())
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
	users := map[string]any{"no user": nil, "non numeric user": "abc"}

	for hName, handler := range handlers {
		for uName, user := range users {
			t.Run(hName+"/"+uName, func(t *testing.T) {
				t.Parallel()

				rec := uploadRequest(t, handler, http.MethodGet, "", user)
				if rec.Code != http.StatusInternalServerError {
					t.Errorf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
				}
			})
		}
	}
}

// The SDK decodes the handler's JSON into sdk.UploadSessionStatus and
// encodes sdk.InitUploadRequest for the handler to bind, so the wire formats
// must agree.
func TestUploadWireFormatMatchesSDK(t *testing.T) {
	t.Parallel()

	t.Run("response decodes into sdk status", func(t *testing.T) {
		t.Parallel()

		raw, err := json.Marshal(initUploadResponse{UploadID: "up-1", BytesReceived: 42})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var got sdk.UploadSessionStatus
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got.UploadID != "up-1" || got.BytesReceived != 42 {
			t.Errorf("decoded %+v from %s, want up-1 / 42", got, raw)
		}
	})

	t.Run("received ranges omitted when empty", func(t *testing.T) {
		t.Parallel()

		raw, err := json.Marshal(initUploadResponse{UploadID: "up-1"})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(raw), "receivedRanges") {
			t.Errorf("response %s includes receivedRanges, want it omitted when empty", raw)
		}
	})

	t.Run("received ranges serialized with start and end", func(t *testing.T) {
		t.Parallel()

		raw, err := json.Marshal(initUploadResponse{UploadID: "up-1", ReceivedRanges: []db.ChunkRange{{Start: 0, End: 10}}})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		want := `"receivedRanges":[{"start":0,"end":10}]`
		if !strings.Contains(string(raw), want) {
			t.Errorf("response %s missing %s", raw, want)
		}
	})

	t.Run("sdk request binds into handler request", func(t *testing.T) {
		t.Parallel()

		raw, err := json.Marshal(sdk.InitUploadRequest{Name: "a.txt", Size: 7, Parent: "folder"})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var got initUploadRequest
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got != (initUploadRequest{Name: "a.txt", Size: 7, Parent: "folder"}) {
			t.Errorf("decoded %+v from %s", got, raw)
		}
	})
}
