package handlers

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/binary141/avenue/shared"

	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// newTestContext builds a gin context for a request with a JSON body. A
// non-empty userID is stored on the request context the way the session
// middleware does; an empty one leaves the request unauthenticated. Tests
// that need headers, cookies or a remote address set them on c.Request.
func newTestContext(method, target, body, userID string, params gin.Params) (*gin.Context, *httptest.ResponseRecorder) {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if userID != "" {
		req = req.WithContext(context.WithValue(req.Context(), shared.USERCOOKIENAME, userID))
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req
	c.Params = params
	return c, w
}

// eventually polls cond every poll until it returns true, failing the test
// if it is still false after timeout.
func eventually(t *testing.T, timeout, poll time.Duration, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(poll)
	}
}
