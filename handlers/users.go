package handlers

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/hex"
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
	enabled := shared.GetEnvBool(shared.ENVREGISTRATIONENABLED, false)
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
	if errors.Is(err, errInvalidCredentials) {
		c.Status(http.StatusUnauthorized)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("authorize: %w", err))
		return
	}

	// Checked after the password so a disabled account can't be probed
	// without knowing its credentials.
	if !u.CanLogin {
		respond(c, http.StatusForbidden, "", errors.New("this account cannot sign in"))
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
		c.SetCookie(string(shared.USERCOOKIENAME), strconv.FormatInt(u.ID, 10), maxAge, "/", COOKIEDOMAIN, COOKIESECURE, true)
		c.SetCookie(string(shared.SESSIONCOOKIENAME), session.SessionID, maxAge, "/", COOKIEDOMAIN, COOKIESECURE, true)
	}

	c.JSON(http.StatusOK, sdk.V1LoginResponse{
		Message:   "OK",
		UserID:    u.ID,
		SessionID: session.SessionID,
		UserData:  u,
	})
}

// errInvalidCredentials is returned by authorize for an unknown email or a
// wrong password, which callers must not tell apart.
var errInvalidCredentials = errors.New("invalid credentials")

// dummyPasswordHash is compared against when an email is unknown, so a miss
// costs the same bcrypt work as a hit and response time doesn't reveal which
// emails are registered.
var dummyPasswordHash = func() []byte {
	h, err := bcrypt.GenerateFromPassword([]byte("avenue-dummy-password"), bcrypt.DefaultCost)
	if err != nil {
		panic(fmt.Sprintf("unable to generate dummy password hash: %v", err))
	}
	return h
}()

// authorize checks email and password. It returns errInvalidCredentials when
// they don't match and any other error for a database failure.
func (s *Server) authorize(email, password string) (sdk.User, error) {
	user, err := db.GetUserByEmail(email)
	if errors.Is(err, sql.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(password))
		return sdk.User{}, errInvalidCredentials
	}
	if err != nil {
		return sdk.User{}, fmt.Errorf("unable to look up user: %w", err)
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(password)); err != nil {
		return sdk.User{}, errInvalidCredentials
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
	if !shared.GetEnvBool(shared.ENVREGISTRATIONENABLED, false) {
		respond(c, http.StatusForbidden, "", errors.New("registration is not enabled"))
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
		respond(c, http.StatusConflict, "", errEmailExists)
		return
	}

	hashedPass, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("hash password: %w", err))
		return
	}

	isAdmin := false
	u, err := db.CreateUser(req.Email, string(hashedPass), req.FirstName, req.LastName, isAdmin)
	if errors.Is(err, db.ErrEmailTaken) {
		respond(c, http.StatusConflict, "", errEmailExists)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("create user: %w", err))
		return
	}

	userEmail := u.Email
	go func() {
		if err := email.Send(email.Message{
			To:      userEmail,
			Subject: "Welcome to Avenue",
			Text:    "Your Avenue account has been created. You can now log in at any time.",
		}); err != nil && !errors.Is(err, email.ErrNotConfigured) {
			logger.Errorf("email(register): %v", err)
		}
	}()

	c.JSON(http.StatusCreated, u)
}

// adminCallerKey is the gin context key under which adminRequired stores the
// authenticated admin (an sdk.User) for handlers that need the caller.
const adminCallerKey = "adminCaller"

// errEmailExists is returned when an email address is already taken.
var errEmailExists = db.ErrEmailTaken

// Sentinel errors for profile update rules, so the handler can map each to a
// status code.
var (
	errEditOtherUserForbidden = errors.New("only admin users can edit another user's information")
	errLastAdmin              = errors.New("application requires at least one admin user")
)

// adminRequired is route-level middleware that confirms the authenticated
// caller is an admin: 401 if there is no authenticated user, 403 if the
// caller isn't an admin. It stores the caller under adminCallerKey.
func (s *Server) adminRequired(c *gin.Context) {
	userID, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusUnauthorized, "", fmt.Errorf("user id not found: %w", err))
		return
	}

	u, err := db.GetUserByIDStr(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get user: %w", err))
		return
	}

	if !u.IsAdmin {
		respond(c, http.StatusForbidden, "", errors.New("you are not an admin"))
		return
	}

	c.Set(adminCallerKey, u)
	c.Next()
}

func (s *Server) CreateUser(c *gin.Context) {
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
		respond(c, http.StatusConflict, "", errEmailExists)
		return
	}

	// Resolved up front so a missing base URL is reported instead of silently
	// creating a user who never gets their invite.
	var baseURL string
	if req.SendEmail {
		baseURL, err = publicBaseURL()
		if err != nil {
			respond(c, http.StatusServiceUnavailable, "", fmt.Errorf("build invite link: %w", err))
			return
		}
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
	if errors.Is(err, db.ErrEmailTaken) {
		respond(c, http.StatusConflict, "", errEmailExists)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("create user: %w", err))
		return
	}

	logger.Infof("new user created: id=%d", nu.ID)

	if req.SendEmail {
		go sendInviteEmail(nu.ID, nu.Email, baseURL)
	}

	// todo allow pagination
	us, err := db.GetUsers()
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("list users: %w", err))
		return
	}

	c.JSON(http.StatusCreated, us)
}

func (s *Server) GetUsers(c *gin.Context) {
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
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "", errors.New("user not found"))
		return
	}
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
	targetID := strconv.FormatInt(req.ID, 10)

	if targetID != callerID && !callerIsAdmin {
		return errEditOtherUserForbidden
	}

	if req.Email != nil && emailConflict {
		return errEmailExists
	}

	if req.Password != nil && targetID == callerID {
		if req.CurrentPassword == nil || *req.CurrentPassword == "" {
			return errors.New("current password is required")
		}
	}

	if req.IsAdmin != nil && callerIsAdmin && !hasOtherAdmins && !*req.IsAdmin {
		return errLastAdmin
	}

	return nil
}

// profilePath is bound from the :userID route param, when the route has one.
type profilePath struct {
	UserID int64 `uri:"userID" binding:"omitempty,min=1"`
}

// UpdateProfile serves PUT /user/profile and PATCH /user/:userID. The target
// is always the user named in the route when there is one; a body id that
// disagrees with it is rejected rather than silently preferred. Callers may
// edit themselves, admins anyone.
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

	var path profilePath
	if err := c.ShouldBindUri(&path); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}
	if path.UserID != 0 && path.UserID != req.ID {
		respond(c, http.StatusBadRequest, "", errors.New("user id in the path does not match the request body"))
		return
	}

	u, err := db.GetUserByIDStr(userID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get user: %w", err))
		return
	}

	updatingUser, err := db.GetUserByID(req.ID)
	if errors.Is(err, sql.ErrNoRows) {
		// Without admin rights this must not reveal which ids exist.
		if !u.IsAdmin {
			respond(c, http.StatusForbidden, "", errEditOtherUserForbidden)
			return
		}
		respond(c, http.StatusNotFound, "", errors.New("user not found"))
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get target user: %w", err))
		return
	}

	var emailConflict bool
	if req.Email != nil && !strings.EqualFold(*req.Email, updatingUser.Email) {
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
		switch {
		case errors.Is(err, errEmailExists), errors.Is(err, errLastAdmin):
			status = http.StatusConflict
		case errors.Is(err, errEditOtherUserForbidden):
			status = http.StatusForbidden
		}
		respond(c, status, "", err)
		return
	}

	// Only admins may change these.
	update := db.UserUpdate{Email: req.Email, FirstName: req.FirstName, LastName: req.LastName}
	if u.IsAdmin {
		update.IsAdmin = req.IsAdmin
		update.Quota = req.Quota
	}

	var hashed []byte
	if req.Password != nil {
		// Only require the current password when users change their own password;
		// admins resetting another user's password don't know it and shouldn't need to.
		if strconv.FormatInt(req.ID, 10) == userID {
			if err := bcrypt.CompareHashAndPassword([]byte(updatingUser.Password), []byte(*req.CurrentPassword)); err != nil {
				respond(c, http.StatusUnauthorized, "", errors.New("current password is incorrect"))
				return
			}
		}

		hashed, err = bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", fmt.Errorf("hash password: %w", err))
			return
		}
	}

	updatedUser, err := db.UpdateUser(req.ID, update)
	if errors.Is(err, db.ErrEmailTaken) {
		respond(c, http.StatusConflict, "", errEmailExists)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("update user: %w", err))
		return
	}

	if hashed != nil {
		if err := db.UpdatePassword(req.ID, string(hashed)); err != nil {
			respond(c, http.StatusInternalServerError, "", fmt.Errorf("update password: %w", err))
			return
		}
		s.revokeSessionsAfterPasswordChange(c, updatedUser.ID, strconv.FormatInt(updatedUser.ID, 10) == userID)
	}

	c.JSON(http.StatusOK, updatedUser)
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

	if err := db.UpdatePassword(u.ID, string(hashed)); err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("update password: %w", err))
		return
	}

	s.revokeSessionsAfterPasswordChange(c, u.ID, true)

	c.JSON(http.StatusOK, u)
}

// revokeSessionsAfterPasswordChange signs out sessions that were opened with
// the old password: every other session when users change their own password,
// all of them when an admin changes someone else's. Failures are only logged
// because the password change itself already succeeded.
func (s *Server) revokeSessionsAfterPasswordChange(c *gin.Context, targetID int64, isSelf bool) {
	if !isSelf {
		if err := db.DeleteSessionsForUser(targetID); err != nil {
			logger.Errorf("revoke sessions after admin password change: %v", err)
		}
		return
	}

	currentSessionID, err := shared.GetSessionIDFromContext(c.Request.Context())
	if err != nil {
		return
	}
	if err := db.DeleteOtherSessions(targetID, currentSessionID); err != nil {
		logger.Errorf("revoke other sessions after password change: %v", err)
	}
}

// sendInviteEmail emails a new user a link to set their password. It runs in
// its own goroutine, so failures are only logged.
func sendInviteEmail(userID int64, userEmail, baseURL string) {
	token, err := db.CreatePasswordResetToken(userID)
	if err != nil {
		logger.Errorf("email(user created): create reset token: %v", err)
		return
	}
	setPasswordURL := resetPasswordURL(baseURL, token)
	if err := email.Send(email.Message{
		To:      userEmail,
		Subject: "Your Avenue account has been created",
		HTML:    userCreatedHTML(setPasswordURL),
		Text:    "An administrator has created an Avenue account for you.\n\nClick the link below to set your password:\n\n" + setPasswordURL + "\n\nThis link expires in 1 hour.",
	}); err != nil && !errors.Is(err, email.ErrNotConfigured) {
		logger.Errorf("email(user created): %v", err)
	}
}
