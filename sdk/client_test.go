package sdk

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// recordingServer answers every request with 200 + "null" (which decodes into
// either a struct or a slice) and hands the request to check so each test can
// assert on what the SDK actually sent.
func recordingServer(t *testing.T, check func(r *http.Request, body []byte)) (*Client, func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
			http.Error(w, "unreadable body", http.StatusInternalServerError)
			return
		}
		check(r, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("null"))
	}))
	return NewClient(srv.URL), srv.Close
}

func TestUpdatePasswordSendsCurrentPassword(t *testing.T) {
	t.Parallel()
	var gotMethod, gotPath string
	var gotBody UpdatePasswordRequest

	c, done := recordingServer(t, func(r *http.Request, body []byte) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		if err := json.Unmarshal(body, &gotBody); err != nil {
			t.Errorf("decode body: %v", err)
		}
	})
	defer done()

	if _, err := c.UpdatePassword(http.Header{}, "old-password", "new-password"); err != nil {
		t.Fatalf("UpdatePassword: %v", err)
	}

	if gotMethod != http.MethodPatch || gotPath != "/v1/user/password" {
		t.Errorf("request = %s %s, want PATCH /v1/user/password", gotMethod, gotPath)
	}
	if gotBody.CurrentPassword != "old-password" {
		t.Errorf("currentPassword = %q, want %q", gotBody.CurrentPassword, "old-password")
	}
	if gotBody.Password != "new-password" {
		t.Errorf("password = %q, want %q", gotBody.Password, "new-password")
	}
}

func TestNameInPathIsEscaped(t *testing.T) {
	t.Parallel()
	const name = "my file?#100%.txt"
	const wantEscaped = "my%20file%3F%23100%25.txt"

	cases := []struct {
		label string
		call  func(c *Client) error
		want  string
	}{
		{
			label: "UpdateFileName",
			call: func(c *Client) error {
				return c.UpdateFileName(http.Header{}, "file-uuid", name)
			},
			want: "/v1/file/file-uuid/" + wantEscaped,
		},
		{
			label: "UpdateFolderName",
			call: func(c *Client) error {
				return c.UpdateFolderName(http.Header{}, "folder-uuid", name)
			},
			want: "/v1/folder/folder-uuid/" + wantEscaped,
		},
		{
			label: "SearchFiles in folder",
			call: func(c *Client) error {
				_, err := c.SearchFiles(http.Header{}, "folder-uuid", name)
				return err
			},
			want: "/v1/folder/folder-uuid/files/" + wantEscaped,
		},
		{
			label: "SearchFiles in root",
			call: func(c *Client) error {
				_, err := c.SearchFiles(http.Header{}, "", name)
				return err
			},
			want: "/v1/folder/files/" + wantEscaped,
		},
	}

	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			var gotURI string
			c, done := recordingServer(t, func(r *http.Request, _ []byte) {
				gotURI = r.RequestURI
			})
			defer done()

			if err := tc.call(c); err != nil {
				t.Fatalf("%s: %v", tc.label, err)
			}
			if gotURI != tc.want {
				t.Errorf("request URI = %q, want %q", gotURI, tc.want)
			}
		})
	}
}

func TestLoginSendsClientType(t *testing.T) {
	t.Parallel()
	var gotMethod, gotPath, gotBody string
	c, done := recordingServer(t, func(r *http.Request, body []byte) {
		gotMethod, gotPath, gotBody = r.Method, r.URL.Path, string(body)
	})
	defer done()

	req := LoginRequest{Email: "a@example.com", Password: "password1", ClientType: LoginClientTypeMobile}
	if _, err := c.Login(http.Header{}, req); err != nil {
		t.Fatalf("Login: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/login" {
		t.Errorf("request = %s %s, want POST /login", gotMethod, gotPath)
	}
	if want := `"clientType":"mobile"`; !strings.Contains(gotBody, want) {
		t.Errorf("body = %s, want it to contain %s", gotBody, want)
	}
}

func TestAPIErrorMessage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  APIError
		want string
	}{
		{name: "error field preferred", err: APIError{StatusCode: 400, Message: "m", Error_: "e"}, want: "avenue: 400: e"},
		{name: "falls back to message", err: APIError{StatusCode: 404, Message: "not found"}, want: "avenue: 404: not found"},
		{name: "status only", err: APIError{StatusCode: 500}, want: "avenue: 500"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.err.Error(); got != tt.want {
				t.Errorf("Error() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestListOptionsQueryEncoding(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		opts ListOptions
		want string
	}{
		{name: "zero value is empty", want: ""},
		{name: "negative page and limit are omitted", opts: ListOptions{Page: -1, Limit: -10}, want: ""},
		{name: "page only", opts: ListOptions{Page: 3}, want: "page=3"},
		{name: "everything", opts: ListOptions{Page: 2, Limit: 5, Sort: SortDesc, SortBy: SortByDate, Type: FolderItemTypeFolder}, want: "limit=5&page=2&sort=desc&sortBy=date&type=folder"},
		{name: "type is url-encoded", opts: ListOptions{Type: "a b&c"}, want: "type=a+b%26c"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.opts.query(); got != tt.want {
				t.Errorf("query() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHTTPClientDefaultsAndOverride(t *testing.T) {
	t.Parallel()

	if got := NewClient("http://x").httpClient(); got != http.DefaultClient {
		t.Error("expected http.DefaultClient when HTTPClient is nil")
	}
	custom := &http.Client{}
	if got := (&Client{HTTPClient: custom}).httpClient(); got != custom {
		t.Error("expected the configured HTTPClient to be used")
	}
}

func TestRequestStatusHandling(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		status      int
		respBody    string
		wantErrCode int
		wantErrText string
		wantMessage string
	}{
		{name: "200 decodes body", status: 200, respBody: `{"message":"hi"}`, wantMessage: "hi"},
		{name: "204 skips decoding", status: 204},
		{name: "201 is a success", status: 201, respBody: `{"message":"made"}`, wantMessage: "made"},
		{name: "400 decodes error body", status: 400, respBody: `{"message":"bad","error":"nope"}`, wantErrCode: 400, wantErrText: "avenue: 400: nope"},
		{name: "401 with empty body", status: 401, wantErrCode: 401, wantErrText: "avenue: 401"},
		{name: "500 with non-JSON body", status: 500, respBody: "<html>oops</html>", wantErrCode: 500, wantErrText: "avenue: 500: unreadable error response body: invalid character '<' looking for beginning of value"},
		{name: "304 is treated as an error", status: 304, wantErrCode: 304, wantErrText: "avenue: 304"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.respBody)
			}))
			defer srv.Close()

			var out MessageResponse
			err := NewClient(srv.URL).request(http.Header{}, http.MethodGet, "/x", nil, &out)

			if tt.wantErrCode == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if out.Message != tt.wantMessage {
					t.Errorf("message = %q, want %q", out.Message, tt.wantMessage)
				}
				return
			}

			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error = %v (%T), want *APIError", err, err)
			}
			if apiErr.StatusCode != tt.wantErrCode || apiErr.Error() != tt.wantErrText {
				t.Errorf("got status %d / %q, want %d / %q", apiErr.StatusCode, apiErr.Error(), tt.wantErrCode, tt.wantErrText)
			}
		})
	}
}

func TestRequestNilOutIgnoresBody(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "not json at all")
	}))
	defer srv.Close()

	if err := NewClient(srv.URL).request(http.Header{}, http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("expected nil error when out is nil, got %v", err)
	}
}

func TestRequestMalformedSuccessBodyIsError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "{not json")
	}))
	defer srv.Close()

	var out MessageResponse
	if err := NewClient(srv.URL).request(http.Header{}, http.MethodGet, "/x", nil, &out); err == nil {
		t.Fatal("expected a decode error, got nil")
	}
}

func TestRequestSendsHeadersAndBody(t *testing.T) {
	t.Parallel()

	var gotAuth, gotCT, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCT = r.Header.Get("Content-Type")
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		gotBody = string(b)
		_, _ = io.WriteString(w, "{}")
	}))
	defer srv.Close()

	h := http.Header{"Authorization": []string{"Token abc"}}
	var out MessageResponse
	if err := NewClient(srv.URL).request(h, http.MethodPost, "/x", map[string]string{"k": "v"}, &out); err != nil {
		t.Fatalf("request: %v", err)
	}
	if gotAuth != "Token abc" {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Token abc")
	}
	if gotCT != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", gotCT)
	}
	if gotBody != `{"k":"v"}` {
		t.Errorf("body = %q, want %q", gotBody, `{"k":"v"}`)
	}
}

func TestRequestWithoutBodyOmitsContentType(t *testing.T) {
	t.Parallel()

	var gotCT string
	var gotLen int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCT = r.Header.Get("Content-Type")
		gotLen = r.ContentLength
		_, _ = io.WriteString(w, "{}")
	}))
	defer srv.Close()

	var out MessageResponse
	if err := NewClient(srv.URL).request(nil, http.MethodGet, "/x", nil, &out); err != nil {
		t.Fatalf("request: %v", err)
	}
	if gotCT != "" || gotLen != 0 {
		t.Errorf("Content-Type = %q, ContentLength = %d, want empty and 0", gotCT, gotLen)
	}
}

func TestRequestFailureModes(t *testing.T) {
	t.Parallel()

	t.Run("unmarshalable body", func(t *testing.T) {
		t.Parallel()
		err := NewClient("http://127.0.0.1:1").request(nil, http.MethodPost, "/x", make(chan int), nil)
		if err == nil {
			t.Fatal("expected marshal error")
		}
	})

	t.Run("invalid method", func(t *testing.T) {
		t.Parallel()
		if err := NewClient("http://127.0.0.1:1").request(nil, "BAD METHOD", "/x", nil, nil); err == nil {
			t.Fatal("expected request construction error")
		}
	})

	t.Run("unreachable server", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()

		err := NewClient(url).request(nil, http.MethodGet, "/x", nil, nil)
		if err == nil {
			t.Fatal("expected a transport error")
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			t.Errorf("transport failure should not be an *APIError, got %v", err)
		}
	})
}

func TestRawRequest(t *testing.T) {
	t.Parallel()

	t.Run("success returns open body and sets content type", func(t *testing.T) {
		t.Parallel()
		var gotCT, gotAuth, gotBody string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCT = r.Header.Get("Content-Type")
			gotAuth = r.Header.Get("Authorization")
			b, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read request body: %v", err)
			}
			gotBody = string(b)
			_, _ = io.WriteString(w, "raw-bytes")
		}))
		defer srv.Close()

		h := http.Header{"Authorization": []string{"Token t"}}
		resp, err := NewClient(srv.URL).rawRequest(h, http.MethodPut, "/x", strings.NewReader("payload"), "application/octet-stream")
		if err != nil {
			t.Fatalf("rawRequest: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read response body: %v", err)
		}

		if string(got) != "raw-bytes" {
			t.Errorf("response body = %q, want raw-bytes", got)
		}
		if gotCT != "application/octet-stream" || gotAuth != "Token t" || gotBody != "payload" {
			t.Errorf("server saw CT=%q auth=%q body=%q", gotCT, gotAuth, gotBody)
		}
	})

	t.Run("empty content type is not set", func(t *testing.T) {
		t.Parallel()
		var gotCT string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCT = r.Header.Get("Content-Type")
		}))
		defer srv.Close()

		resp, err := NewClient(srv.URL).rawRequest(nil, http.MethodGet, "/x", nil, "")
		if err != nil {
			t.Fatalf("rawRequest: %v", err)
		}
		_ = resp.Body.Close()
		if gotCT != "" {
			t.Errorf("Content-Type = %q, want empty", gotCT)
		}
	})

	t.Run("non-2xx becomes APIError", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"message":"file not found"}`)
		}))
		defer srv.Close()

		resp, err := NewClient(srv.URL).rawRequest(nil, http.MethodGet, "/x", nil, "")
		if resp != nil {
			t.Error("expected nil response on error")
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound || apiErr.Message != "file not found" {
			t.Errorf("err = %v, want 404 APIError with message", err)
		}
	})

	t.Run("invalid method", func(t *testing.T) {
		t.Parallel()
		if _, err := NewClient("http://127.0.0.1:1").rawRequest(nil, "BAD METHOD", "/x", nil, ""); err == nil {
			t.Fatal("expected request construction error")
		}
	})
}

// A 409 caused by name conflicts carries the clashing items, so a client can
// show them and retry with a strategy.
func TestAPIErrorCarriesConflicts(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"message":"name conflict","error":"1 item(s) clash","conflicts":[{"type":"file","id":"f-1","name":"a.txt"}]}`))
	}))
	defer srv.Close()

	_, err := NewClient(srv.URL).BulkMove(http.Header{}, BulkMoveRequest{FileIDs: []string{"f-1"}, Conflict: ConflictFail})

	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("error = %v, want a 409 *APIError", err)
	}
	want := []ConflictItem{{Type: "file", ID: "f-1", Name: "a.txt"}}
	if !reflect.DeepEqual(apiErr.Conflicts, want) {
		t.Fatalf("Conflicts = %+v, want %+v", apiErr.Conflicts, want)
	}
}
