package handlers

import (
	"net/http"

	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/gin-gonic/gin"
)

func (s *Server) DashboardInfo(c *gin.Context) {
	serverMax := shared.GetEnvInt64(shared.ENVMAXFILEBYTESIZE, shared.DEFAULTMAXFILESIZE)
	resp := sdk.V1DashboardResponse{
		MaxFileSize:          serverMax,
		UploadChunkSize:      shared.GetEnvInt64(shared.ENVUPLOADCHUNKSIZE, shared.DEFAULTUPLOADCHUNKSIZE),
		FileSharingEnabled:   shared.GetEnvBool(shared.ENVENABLEFILESHARING, false),
		FolderSharingEnabled: shared.GetEnvBool(shared.ENVENABLEFOLDERSHARING, false),
	}

	// The server-wide settings are still useful without a per-user limit, so
	// a failed lookup is logged and the response falls back to them.
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		logger.Warnf("dashboard: user id not found: %v", err)
		c.JSON(http.StatusOK, resp)
		return
	}

	user, err := db.GetUserByIDStr(userID)
	if err != nil {
		logger.Errorf("dashboard: get user %s: %v", userID, err)
		c.JSON(http.StatusOK, resp)
		return
	}

	if user.Quota > 0 {
		// MaxFileSize is the largest single upload allowed, so an over-quota user
		// gets 0, never a negative size. The UI shows how far over they are from
		// their quota and used space.
		resp.MaxFileSize, _ = computeUploadLimit(user.Quota, user.SpaceUsed, serverMax)
	}

	c.JSON(http.StatusOK, resp)
}
