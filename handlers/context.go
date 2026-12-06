package handlers

import (
	"net/http"
	"strconv"

	"avenue/backend/shared"

	"github.com/gin-gonic/gin"
)

// requestUserID returns the authenticated user's id as set by the auth
// middleware. On failure it writes a 500 (the middleware should always have
// set it) and returns ok=false.
func requestUserID(c *gin.Context) (string, bool) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user id", err)
		return "", false
	}
	return userID, true
}

// requestUserIDInt is requestUserID for callers that need the numeric id.
func requestUserIDInt(c *gin.Context) (int64, bool) {
	userID, ok := requestUserID(c)
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(userID, 10, 64)
	if err != nil {
		respond(c, http.StatusInternalServerError, "invalid user id", err)
		return 0, false
	}
	return id, true
}
