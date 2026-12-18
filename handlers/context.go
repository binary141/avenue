package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/binary141/avenue/shared"

	"github.com/gin-gonic/gin"
)

// errNoUserInContext means the request carries no authenticated user.
var errNoUserInContext = errors.New("no user in request context")

// userIDFailureStatus maps a requestUserIDInt error to a status: 401 when
// there is no authenticated user, 500 when the stored id is malformed.
func userIDFailureStatus(err error) int {
	if errors.Is(err, errNoUserInContext) {
		return http.StatusUnauthorized
	}
	return http.StatusInternalServerError
}

// requestUserIDInt returns the authenticated user's numeric id as set by the
// auth middleware. The handler decides the response for a failure.
func requestUserIDInt(c *gin.Context) (int64, error) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errNoUserInContext, err)
	}

	id, err := strconv.ParseInt(userID, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("unable to parse user id '%s': %w", userID, err)
	}
	return id, nil
}
