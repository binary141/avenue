package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/binary141/avenue/sdk"

	"github.com/gin-gonic/gin"
)

func TestContentDispositionAttachmentEscapesQuotes(t *testing.T) {
	t.Parallel()
	got := contentDispositionAttachment(`evil".pdf`)
	want := `attachment; filename="evil\".pdf"`
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestContentDispositionAttachmentStripsCRLF(t *testing.T) {
	t.Parallel()
	got := contentDispositionAttachment("evil\r\nX-Injected: yes")
	if got == "" {
		t.Fatal("expected a non-empty header value")
	}
	for _, c := range got {
		if c == '\r' || c == '\n' {
			t.Fatalf("header value contains raw CR/LF: %q", got)
		}
	}
}

func TestContentDispositionAttachment(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		filename string
		want     string
	}{
		{name: "plain ascii", filename: "report.pdf", want: `attachment; filename=report.pdf`},
		{name: "spaces are quoted", filename: "my report.pdf", want: `attachment; filename="my report.pdf"`},
		{name: "non-ascii is RFC 2231 encoded", filename: "résumé.pdf", want: `attachment; filename*=utf-8''r%C3%A9sum%C3%A9.pdf`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := contentDispositionAttachment(tt.filename); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRespond(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		status      int
		message     string
		err         error
		wantMessage string
		wantError   string
	}{
		{name: "success with message", status: http.StatusOK, message: "OK", wantMessage: "OK"},
		{name: "client error carries message and error", status: http.StatusBadRequest, message: "bad", err: errors.New("boom"), wantMessage: "bad", wantError: "boom"},
		{name: "not found without error", status: http.StatusNotFound, message: "file not found", wantMessage: "file not found"},
		{name: "server error hides internal detail", status: http.StatusInternalServerError, message: "could not save", err: errors.New("db down"), wantMessage: "could not save", wantError: "Internal Server Error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, w := newTestContext(http.MethodGet, "/x", "", "", nil)
			respond(c, tt.status, tt.message, tt.err)

			if w.Code != tt.status {
				t.Errorf("status = %d, want %d", w.Code, tt.status)
			}
			if !c.IsAborted() {
				t.Error("context was not aborted")
			}
			var got sdk.MessageResponse
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode body %q: %v", w.Body.String(), err)
			}
			if got.Message != tt.wantMessage || got.Error != tt.wantError {
				t.Errorf("body = %+v, want message %q error %q", got, tt.wantMessage, tt.wantError)
			}
		})
	}
}

func TestRespondAbortsHandlerChain(t *testing.T) {
	t.Parallel()

	reached := false
	r := gin.New()
	r.GET("/x",
		func(c *gin.Context) { respond(c, http.StatusForbidden, "no", nil) },
		func(c *gin.Context) { reached = true },
	)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))

	if reached {
		t.Error("handler after respond() still ran")
	}
	if w.Code != http.StatusForbidden {
		t.Errorf("status = %d, want %d", w.Code, http.StatusForbidden)
	}
}
