package handlers

import (
	"fmt"
	"strconv"

	"avenue/backend/shared"

	"github.com/gin-gonic/gin"
)

// requestUserIDInt returns the authenticated user's numeric id as set by the
// auth middleware. The handler decides the response for a failure.
func requestUserIDInt(c *gin.Context) (int64, error) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		return 0, fmt.Errorf("unable to get user id from context: %w", err)
	}

	id, err := strconv.ParseInt(userID, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("unable to parse user id '%s': %w", userID, err)
	}
	return id, nil
}
