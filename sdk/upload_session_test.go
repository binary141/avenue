package sdk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// testClientFor returns a client bound to srv's own transport. These tests run
// in parallel, and httptest.Server.Close closes idle connections on
// http.DefaultTransport, which would break another test's in-flight request.
func testClientFor(srv *httptest.Server) *Client {
	return &Client{BaseURL: srv.URL, HTTPClient: srv.Client()}
}

// zeroReaderAt is a size-bounded ReaderAt of zero bytes, so multi-chunk
// uploads can be tested without allocating the whole file.
type zeroReaderAt struct{ size int64 }

func (z zeroReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= z.size {
		return 0, io.EOF
	}
	n := int64(len(p))
	if off+n > z.size {
		n = z.size - off
	}
	clear(p[:n])
	if n < int64(len(p)) {
		return int(n), io.EOF
	}
	return int(n), nil
}

func TestUploadSessionRoutes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		call       func(c *Client, h http.Header) error
		wantMethod string
		wantPath   string
		wantBody   string
		respond    int
		respBody   string
		wantErr    int
	}{
		{
			name: "InitUpload with parent",
			call: func(c *Client, h http.Header) error {
				got, err := c.InitUpload(h, InitUploadRequest{Name: "a.txt", Size: 5, Parent: "p1"})
				if err == nil && (got.UploadID != "up-1" || got.BytesReceived != 0) {
					return fmt.Errorf("status = %+v", got)
				}
				return err
			},
			wantMethod: http.MethodPost, wantPath: "/v1/upload",
			wantBody: `{"name":"a.txt","size":5,"parent":"p1"}`,
			respond:  http.StatusCreated, respBody: `{"uploadId":"up-1","bytesReceived":0}`,
		},
		{
			name: "InitUpload at root omits parent",
			call: func(c *Client, h http.Header) error {
				_, err := c.InitUpload(h, InitUploadRequest{Name: "a.txt", Size: 5})
				return err
			},
			wantMethod: http.MethodPost, wantPath: "/v1/upload",
			wantBody: `{"name":"a.txt","size":5}`,
			respond:  http.StatusCreated, respBody: `{"uploadId":"up-1"}`,
		},
		{
			name: "InitUpload surfaces too large",
			call: func(c *Client, h http.Header) error {
				_, err := c.InitUpload(h, InitUploadRequest{Name: "a.txt", Size: 5})
				return err
			},
			wantMethod: http.MethodPost, wantPath: "/v1/upload",
			wantBody: `{"name":"a.txt","size":5}`,
			respond:  http.StatusRequestEntityTooLarge, respBody: `{"error":"file too large"}`,
			wantErr: http.StatusRequestEntityTooLarge,
		},
		{
			name: "GetUploadStatus",
			call: func(c *Client, h http.Header) error {
				got, err := c.GetUploadStatus(h, "up-1")
				if err == nil && got.BytesReceived != 7 {
					return fmt.Errorf("status = %+v", got)
				}
				return err
			},
			wantMethod: http.MethodGet, wantPath: "/v1/upload/up-1",
			respond: http.StatusOK, respBody: `{"uploadId":"up-1","bytesReceived":7}`,
		},
		{
			name: "GetUploadStatus unknown session",
			call: func(c *Client, h http.Header) error {
				_, err := c.GetUploadStatus(h, "nope")
				return err
			},
			wantMethod: http.MethodGet, wantPath: "/v1/upload/nope",
			respond: http.StatusNotFound, respBody: `{"message":"upload session not found"}`,
			wantErr: http.StatusNotFound,
		},
		{
			name: "CompleteUpload returns file",
			call: func(c *Client, h http.Header) error {
				got, err := c.CompleteUpload(h, "up-1")
				if err == nil && (got.UUID != "up-1" || got.FileSize != 5) {
					return fmt.Errorf("file = %+v", got)
				}
				return err
			},
			wantMethod: http.MethodPost, wantPath: "/v1/upload/up-1/complete",
			respond: http.StatusCreated, respBody: `{"uuid":"up-1","file_size":5}`,
		},
		{
			name: "CompleteUpload before all bytes sent",
			call: func(c *Client, h http.Header) error {
				_, err := c.CompleteUpload(h, "up-1")
				return err
			},
			wantMethod: http.MethodPost, wantPath: "/v1/upload/up-1/complete",
			respond: http.StatusConflict, respBody: `{"message":"upload is not complete"}`,
			wantErr: http.StatusConflict,
		},
		{
			name: "CancelUpload",
			call: func(c *Client, h http.Header) error {
				return c.CancelUpload(h, "up-1")
			},
			wantMethod: http.MethodDelete, wantPath: "/v1/upload/up-1",
			respond: http.StatusNoContent,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotMethod, gotPath, gotBody, gotAuth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod, gotPath, gotAuth = r.Method, r.URL.Path, r.Header.Get("Authorization")
				b, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read request body: %v", err)
				}
				gotBody = strings.TrimSpace(string(b))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.respond)
				_, _ = w.Write([]byte(tc.respBody))
			}))
			defer srv.Close()

			err := tc.call(testClientFor(srv), http.Header{"Authorization": []string{"Token abc"}})

			if gotMethod != tc.wantMethod || gotPath != tc.wantPath {
				t.Errorf("request = %s %s, want %s %s", gotMethod, gotPath, tc.wantMethod, tc.wantPath)
			}
			if gotBody != tc.wantBody {
				t.Errorf("body = %q, want %q", gotBody, tc.wantBody)
			}
			if gotAuth != "Token abc" {
				t.Errorf("Authorization = %q, want the caller's header forwarded", gotAuth)
			}
			if tc.wantErr == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.wantErr {
				t.Errorf("err = %v, want *APIError with status %d", err, tc.wantErr)
			}
		})
	}
}

func TestUploadChunkErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		status     int
		body       string
		wantStatus int // expected APIError status, 0 when any non-APIError error is expected
	}{
		{name: "bad request is an APIError", status: http.StatusBadRequest, body: `{"message":"chunk checksum mismatch"}`, wantStatus: http.StatusBadRequest},
		{name: "not found is an APIError", status: http.StatusNotFound, body: `{"message":"upload session not found"}`, wantStatus: http.StatusNotFound},
		{name: "server error with empty body is an APIError", status: http.StatusInternalServerError, body: ``, wantStatus: http.StatusInternalServerError},
		{name: "unreadable success body is a decode error", status: http.StatusOK, body: `not json`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			_, err := testClientFor(srv).UploadChunk(http.Header{}, "up-1", 0, 3, 3, strings.NewReader("abc"))
			if err == nil {
				t.Fatal("UploadChunk returned nil error")
			}
			var apiErr *APIError
			isAPIErr := errors.As(err, &apiErr)
			if tc.wantStatus == 0 && isAPIErr {
				t.Errorf("err = %v, want a non-APIError decode failure", err)
			}
			if tc.wantStatus != 0 && (!isAPIErr || apiErr.StatusCode != tc.wantStatus) {
				t.Errorf("err = %v, want *APIError with status %d", err, tc.wantStatus)
			}
		})
	}
}

func TestUploadChunkRangeHeader(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		start, end int64
		total      int64
		data       string
		want       string
	}{
		{name: "first chunk", start: 0, end: 4, total: 10, data: "abcd", want: "bytes 0-3/10"},
		{name: "middle chunk", start: 4, end: 8, total: 10, data: "efgh", want: "bytes 4-7/10"},
		{name: "final short chunk", start: 8, end: 10, total: 10, data: "ij", want: "bytes 8-9/10"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotRange, gotBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotRange = r.Header.Get("Content-Range")
				b, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read request body: %v", err)
				}
				gotBody = string(b)
				_, _ = w.Write([]byte(`{"uploadId":"up-1","bytesReceived":1}`))
			}))
			defer srv.Close()

			if _, err := testClientFor(srv).UploadChunk(http.Header{}, "up-1", tc.start, tc.end, tc.total, strings.NewReader(tc.data)); err != nil {
				t.Fatalf("UploadChunk: %v", err)
			}
			if gotRange != tc.want {
				t.Errorf("Content-Range = %q, want %q", gotRange, tc.want)
			}
			if gotBody != tc.data {
				t.Errorf("body = %q, want %q (the hash pass must rewind the reader)", gotBody, tc.data)
			}
		})
	}
}

func TestUploadFileChunkedFlow(t *testing.T) {
	t.Parallel()

	const chunk = int64(DefaultUploadChunkSize)

	tests := []struct {
		name       string
		size       int64
		parent     string
		wantRanges []string
	}{
		{name: "empty file sends no chunks", size: 0, wantRanges: nil},
		{name: "single byte", size: 1, wantRanges: []string{"bytes 0-0/1"}},
		{name: "exactly one chunk", size: chunk, wantRanges: []string{fmt.Sprintf("bytes 0-%d/%d", chunk-1, chunk)}},
		{
			name: "one chunk plus one byte", size: chunk + 1, parent: "folder-1",
			wantRanges: []string{
				fmt.Sprintf("bytes 0-%d/%d", chunk-1, chunk+1),
				fmt.Sprintf("bytes %d-%d/%d", chunk, chunk, chunk+1),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var ranges []string
			var initParent string
			var received int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/v1/upload":
					var body InitUploadRequest
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decode init request: %v", err)
					}
					initParent = body.Parent
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"uploadId":"up-1","bytesReceived":0}`))
				case r.Method == http.MethodPut:
					ranges = append(ranges, r.Header.Get("Content-Range"))
					var start, end, total int64
					if _, err := fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &total); err != nil {
						t.Errorf("parse Content-Range %q: %v", r.Header.Get("Content-Range"), err)
					}
					n, err := io.Copy(io.Discard, r.Body)
					if err != nil {
						t.Errorf("read chunk body: %v", err)
					}
					if n != end-start+1 {
						t.Errorf("chunk body is %d bytes, Content-Range says %d", n, end-start+1)
					}
					received = end + 1
					_, _ = fmt.Fprintf(w, `{"uploadId":"up-1","bytesReceived":%d}`, received)
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/complete"):
					w.WriteHeader(http.StatusCreated)
					_, _ = fmt.Fprintf(w, `{"uuid":"up-1","file_size":%d}`, received)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			file, err := testClientFor(srv).UploadFileChunked(http.Header{}, "f.bin", zeroReaderAt{size: tc.size}, tc.size, tc.parent)
			if err != nil {
				t.Fatalf("UploadFileChunked: %v", err)
			}
			if strings.Join(ranges, "|") != strings.Join(tc.wantRanges, "|") {
				t.Errorf("chunk ranges = %v, want %v", ranges, tc.wantRanges)
			}
			if initParent != tc.parent {
				t.Errorf("init parent = %q, want %q", initParent, tc.parent)
			}
			if file.FileSize != tc.size {
				t.Errorf("file size = %d, want %d", file.FileSize, tc.size)
			}
		})
	}
}

// When the server already holds some of the file (a resumed init is not
// possible, but a 409-style reply can advance the offset), UploadFileChunked
// must continue from the reported offset instead of re-sending.
func TestUploadFileChunkedFollowsServerOffset(t *testing.T) {
	t.Parallel()

	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/upload":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uploadId":"up-1","bytesReceived":0}`))
		case r.Method == http.MethodPut:
			ranges = append(ranges, r.Header.Get("Content-Range"))
			// Server jumps straight to the end of the file.
			_, _ = w.Write([]byte(`{"uploadId":"up-1","bytesReceived":10}`))
		default:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"up-1","file_size":10}`))
		}
	}))
	defer srv.Close()

	if _, err := testClientFor(srv).UploadFileChunked(http.Header{}, "f", strings.NewReader("0123456789"), 10, ""); err != nil {
		t.Fatalf("UploadFileChunked: %v", err)
	}
	if len(ranges) != 1 || ranges[0] != "bytes 0-9/10" {
		t.Errorf("ranges = %v, want a single bytes 0-9/10 chunk", ranges)
	}
}

func TestUploadFileChunkedFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		initStatus  int
		chunkStatus int
		chunkBody   string
		wantSteps   []string
		wantAPIErr  int
	}{
		{
			name:       "init rejected stops before any chunk",
			initStatus: http.StatusUnprocessableEntity,
			wantSteps:  []string{"POST /v1/upload"},
			wantAPIErr: http.StatusUnprocessableEntity,
		},
		{
			name:        "chunk error aborts without completing",
			initStatus:  http.StatusCreated,
			chunkStatus: http.StatusBadRequest,
			chunkBody:   `{"message":"chunk checksum mismatch"}`,
			wantSteps:   []string{"POST /v1/upload", "PUT /v1/upload/up-1/chunk"},
			wantAPIErr:  http.StatusBadRequest,
		},
		{
			name:        "chunk that makes no progress aborts without completing",
			initStatus:  http.StatusCreated,
			chunkStatus: http.StatusConflict,
			chunkBody:   `{"uploadId":"up-1","bytesReceived":0}`,
			wantSteps:   []string{"POST /v1/upload", "PUT /v1/upload/up-1/chunk"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var steps []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				steps = append(steps, r.Method+" "+r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodPost && r.URL.Path == "/v1/upload" {
					w.WriteHeader(tc.initStatus)
					_, _ = w.Write([]byte(`{"uploadId":"up-1","bytesReceived":0}`))
					return
				}
				w.WriteHeader(tc.chunkStatus)
				_, _ = w.Write([]byte(tc.chunkBody))
			}))
			defer srv.Close()

			_, err := testClientFor(srv).UploadFileChunked(http.Header{}, "f", strings.NewReader("abc"), 3, "")
			if err == nil {
				t.Fatal("UploadFileChunked returned nil error")
			}
			if strings.Join(steps, "|") != strings.Join(tc.wantSteps, "|") {
				t.Errorf("steps = %v, want %v", steps, tc.wantSteps)
			}
			var apiErr *APIError
			isAPIErr := errors.As(err, &apiErr)
			if tc.wantAPIErr != 0 && (!isAPIErr || apiErr.StatusCode != tc.wantAPIErr) {
				t.Errorf("err = %v, want *APIError with status %d", err, tc.wantAPIErr)
			}
			if tc.wantAPIErr == 0 && isAPIErr {
				t.Errorf("err = %v, want a client-side no-progress error", err)
			}
		})
	}
}
