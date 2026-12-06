package handlers

import (
	"avenue/backend/db"
	"avenue/backend/sdk"
	"avenue/backend/shared"
	"net/http"

	"github.com/gin-gonic/gin"
)

func (s *Server) DashboardInfo(c *gin.Context) {
	serverMax := shared.GetEnvInt64(shared.ENVMAXFILEBYTESIZE, shared.DEFAULTMAXFILESIZE)
	maxFileSize := serverMax

	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err == nil {
		user, err := db.GetUserByIDStr(userID)
		if err == nil && user.Quota > 0 {
			// maxFileSize is the largest single upload allowed, so an over-quota user
			// gets 0, never a negative size. The UI shows how far over they are from
			// their quota and used space.
			maxFileSize, _ = computeUploadLimit(user.Quota, user.SpaceUsed, serverMax)
		}
	}

	c.JSON(http.StatusOK, sdk.V1DashboardResponse{
		MaxFileSize:          maxFileSize,
		UploadChunkSize:      shared.GetEnvInt64(shared.ENVUPLOADCHUNKSIZE, shared.DEFAULTUPLOADCHUNKSIZE),
		FileSharingEnabled:   shared.GetEnvBool(shared.ENVENABLEFILESHARING, false),
		FolderSharingEnabled: shared.GetEnvBool(shared.ENVENABLEFOLDERSHARING, false),
	})
}
