package handlers

import (
	"fmt"
	"net/http"

	"github.com/binary141/avenue/db"

	"github.com/gin-gonic/gin"
)

// GetStorage breaks down the storage the caller's drive uses by file type and
// by root folder, and lists its largest files.
func (s *Server) GetStorage(c *gin.Context) {
	userID, err := requestUserIDInt(c)
	if err != nil {
		respond(c, userIDFailureStatus(err), "could not get user id", err)
		return
	}

	user, err := db.GetUserByID(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get user", fmt.Errorf("get storage for user '%d': %w", userID, err))
		return
	}

	summary, err := db.GetStorageSummary(c.Request.Context(), userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "could not get storage usage", err)
		return
	}
	summary.Quota = user.Quota

	c.JSON(http.StatusOK, summary)
}
