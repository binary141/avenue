package handlers

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strconv"

	"avenue/backend/db"
	"avenue/backend/email"
	"avenue/backend/logger"
	"avenue/backend/sdk"
	"avenue/backend/shared"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

//go:embed templates/user_created.html
var userCreatedTmplFS embed.FS

var userCreatedTmpl = template.Must(
	template.New("user_created.html").ParseFS(userCreatedTmplFS, "templates/user_created.html"),
)

func userCreatedHTML(setPasswordURL string) string {
	var buf bytes.Buffer
	if err := userCreatedTmpl.Execute(&buf, setPasswordURL); err != nil {
		return setPasswordURL
	}
	return buf.String()
}

func (s *Server) LoginMeta(c *gin.Context) {
	// The wire format stays a "true"/"false" string for existing clients.
	enabled := shared.GetEnvBool("REGISTRATION_ENABLED", false)
	c.JSON(http.StatusOK, sdk.V1LoginMetaResponse{RegistrationEnabled: strconv.FormatBool(enabled)})
}

// Login signs in a web client. The session is also set in cookies, which the
// browser sends back on later requests.
func (s *Server) Login(c *gin.Context) {
	s.login(c, db.ClientTypeWeb)
}

// LoginMobile signs in the mobile app. It returns the same body as Login but
// creates a mobile session, which lasts MobileSessionRollingWindow. The app
// sends the session ID back as an Authorization header, so no cookies are set.
func (s *Server) LoginMobile(c *gin.Context) {
	s.login(c, db.ClientTypeMobile)
}

func (s *Server) login(c *gin.Context, clientType string) {
	var req sdk.LoginRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	emailKey := normalizeEmailKey(req.Email)
	if !loginIPLimiter.allow(c.ClientIP()) || !loginEmailLimiter.allow(emailKey) {
		c.Status(http.StatusTooManyRequests)
		return
	}

	u, err := s.authorize(req.Email, req.Password)
	if err != nil {
		c.Status(http.StatusUnauthorized)
		return
	}

	loginEmailLimiter.reset(emailKey)

	window := sessionWindow(clientType)
	session, err := db.CreateSession(u.ID, c.Request.UserAgent(), c.ClientIP(), clientType, window)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("create session: %w", err))
		return
	}

	if clientType == db.ClientTypeWeb {
		maxAge := int(window.Seconds())
		c.SetCookie(string(shared.USERCOOKIENAME), fmt.Sprintf("%d", u.ID), maxAge, "/", COOKIEDOMAIN, COOKIESECURE, true)
		c.SetCookie(string(shared.SESSIONCOOKIENAME), session.SessionID, maxAge, "/", COOKIEDOMAIN, COOKIESECURE, true)
	}

	c.JSON(http.StatusOK, sdk.V1LoginResponse{
		Message:   "OK",
		UserID:    u.ID,
		SessionID: session.SessionID,
		UserData:  u,
	})
}

func (s *Server) authorize(email, password string) (sdk.User, error) {
	user, err := db.GetUserByEmail(email)
	if err != nil {
		return user, err
	}

	logger.Debugf("user password hash: %s", user.Password)

	err = bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(password))
	if err != nil {
		return sdk.User{}, err
	}

	return user, nil
}

func (s *Server) Logout(c *gin.Context) {
	c.SetCookie(string(shared.USERCOOKIENAME), "", -1, "/", COOKIEDOMAIN, COOKIESECURE, true)
	c.SetCookie(string(shared.SESSIONCOOKIENAME), "", -1, "/", COOKIEDOMAIN, COOKIESECURE, true)

	// sessionCheck (required by the secured route this handler is mounted on)
	// authenticates via the Authorization header, not the ambient cookie, so
	// logging out can't be triggered cross-site.
	sessID, err := shared.GetSessionIDFromContext(c.Request.Context())
	if err != nil {
		c.Status(http.StatusOK)
		return
	}

	if err = db.DeleteSession(sessID); err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("delete session: %w", err))
		return
	}

	respond(c, http.StatusOK, "OK", nil)
}

func (s *Server) Register(c *gin.Context) {
	if !shared.GetEnvBool("REGISTRATION_ENABLED", false) {
		respond(c, http.StatusBadRequest, "", errors.New("registration is not enabled"))
		return
	}

	var req sdk.RegisterRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	if !shared.IsValidEmail(req.Email) {
		respond(c, http.StatusBadRequest, "", errors.New("email is not valid"))
		return
	}

	isUnique, err := db.IsUniqueEmail(req.Email)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if !isUnique {
		respond(c, http.StatusConflict, "", errors.New("email already exists"))
		return
	}

	hashedPass, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("hash password: %w", err))
		return
	}

	isAdmin := false
	u, err := db.CreateUser(req.Email, string(hashedPass), req.FirstName, req.LastName, isAdmin)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("create user: %w", err))
		return
	}

	go func(userEmail string) {
		if err := email.Send(email.Message{
			To:      userEmail,
			Subject: "Welcome to Avenue",
			Text:    "Your Avenue account has been created. You can now log in at any time.",
		}); err != nil && !errors.Is(err, email.ErrNotConfigured) {
			logger.Errorf("email(register): %v", err)
		}
	}(u.Email)

	c.JSON(http.StatusCreated, u)
}

// requireAdmin fetches the authenticated caller and confirms they're an
// admin. On failure it writes the appropriate response and returns ok=false.
func requireAdmin(c *gin.Context) (sdk.User, bool) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusForbidden, "", fmt.Errorf("user id not found: %w", err))
		return sdk.User{}, false
	}

	u, err := db.GetUserByIDStr(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get user: %w", err))
		return sdk.User{}, false
	}

	if !u.IsAdmin {
		respond(c, http.StatusUnauthorized, "", errors.New("you are not an admin"))
		return sdk.User{}, false
	}

	return u, true
}

func (s *Server) CreateUser(c *gin.Context) {
	_, ok := requireAdmin(c)
	if !ok {
		return
	}

	var req sdk.CreateUserRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	if !req.SendEmail && req.Password == nil {
		respond(c, http.StatusBadRequest, "", errors.New("password is required when not sending an invite email"))
		return
	}

	isUnique, err := db.IsUniqueEmail(req.Email)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if !isUnique {
		respond(c, http.StatusConflict, "", errors.New("email already exists"))
		return
	}

	// When sending an invite email the admin doesn't set a password — generate a
	// random placeholder that the user will replace via the set-password link.
	password := ""
	if req.Password != nil {
		password = *req.Password
	} else {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			respond(c, http.StatusInternalServerError, "", fmt.Errorf("generate password: %w", err))
			return
		}
		password = hex.EncodeToString(b)
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("hash password: %w", err))
		return
	}

	nu, err := db.CreateUser(req.Email, string(hashed), req.FirstName, req.LastName, req.IsAdmin)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("create user: %w", err))
		return
	}

	logger.Infof("new user created: id=%d email=%s", nu.ID, nu.Email)

	if req.SendEmail {
		// Capture request fields before entering the goroutine — gin may recycle the context.
		scheme := "https"
		if c.Request.TLS == nil {
			scheme = "http"
		}
		host := c.Request.Host
		go func(userID int64, userEmail, scheme, host string) {
			token, err := db.CreatePasswordResetToken(userID)
			if err != nil {
				logger.Errorf("email(user created): create reset token: %v", err)
				return
			}
			setPasswordURL := scheme + "://" + host + "/reset-password?token=" + token
			if err := email.Send(email.Message{
				To:      userEmail,
				Subject: "Your Avenue account has been created",
				HTML:    userCreatedHTML(setPasswordURL),
				Text:    "An administrator has created an Avenue account for you.\n\nClick the link below to set your password:\n\n" + setPasswordURL + "\n\nThis link expires in 1 hour.",
			}); err != nil && !errors.Is(err, email.ErrNotConfigured) {
				logger.Errorf("email(user created): %v", err)
			}
		}(nu.ID, nu.Email, scheme, host)
	}

	// todo allow pagination
	us, err := db.GetUsers()
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("list users: %w", err))
		return
	}

	c.JSON(http.StatusOK, us)
}

func (s *Server) GetUsers(c *gin.Context) {
	_, ok := requireAdmin(c)
	if !ok {
		return
	}

	// todo allow pagination
	us, err := db.GetUsers()
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("list users: %w", err))
		return
	}

	c.JSON(http.StatusOK, us)
}

func (s *Server) GetProfile(c *gin.Context) {
	ctx := c.Request.Context()
	userID, err := shared.GetUserIDFromContext(ctx)
	if err != nil {
		respond(c, http.StatusBadRequest, "", fmt.Errorf("user id not found: %w", err))
		return
	}

	u, err := db.GetUserByIDStr(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get user: %w", err))
		return
	}

	c.JSON(http.StatusOK, u)
}

// validateProfileUpdate checks the authorization/validation rules for a
// profile update against already-fetched state: whether the caller may edit
// this target, whether the new email conflicts with another account, whether
// a current password was supplied when required, and whether demoting an
// admin would leave the app with none. It does not verify the current
// password's hash — that still requires bcrypt and the target's stored hash,
// so it stays in the handler.
func validateProfileUpdate(callerID string, callerIsAdmin bool, req sdk.UpdateProfileRequest, emailConflict bool, hasOtherAdmins bool) error {
	targetID := fmt.Sprintf("%d", req.ID)

	if targetID != callerID && !callerIsAdmin {
		return errors.New("only admin users can edit another user's information")
	}

	if req.Email != nil && emailConflict {
		return errors.New("email already exists")
	}

	if req.Password != nil && targetID == callerID {
		if req.CurrentPassword == nil || *req.CurrentPassword == "" {
			return errors.New("current password is required")
		}
	}

	if req.IsAdmin != nil && callerIsAdmin && !hasOtherAdmins && !*req.IsAdmin {
		return errors.New("application requires at least one admin user")
	}

	return nil
}

func (s *Server) UpdateProfile(c *gin.Context) {
	ctx := c.Request.Context()
	userID, err := shared.GetUserIDFromContext(ctx)
	if err != nil {
		respond(c, http.StatusBadRequest, "", errors.New("user id not found"))
		return
	}

	var req sdk.UpdateProfileRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	u, err := db.GetUserByIDStr(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get user: %w", err))
		return
	}

	updatingUser, err := db.GetUserByID(req.ID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get target user: %w", err))
		return
	}

	var emailConflict bool
	if req.Email != nil && *req.Email != updatingUser.Email {
		isUnique, err := db.IsUniqueEmail(*req.Email)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", err)
			return
		}
		emailConflict = !isUnique
	}

	var hasOtherAdmins bool
	if req.IsAdmin != nil && u.IsAdmin {
		hasOtherAdmins, err = db.HasOtherAdmins(updatingUser)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", fmt.Errorf("check for other admins: %w", err))
			return
		}
	}

	if err := validateProfileUpdate(userID, u.IsAdmin, req, emailConflict, hasOtherAdmins); err != nil {
		status := http.StatusBadRequest
		if err.Error() == "email already exists" {
			status = http.StatusConflict
		}
		respond(c, status, "", err)
		return
	}

	if req.Email != nil {
		updatingUser.Email = *req.Email
	}

	if req.FirstName != nil {
		updatingUser.FirstName = *req.FirstName
	}

	if req.LastName != nil {
		updatingUser.LastName = *req.LastName
	}

	if req.Password != nil {
		// Only require the current password when users change their own password;
		// admins resetting another user's password don't know it and shouldn't need to.
		if fmt.Sprintf("%d", req.ID) == userID {
			if err := bcrypt.CompareHashAndPassword([]byte(updatingUser.Password), []byte(*req.CurrentPassword)); err != nil {
				respond(c, http.StatusUnauthorized, "", errors.New("current password is incorrect"))
				return
			}
		}

		hashed, err := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", fmt.Errorf("hash password: %w", err))
			return
		}
		updatingUser.Password = string(hashed)
	}

	if req.IsAdmin != nil && u.IsAdmin {
		updatingUser.IsAdmin = *req.IsAdmin
	}

	if req.Quota != nil && u.IsAdmin {
		updatingUser.Quota = *req.Quota
	}

	updatingUser, err = db.UpdateUser(updatingUser)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("update user: %w", err))
		return
	}

	c.JSON(http.StatusOK, updatingUser)
}

func (s *Server) UpdatePassword(c *gin.Context) {
	ctx := c.Request.Context()
	userID, err := shared.GetUserIDFromContext(ctx)
	if err != nil {
		respond(c, http.StatusBadRequest, "", errors.New("user id not found"))
		return
	}

	var req sdk.UpdatePasswordRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	u, err := db.GetUserByIDStr(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get user: %w", err))
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(req.CurrentPassword)); err != nil {
		respond(c, http.StatusUnauthorized, "", errors.New("current password is incorrect"))
		return
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("hash password: %w", err))
		return
	}
	u.Password = string(hashed)

	u, err = db.UpdateUser(u)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("update password: %w", err))
		return
	}

	if currentSessionID, err := shared.GetSessionIDFromContext(ctx); err == nil {
		if err := db.DeleteOtherSessions(u.ID, currentSessionID); err != nil {
			logger.Errorf("revoke other sessions after password change: %v", err)
		}
	}

	c.JSON(http.StatusOK, u)
}
