package handlers

import (
	"bytes"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"avenue/backend/db"
	"avenue/backend/email"
	"avenue/backend/logger"
	"avenue/backend/sdk"
	"avenue/backend/shared"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

//go:embed templates/forgot_password.html
var forgotPasswordTmplFS embed.FS

var forgotPasswordTmpl = template.Must(
	template.New("forgot_password.html").ParseFS(forgotPasswordTmplFS, "templates/forgot_password.html"),
)

func forgotPasswordHTML(resetURL string) string {
	var buf bytes.Buffer
	if err := forgotPasswordTmpl.Execute(&buf, resetURL); err != nil {
		return resetURL
	}
	return buf.String()
}

// errPublicBaseURLNotConfigured is returned when no trusted base URL for
// outgoing links is available.
var errPublicBaseURLNotConfigured = errors.New("PUBLIC_BASE_URL is not set and ALLOWED_ORIGINS has no entry to fall back to")

// publicBaseURL returns the trusted origin used to build links in emails.
// It must never come from the request: the Host header is client-controlled,
// so using it would let an attacker get a victim's reset token sent to a
// host they control. PUBLIC_BASE_URL wins; otherwise the first entry of
// ALLOWED_ORIGINS (the frontend origin) is used.
func publicBaseURL() (string, error) {
	if base := strings.TrimRight(strings.TrimSpace(shared.GetEnv("PUBLIC_BASE_URL", "")), "/"); base != "" {
		return base, nil
	}
	if origins := allowedOrigins(); len(origins) > 0 {
		return strings.TrimRight(origins[0], "/"), nil
	}
	return "", errPublicBaseURLNotConfigured
}

func resetPasswordURL(baseURL, token string) string {
	return baseURL + "/reset-password?token=" + token
}

func (s *Server) ForgotPassword(c *gin.Context) {
	var req sdk.ForgotPasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	// Rate limit before touching the DB so the check can't be used to
	// distinguish registered from unregistered emails by timing/behavior.
	// Still returns 204 on limit so the response looks identical either way.
	if !forgotPasswordIPLimiter.allow(c.ClientIP()) || !forgotPasswordEmailLimiter.allow(normalizeEmailKey(req.Email)) {
		c.Status(http.StatusNoContent)
		return
	}

	user, err := db.GetUserByEmail(req.Email)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			logger.Errorf("forgot password lookup: %v", err)
		}
		// Return success regardless so we don't leak which emails are registered.
		c.Status(http.StatusNoContent)
		return
	}

	if !user.CanLogin {
		c.Status(http.StatusNoContent)
		return
	}

	token, err := db.CreatePasswordResetToken(user.ID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", errors.New("could not create reset token"))
		return
	}

	baseURL, err := publicBaseURL()
	if err != nil {
		logger.Errorf("email(forgot password): %v", err)
		c.Status(http.StatusNoContent)
		return
	}
	resetURL := resetPasswordURL(baseURL, token)

	if err := email.Send(email.Message{
		To:      user.Email,
		Subject: "Reset your Avenue password",
		HTML:    forgotPasswordHTML(resetURL),
		Text:    "You requested a password reset for your Avenue account.\n\nClick the link below to set a new password:\n\n" + resetURL + "\n\nThis link expires in 1 hour. If you did not request this, you can safely ignore this email.",
	}); err != nil {
		if !errors.Is(err, email.ErrNotConfigured) {
			logger.Errorf("email(forgot password): %v", err)
		}
	}

	c.Status(http.StatusNoContent)
}

func (s *Server) ResetPassword(c *gin.Context) {
	var req sdk.ResetPasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	userID, err := db.ConsumePasswordResetToken(req.Token)
	if err != nil {
		respond(c, http.StatusBadRequest, "", errors.New("invalid or expired reset token"))
		return
	}

	user, err := db.GetUserByID(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", errors.New("user not found"))
		return
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("hash password: %w", err))
		return
	}

	if err := db.UpdatePassword(userID, string(hashed)); err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("update password: %w", err))
		return
	}

	if err := db.DeleteSessionsForUser(userID); err != nil {
		logger.Errorf("revoke sessions after password reset: %v", err)
	}

	if err := email.Send(email.Message{
		To:      user.Email,
		Subject: "Your password was changed",
		Text:    "Your Avenue account password was just changed via a password reset. If you did not make this change, please contact your administrator immediately.",
	}); err != nil {
		logger.Errorf("email(reset password confirmation): %v", err)
	}

	c.Status(http.StatusNoContent)
}

func (s *Server) AdminSendPasswordReset(c *gin.Context) {
	caller := c.MustGet(adminCallerKey).(sdk.User)

	targetID, err := strconv.ParseInt(c.Param("userID"), 10, 64)
	if err != nil {
		respond(c, http.StatusBadRequest, "", errors.New("invalid user id"))
		return
	}

	target, err := db.GetUserByID(targetID)
	if err != nil {
		respond(c, http.StatusNotFound, "", errors.New("user not found"))
		return
	}

	token, err := db.CreatePasswordResetToken(target.ID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("create reset token: %w", err))
		return
	}

	baseURL, err := publicBaseURL()
	if err != nil {
		respond(c, http.StatusServiceUnavailable, "", fmt.Errorf("build reset link: %w", err))
		return
	}
	resetURL := resetPasswordURL(baseURL, token)

	if err := email.Send(email.Message{
		To:      target.Email,
		Subject: "Reset your Avenue password",
		HTML:    forgotPasswordHTML(resetURL),
		Text:    "An administrator has sent you a password reset for your Avenue account.\n\nClick the link below to set a new password:\n\n" + resetURL + "\n\nThis link expires in 1 hour.",
	}); err != nil {
		if errors.Is(err, email.ErrNotConfigured) {
			respond(c, http.StatusServiceUnavailable, "", errors.New("email is not configured"))
			return
		}
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("send email: %w", err))
		return
	}

	logger.Infof("admin password reset email sent: target=%d by=%d", target.ID, caller.ID)
	c.Status(http.StatusNoContent)
}
