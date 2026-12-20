package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/binary141/avenue/audit"
	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/sdk"

	"github.com/gin-gonic/gin"
)

// ListAPITokens lists the caller's personal access tokens.
func (s *Server) ListAPITokens(c *gin.Context) {
	userID, err := requestUserIDInt(c)
	if err != nil {
		respond(c, userIDFailureStatus(err), "could not get user id", err)
		return
	}

	tokens, err := db.ListAPITokens(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	c.JSON(http.StatusOK, tokens)
}

// CreateAPIToken creates a personal access token for the caller. The token
// is in the response only this once.
func (s *Server) CreateAPIToken(c *gin.Context) {
	userID, err := requestUserIDInt(c)
	if err != nil {
		respond(c, userIDFailureStatus(err), "could not get user id", err)
		return
	}

	var req sdk.CreateAPITokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "", fmt.Errorf("invalid api token request: %w", err))
		return
	}
	if req.ExpiresAt != nil && !req.ExpiresAt.After(time.Now()) {
		respond(c, http.StatusBadRequest, "", errors.New("expiresAt must be in the future"))
		return
	}

	created, err := db.CreateAPIToken(userID, req.Name, req.ExpiresAt)
	if errors.Is(err, db.ErrTooManyAPITokens) {
		respond(c, http.StatusUnprocessableEntity, "", fmt.Errorf("you already have %d API tokens; revoke one first", sdk.MaxAPITokens))
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	s.recordAudit(c, audit.APITokenCreate, map[string]any{"token_id": created.ID, "name": created.Name})
	c.JSON(http.StatusCreated, created)
}

// RevokeAPIToken deletes one of the caller's personal access tokens.
func (s *Server) RevokeAPIToken(c *gin.Context) {
	userID, err := requestUserIDInt(c)
	if err != nil {
		respond(c, userIDFailureStatus(err), "could not get user id", err)
		return
	}

	var path sdk.APITokenPathRequest
	if err := c.ShouldBindUri(&path); err != nil {
		respond(c, http.StatusBadRequest, "", fmt.Errorf("invalid token id: %w", err))
		return
	}

	revoked, err := db.DeleteAPITokenForUser(path.TokenID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "", errors.New("token not found"))
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	s.recordAudit(c, audit.APITokenRevoke, map[string]any{"token_id": revoked.ID, "name": revoked.Name})
	c.Status(http.StatusNoContent)
}
