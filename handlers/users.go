package handlers

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/binary141/avenue/audit"
	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/email"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"
	"github.com/binary141/avenue/sweeper"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

// errInvalidCredentials is returned by authorize for an unknown email or a
// wrong password, which callers must not tell apart.
var errInvalidCredentials = errors.New("invalid credentials")

// dummyPasswordHash is compared against when an email is unknown, so a miss
// costs the same bcrypt work as a hit and response time doesn't reveal which
// emails are registered.
const dummyPasswordHash = "$2a$10$En3Sc1SUafdCuiJkeqpQ/eFlYNEGbXCfMFZePoJzWEqEeah/INmPW" // bcrypt of a throwaway password, cost 10

func (s *Server) LoginMeta(c *gin.Context) {
	// The wire format stays a "true"/"false" string for existing clients.
	enabled := shared.GetEnvBool(shared.ENVREGISTRATIONENABLED, false)
	c.JSON(http.StatusOK, sdk.V1LoginMetaResponse{RegistrationEnabled: strconv.FormatBool(enabled)})
}

// Login signs in a client. req.ClientType picks the session kind: "web" (the
// default when empty) also sets cookies, which the browser sends back on later
// requests. "mobile" and "cli" sessions get no cookies. The client sends the
// session ID back as an Authorization header instead.
func (s *Server) Login(c *gin.Context) {
	var req sdk.LoginRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	clientType := db.ClientTypeWeb
	if req.ClientType != "" {
		clientType = req.ClientType
	}

	if !allowLogin(req.Email, c.ClientIP()) {
		c.Status(http.StatusTooManyRequests)
		return
	}

	u, err := s.authorize(req.Email, req.Password)
	if errors.Is(err, errInvalidCredentials) {
		// The account is unknown or the password is wrong, so no user is
		// recorded: the two cases must not be told apart in the log either.
		s.recordAudits(audit.Event{
			Type:      audit.UserLoginFailed,
			IPAddress: c.ClientIP(),
			Body:      map[string]any{"client_type": clientType, "reason": "invalid_credentials"},
		})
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
		s.recordAudits(audit.Event{
			Type:      audit.UserLoginFailed,
			UserID:    u.ID,
			IPAddress: c.ClientIP(),
			Body:      map[string]any{"client_type": clientType, "reason": "account_disabled"},
		})
		respond(c, http.StatusForbidden, "", errors.New("this account cannot sign in"))
		return
	}

	loginSucceeded(req.Email, c.ClientIP())

	window := sessionWindow(clientType)
	session, err := db.CreateSession(u.ID, c.Request.UserAgent(), c.ClientIP(), clientType, window)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("create session: %w", err))
		return
	}

	if clientType == db.ClientTypeWeb {
		setSessionCookies(c, strconv.FormatInt(u.ID, 10), session.SessionID, int(window.Seconds()))
	}

	s.recordAudits(audit.Event{
		Type:      audit.UserLogin,
		UserID:    u.ID,
		IPAddress: c.ClientIP(),
		Body:      map[string]any{"client_type": clientType},
	})

	c.JSON(http.StatusOK, sdk.V1LoginResponse{
		Message:   "OK",
		UserID:    u.ID,
		SessionID: session.SessionID,
		UserData:  u,
	})
}

// authorize checks email and password. It returns errInvalidCredentials when
// they don't match and any other error for a database failure.
func (s *Server) authorize(email, password string) (sdk.User, error) {
	user, err := db.GetUserByEmail(email)
	if errors.Is(err, sql.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(password))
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
	const deleteCookie = -1
	setSessionCookies(c, "", "", deleteCookie)

	// checkSession also accepts the ambient session cookie, so a cross-site
	// logout is stopped by the SameSite cookie attribute and the cross-origin
	// check in SetupRoutes, not by this handler.
	sessID, err := shared.GetSessionIDFromContext(c.Request.Context())
	if err != nil {
		c.Status(http.StatusOK)
		return
	}

	if err = db.DeleteSession(sessID); err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("delete session: %w", err))
		return
	}

	s.recordAudit(c, audit.UserLogout, nil)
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

	// The users table's unique constraint is case sensitive, so this check is
	// what keeps emails unique regardless of case.
	isUnique, err := db.IsUniqueEmail(req.Email)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if !isUnique {
		respond(c, http.StatusConflict, "", db.ErrEmailTaken)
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
		respond(c, http.StatusConflict, "", err)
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

// adminRequired is route-level middleware that confirms the authenticated
// caller is an admin: 401 if there is no authenticated user, 403 if the
// caller isn't an admin.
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

	c.Next()
}

// hashNewPassword hashes password. When none is given (an invited user will
// replace it via the set-password link) it hashes a random placeholder.
func hashNewPassword(password *string) (string, error) {
	plain := ""
	if password != nil {
		plain = *password
	}
	if password == nil {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return "", fmt.Errorf("generate password: %w", err)
		}
		plain = hex.EncodeToString(b)
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(hashed), nil
}

func (s *Server) CreateUser(c *gin.Context) {
	var req sdk.CreateUserRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	// The users table's unique constraint is case sensitive, so this check is
	// what keeps emails unique regardless of case.
	isUnique, err := db.IsUniqueEmail(req.Email)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if !isUnique {
		respond(c, http.StatusConflict, "", db.ErrEmailTaken)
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

	hashed, err := hashNewPassword(req.Password)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}

	nu, err := db.CreateUser(req.Email, hashed, req.FirstName, req.LastName, req.IsAdmin)
	if errors.Is(err, db.ErrEmailTaken) {
		respond(c, http.StatusConflict, "", err)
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

// GetDeletedUsers lists soft-deleted accounts that the sweeper hasn't purged
// yet, so an admin can restore them.
func (s *Server) GetDeletedUsers(c *gin.Context) {
	us, err := db.GetDeletedUsers()
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("list deleted users: %w", err))
		return
	}

	c.JSON(http.StatusOK, us)
}

// DeleteUser soft-deletes an account and trashes everything it owns. The
// sweeper purges the account after userPurgeRetention unless it's restored.
func (s *Server) DeleteUser(c *gin.Context) {
	var path sdk.UserPathRequest
	if err := c.ShouldBindUri(&path); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	callerIDStr, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusBadRequest, "", errors.New("user id not found"))
		return
	}

	caller, err := db.GetUserByIDStr(callerIDStr)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get caller: %w", err))
		return
	}
	if path.UserID == caller.ID {
		respond(c, http.StatusConflict, "", errors.New("you can't delete your own account"))
		return
	}

	target, err := db.GetUserByID(path.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "", errors.New("user not found"))
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get target user: %w", err))
		return
	}

	if target.IsAdmin {
		hasOtherAdmins, err := db.HasOtherAdmins(target)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", fmt.Errorf("check for other admins: %w", err))
			return
		}
		if !hasOtherAdmins {
			respond(c, http.StatusConflict, "", errors.New("application requires at least one admin user"))
			return
		}
	}

	err = db.SoftDeleteUser(target.ID)
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "", errors.New("user not found"))
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("delete user: %w", err))
		return
	}

	// Sessions and API tokens are revoked now rather than left valid, so they
	// don't come back to life when the account is restored.
	if err := db.SignOutEverywhere(target.ID); err != nil {
		logger.Errorf("revoke sessions after user delete (id '%d'): %v", target.ID, err)
	}

	s.recordAudit(c, audit.UserDelete, map[string]any{"user_id": target.ID})
	c.Status(http.StatusNoContent)
}

// PurgeUser permanently deletes a soft-deleted account now instead of waiting
// for the sweeper. The files and folders are removed in the background, and the
// account goes last, so the response is 202 while that runs.
func (s *Server) PurgeUser(c *gin.Context) {
	var path sdk.UserPathRequest
	if err := c.ShouldBindUri(&path); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	target, err := db.GetDeletedUserByID(path.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "", errors.New("deleted user not found"))
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get deleted user: %w", err))
		return
	}

	adminID, err := requestUserIDInt(c)
	if err != nil {
		respond(c, http.StatusBadRequest, "", errors.New("user id not found"))
		return
	}

	if !sweeper.StartUserPurge(s.fs, target.ID, adminID) {
		respond(c, http.StatusConflict, "", errors.New("this user is already being permanently deleted"))
		return
	}

	c.Status(http.StatusAccepted)
}

// RestoreUser brings a soft-deleted account back, along with the files and
// folders its deletion trashed.
func (s *Server) RestoreUser(c *gin.Context) {
	var path sdk.UserPathRequest
	if err := c.ShouldBindUri(&path); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	if sweeper.IsPurging(path.UserID) {
		respond(c, http.StatusConflict, "", errors.New("this user is being permanently deleted and can't be restored"))
		return
	}

	err := db.RestoreUser(path.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		respond(c, http.StatusNotFound, "", errors.New("deleted user not found"))
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("restore user: %w", err))
		return
	}

	u, err := db.GetUserByID(path.UserID)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get restored user: %w", err))
		return
	}

	s.recordAudit(c, audit.UserRestore, map[string]any{"user_id": u.ID})
	c.JSON(http.StatusOK, u)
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

// UpdateProfile serves PUT /user/profile and PATCH /user/:userID. The target
// is always the user named in the route when there is one; a body id that
// disagrees with it is rejected rather than silently preferred. Callers may
// edit themselves, admins anyone.
func (s *Server) UpdateProfile(c *gin.Context) {
	callerIDStr, err := shared.GetUserIDFromContext(c.Request.Context())
	if err != nil {
		respond(c, http.StatusBadRequest, "", errors.New("user id not found"))
		return
	}

	var req sdk.UpdateProfileRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}

	var path sdk.ProfilePathRequest
	if err := c.ShouldBindUri(&path); err != nil {
		respond(c, http.StatusBadRequest, "", err)
		return
	}
	if path.UserID != 0 && path.UserID != req.ID {
		respond(c, http.StatusBadRequest, "", errors.New("user id in the path does not match the request body"))
		return
	}

	caller, err := db.GetUserByIDStr(callerIDStr)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get user: %w", err))
		return
	}

	target, err := db.GetUserByID(req.ID)
	isMissing := errors.Is(err, sql.ErrNoRows)
	if err != nil && !isMissing {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("get target user: %w", err))
		return
	}

	// A non-admin gets the same answer for another user's id and for an id
	// that doesn't exist, so this can't be used to find out which ids exist.
	isSelf := !isMissing && target.ID == caller.ID
	if !isSelf && !caller.IsAdmin {
		respond(c, http.StatusForbidden, "", errors.New("only admin users can edit another user's information"))
		return
	}
	if isMissing {
		respond(c, http.StatusNotFound, "", errors.New("user not found"))
		return
	}

	// The users table's unique constraint is case sensitive, so this check is
	// what keeps emails unique regardless of case.
	emailChanges := req.Email != nil && !strings.EqualFold(*req.Email, target.Email)
	if emailChanges {
		isUnique, err := db.IsUniqueEmail(*req.Email)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", err)
			return
		}
		if !isUnique {
			respond(c, http.StatusConflict, "", db.ErrEmailTaken)
			return
		}
	}

	// Changing your own password or email needs your current password, so a
	// stolen session can't lock the owner out: a new email would let the
	// thief take the account over through "forgot password". Admins changing
	// someone else's don't know it and don't need it.
	needsCurrentPassword := isSelf && (req.Password != nil || emailChanges)
	if needsCurrentPassword {
		if req.CurrentPassword == nil || *req.CurrentPassword == "" {
			respond(c, http.StatusBadRequest, "", errors.New("current password is required"))
			return
		}
		if err := bcrypt.CompareHashAndPassword([]byte(target.Password), []byte(*req.CurrentPassword)); err != nil {
			respond(c, http.StatusUnauthorized, "", errors.New("current password is incorrect"))
			return
		}
	}

	isDemotion := req.IsAdmin != nil && !*req.IsAdmin
	if isDemotion && caller.IsAdmin {
		hasOtherAdmins, err := db.HasOtherAdmins(target)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", fmt.Errorf("check for other admins: %w", err))
			return
		}
		if !hasOtherAdmins {
			respond(c, http.StatusConflict, "", errors.New("application requires at least one admin user"))
			return
		}
	}

	// Disabling sign-in on your own account would leave no admin able to get back in.
	disablesLogin := caller.IsAdmin && req.CanLogin != nil && !*req.CanLogin
	if disablesLogin && isSelf {
		respond(c, http.StatusConflict, "", errors.New("you can't disable your own sign-in"))
		return
	}

	// Only admins may change these.
	update := db.UserUpdate{Email: req.Email, FirstName: req.FirstName, LastName: req.LastName}
	if caller.IsAdmin {
		update.IsAdmin = req.IsAdmin
		update.Quota = req.Quota
		update.CanLogin = req.CanLogin
	}

	var hashed []byte
	if req.Password != nil {
		hashed, err = bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			respond(c, http.StatusInternalServerError, "", fmt.Errorf("hash password: %w", err))
			return
		}
	}

	updatedUser, err := db.UpdateUser(req.ID, update)
	if errors.Is(err, db.ErrEmailTaken) {
		respond(c, http.StatusConflict, "", err)
		return
	}
	if err != nil {
		respond(c, http.StatusInternalServerError, "", fmt.Errorf("update user: %w", err))
		return
	}

	// Signed-in sessions and API tokens are revoked so the user is out
	// immediately, not at their next request, and re-enabling the account
	// doesn't bring them back. The auth check also refuses disabled accounts,
	// so a failure here is logged rather than failing the update.
	if disablesLogin {
		if err := db.SignOutEverywhere(updatedUser.ID); err != nil {
			logger.Errorf("revoke sessions after sign-in disabled: %v", err)
		}
	}

	if emailChanges {
		go sendEmailChangedNotice(target.Email, updatedUser.Email)
	}

	if hashed != nil {
		if err := db.UpdatePassword(req.ID, string(hashed)); err != nil {
			respond(c, http.StatusInternalServerError, "", fmt.Errorf("update password: %w", err))
			return
		}

		// Sessions opened with the old password are signed out and API tokens
		// revoked. An admin resetting someone else's password has no session of
		// that user to keep.
		if isSelf {
			revokeOtherCredentials(c, updatedUser.ID)
		} else if err := db.SignOutEverywhere(updatedUser.ID); err != nil {
			logger.Errorf("revoke sessions after admin password change: %v", err)
		}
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

	revokeOtherCredentials(c, u.ID)

	c.JSON(http.StatusOK, u)
}

// revokeOtherCredentials signs out every session of userID except the one
// making this request, and revokes all of their API tokens, so a password
// change also cuts off whoever may have used the old password to create one.
// A request made with an API token has no session to keep. Failures are only
// logged because the password change that calls it already succeeded.
func revokeOtherCredentials(c *gin.Context, userID int64) {
	currentSessionID, err := shared.GetSessionIDFromContext(c.Request.Context())
	if err != nil {
		if err := db.SignOutEverywhere(userID); err != nil {
			logger.Errorf("sign out everywhere after password change (userID '%d'): %v", userID, err)
		}
		return
	}
	if err := db.DeleteOtherSessions(userID, currentSessionID); err != nil {
		logger.Errorf("revoke other sessions after password change (userID '%d'): %v", userID, err)
	}
	if err := db.DeleteAPITokensForUser(userID); err != nil {
		logger.Errorf("revoke api tokens after password change (userID '%d'): %v", userID, err)
	}
}

// sendEmailChangedNotice tells the account's previous address that its email
// was changed, so an owner whose account was taken over finds out. It runs in
// its own goroutine, so failures are only logged.
func sendEmailChangedNotice(oldEmail, newEmail string) {
	if err := email.Send(email.Message{
		To:      oldEmail,
		Subject: "Your Avenue email address was changed",
		Text:    "The email address on your Avenue account was changed to " + newEmail + ". If you did not make this change, please contact your administrator immediately.",
	}); err != nil && !errors.Is(err, email.ErrNotConfigured) {
		logger.Errorf("email(email changed): %v", err)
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
		HTML:    renderEmailHTML("user_created.html", setPasswordURL),
		Text:    "An administrator has created an Avenue account for you.\n\nClick the link below to set your password:\n\n" + setPasswordURL + "\n\nThis link expires in 1 hour.",
	}); err != nil && !errors.Is(err, email.ErrNotConfigured) {
		logger.Errorf("email(user created): %v", err)
	}
}
