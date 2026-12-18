package handlers

import (
	"bytes"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/email"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

// errPublicBaseURLNotConfigured is returned when no trusted base URL for
// outgoing links is available.
var errPublicBaseURLNotConfigured = errors.New("PUBLIC_BASE_URL is not set and ALLOWED_ORIGINS has no entry to fall back to")

//go:embed templates/*.html
var emailTemplatesFS embed.FS

var emailTemplates = template.Must(template.ParseFS(emailTemplatesFS, "templates/*.html"))

// renderEmailHTML renders the named email template with link. On failure it
// logs and returns "", which sends the email as plain text only.
func renderEmailHTML(name, link string) string {
	var buf bytes.Buffer
	if err := emailTemplates.ExecuteTemplate(&buf, name, link); err != nil {
		logger.Errorf("render email template %s: %v", name, err)
		return ""
	}
	return buf.String()
}

// publicBaseURL returns the trusted origin used to build links in emails.
// It must never come from the request: the Host header is client-controlled,
// so using it would let an attacker get a victim's reset token sent to a
// host they control. PUBLIC_BASE_URL wins; otherwise the first entry of
// ALLOWED_ORIGINS (the frontend origin) is used.
func publicBaseURL() (string, error) {
	if base := strings.TrimRight(strings.TrimSpace(shared.GetEnv("PUBLIC_BASE_URL", "")), "/"); base != "" {
		return base, nil
	}
	if origins := shared.GetEnvList(shared.ENVALLOWEDORIGINS); len(origins) > 0 {
		return strings.TrimRight(origins[0], "/"), nil
	}
	return "", errPublicBaseURLNotConfigured
}

func resetPasswordURL(baseURL, token string) string {
	return baseURL + "/reset-password?token=" + token
}

// ForgotPassword always answers 204 once the request is well formed, whether
// or not the email is registered, and does the lookup, token and email work in
// the background so neither the status nor the timing reveals which accounts
// exist.
func (s *Server) ForgotPassword(c *gin.Context) {
	var req sdk.ForgotPasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	if forgotPasswordIPLimiter.allow(c.ClientIP()) && forgotPasswordEmailLimiter.allow(normalizeEmailKey(req.Email)) {
		go sendForgotPasswordEmail(req.Email)
	}

	c.Status(http.StatusNoContent)
}

// sendForgotPasswordEmail emails userEmail a reset link if it belongs to an
// account that can sign in. It runs in the background, so failures are only
// logged.
func sendForgotPasswordEmail(userEmail string) {
	user, err := db.GetUserByEmail(userEmail)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			logger.Errorf("forgot password lookup: %v", err)
		}
		return
	}

	if !user.CanLogin {
		return
	}

	baseURL, err := publicBaseURL()
	if err != nil {
		logger.Errorf("email(forgot password): %v", err)
		return
	}

	token, err := db.CreatePasswordResetToken(user.ID)
	if err != nil {
		logger.Errorf("email(forgot password): create reset token for user %d: %v", user.ID, err)
		return
	}
	resetURL := resetPasswordURL(baseURL, token)

	if err := email.Send(email.Message{
		To:      user.Email,
		Subject: "Reset your Avenue password",
		HTML:    renderEmailHTML("forgot_password.html", resetURL),
		Text:    "You requested a password reset for your Avenue account.\n\nClick the link below to set a new password:\n\n" + resetURL + "\n\nThis link expires in 1 hour. If you did not request this, you can safely ignore this email.",
	}); err != nil && !errors.Is(err, email.ErrNotConfigured) {
		logger.Errorf("email(forgot password): %v", err)
	}
}

func (s *Server) ResetPassword(c *gin.Context) {
	var req sdk.ResetPasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("hash password: %w", err))
		return
	}

	// The token is only consumed if the password update succeeds too.
	userID, err := db.ResetPasswordWithToken(req.Token, string(hashed))
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusBadRequest, "", errors.New("invalid or expired reset token"))
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("reset password: %w", err))
		return
	}

	if err := db.DeleteSessionsForUser(userID); err != nil {
		logger.Errorf("revoke sessions after password reset: %v", err)
	}

	user, err := db.GetUserByID(userID)
	if err != nil {
		logger.Errorf("email(reset password confirmation): get user %d: %v", userID, err)
		c.Status(http.StatusNoContent)
		return
	}

	if err := email.Send(email.Message{
		To:      user.Email,
		Subject: "Your password was changed",
		Text:    "Your Avenue account password was just changed via a password reset. If you did not make this change, please contact your administrator immediately.",
	}); err != nil && !errors.Is(err, email.ErrNotConfigured) {
		logger.Errorf("email(reset password confirmation): %v", err)
	}

	c.Status(http.StatusNoContent)
}

func (s *Server) AdminSendPasswordReset(c *gin.Context) {
	var path struct {
		UserID int64 `uri:"userID" binding:"required,min=1"`
	}
	if err := c.ShouldBindUri(&path); err != nil {
		respond(c, http.StatusBadRequest, "", fmt.Errorf("invalid user id: %w", err))
		return
	}

	target, err := db.GetUserByID(path.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "", errors.New("user not found"))
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get user: %w", err))
		return
	}

	// Resolved before the token is created so a missing base URL doesn't
	// leave an unusable live token behind.
	baseURL, err := publicBaseURL()
	if err != nil {
		respond(c, http.StatusServiceUnavailable, "", fmt.Errorf("build reset link: %w", err))
		return
	}

	token, err := db.CreatePasswordResetToken(target.ID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("create reset token: %w", err))
		return
	}
	resetURL := resetPasswordURL(baseURL, token)

	if err := email.Send(email.Message{
		To:      target.Email,
		Subject: "Reset your Avenue password",
		HTML:    renderEmailHTML("forgot_password.html", resetURL),
		Text:    "An administrator has sent you a password reset for your Avenue account.\n\nClick the link below to set a new password:\n\n" + resetURL + "\n\nThis link expires in 1 hour.",
	}); err != nil {
		if errors.Is(err, email.ErrNotConfigured) {
			respond(c, http.StatusServiceUnavailable, "", errors.New("email is not configured"))
			return
		}
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("send email: %w", err))
		return
	}

	logger.Infof("admin password reset email sent: target=%d", target.ID)
	c.Status(http.StatusNoContent)
}
