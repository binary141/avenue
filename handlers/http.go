package handlers

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/binary141/avenue/audit"
	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/spf13/afero"
)

// Server holds dependencies for the HTTP server.
type Server struct {
	router *gin.Engine
	fs     afero.Fs
	audit  audit.Auditor
}

// authHeader carries the session token for non-browser clients.
const authHeader = "Authorization"

var (
	COOKIEDOMAIN = shared.GetEnv("COOKIE_DOMAIN", "")
	// COOKIESECURE is true only when APP_ENV=production (the default), so
	// cookies are not sent over plain http in dev.
	COOKIESECURE = shared.IsProduction()
)

// corsMaxAge is how long browsers may cache a CORS preflight response.
const corsMaxAge = 12 * time.Hour

// contentSecurityPolicy forbids framing the app (clickjacking), plugins, and
// rewriting the base URL or form targets. Documents the SPA creates from blob:
// URLs (file previews) inherit it. It deliberately leaves script/style/img
// sources alone, so it can't break the UI or its previews.
const contentSecurityPolicy = "frame-ancestors 'none'; object-src 'none'; base-uri 'self'; form-action 'self'"

// readHeaderTimeout bounds how long a client may take to send request headers
// (slowloris protection). Bodies are deliberately not bounded: uploads and
// downloads can legitimately run for a long time.
const readHeaderTimeout = 10 * time.Second

// SessionRollingWindow is how long a web session (and its cookies) stays valid
// after the most recent authenticated request.
const SessionRollingWindow = 15 * time.Minute

// MobileSessionRollingWindow is the equivalent for mobile sessions, which are
// meant to stay signed in across app restarts.
const MobileSessionRollingWindow = 90 * 24 * time.Hour

// CLISessionRollingWindow is the equivalent for avenue-cli sessions. It matches
// the mobile window so a CLI login doesn't expire sooner than the app's.
const CLISessionRollingWindow = 90 * 24 * time.Hour

// sessionWindow returns the rolling window for a session of clientType.
func sessionWindow(clientType string) time.Duration {
	switch clientType {
	case db.ClientTypeMobile:
		return MobileSessionRollingWindow
	case db.ClientTypeCLI:
		return CLISessionRollingWindow
	}
	return SessionRollingWindow
}

// FS returns the server's jailed filesystem, for callers outside the
// handlers package (e.g. the trash sweeper) that need to remove blobs.
func (s *Server) FS() afero.Fs {
	return s.fs
}

func SetupServer() Server {
	prod := shared.IsProduction()
	if prod {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	// c.ClientIP() feeds the login rate limiter and session metadata, and
	// trusts X-Forwarded-For from any peer listed here. Trust none unless
	// TRUSTED_PROXIES (comma separated IPs/CIDRs of the reverse proxy) says
	// otherwise, so a client can't spoof its address.
	if err := r.SetTrustedProxies(shared.GetEnvList(shared.ENVTRUSTEDPROXIES)); err != nil {
		logger.Errorf("invalid TRUSTED_PROXIES, trusting no proxies: %v", err)
		_ = r.SetTrustedProxies(nil)
	}
	r.Use(gin.Recovery())
	r.Use(securityHeaders)
	if !prod {
		r.Use(gin.Logger())
	}

	osFs := afero.NewOsFs()
	jailedFs := afero.NewBasePathFs(osFs, shared.GetEnv(shared.ENVUPLOADDIR, shared.DEFAULTUPLOADDIR))
	return Server{
		fs:     jailedFs,
		router: r,
		audit:  audit.New(db.DB),
	}
}

// securityHeaders sets browser hardening headers on every response: no MIME
// sniffing (so an uploaded file is never reinterpreted as HTML or script), no
// framing, and no Referer, since share-link URLs carry their token in the path.
func securityHeaders(c *gin.Context) {
	h := c.Writer.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	c.Next()
}

// ServeUI serves the embedded frontend, returning an error if the embedded
// build is missing its expected directories.
func (s *Server) ServeUI(uiFS embed.FS) error {
	distFS, err := fs.Sub(uiFS, "dist")
	if err != nil {
		return fmt.Errorf("unable to open embedded dist directory: %w", err)
	}

	assetsFS, err := fs.Sub(distFS, "assets")
	if err != nil {
		return fmt.Errorf("unable to open embedded assets directory: %w", err)
	}

	// Serve only actual assets here
	s.router.StaticFS("/assets", http.FS(assetsFS))

	s.router.GET("/favicon.ico", func(c *gin.Context) {
		c.FileFromFS("favicon.ico", http.FS(distFS))
	})

	// SPA fallback
	s.router.NoRoute(func(c *gin.Context) {
		data, err := fs.ReadFile(distFS, "index.html")
		if err != nil {
			logger.Errorf("read embedded index.html: %v", err)
			c.String(http.StatusInternalServerError, "index.html not found")
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", data)
	})
	return nil
}

// extractSessionToken pulls the raw session token out of an Authorization
// header formatted "Token <token>". Returns ("", false) if it isn't one.
func extractSessionToken(authHeader string) (string, bool) {
	parts := strings.Split(authHeader, "Token ")
	if len(parts) != 2 {
		return "", false
	}
	return parts[1], true
}

// credential is the token a request authenticates with: a session token, or
// a personal access token (one starting with sdk.APITokenPrefix).
type credential struct {
	token      string
	isAPIToken bool
}

// requestCredential resolves the credential for a request: the Authorization
// header takes priority for non-browser API clients, falling back to the
// HttpOnly session cookie the browser attaches automatically. The cookie is
// what the SPA itself relies on — it never has JS-readable access to the raw
// token. A token is never taken from the URL, where it would end up in proxy
// and access logs and browser history; clients that can only download by
// navigating to a URL use a download link instead. API tokens are only
// accepted from the header: nothing ever sets one as a cookie.
func requestCredential(c *gin.Context) (credential, bool) {
	if token, ok := extractSessionToken(c.GetHeader(authHeader)); ok {
		return credential{token: token, isAPIToken: strings.HasPrefix(token, sdk.APITokenPrefix)}, true
	}

	if token, err := c.Cookie(string(shared.SESSIONCOOKIENAME)); err == nil && token != "" {
		return credential{token: token}, true
	}

	return credential{}, false
}

// credentialUserID returns the user a credential belongs to, if it is valid.
// It doesn't check that the user may still sign in; checkSession does that.
func credentialUserID(cred credential) (int64, bool, error) {
	if cred.isAPIToken {
		_, userID, valid, err := db.LookUpAPIToken(cred.token)
		return userID, valid, err
	}
	session, valid, err := db.IsValidSession(cred.token)
	return session.UserId, valid, err
}

// getAuthenticatedUserID extracts the user ID from a token without requiring
// the session middleware, for public routes that behave differently for a
// signed-in visitor. Returns (userID, true) if valid, (0, false) if not.
func (s *Server) getAuthenticatedUserID(c *gin.Context) (int64, bool) {
	cred, ok := requestCredential(c)
	if !ok {
		return 0, false
	}
	userID, valid, err := credentialUserID(cred)
	if err != nil {
		logger.Errorf("getAuthenticatedUserID: %v", err)
		return 0, false
	}
	if !valid {
		return 0, false
	}
	return userID, true
}

// isAuthenticated reports whether the request carries a valid session,
// by the same rules as getAuthenticatedUserID.
func (s *Server) isAuthenticated(c *gin.Context) bool {
	_, ok := s.getAuthenticatedUserID(c)
	return ok
}

// checkSession is the middleware that authenticates a request and refreshes
// its rolling session.
func (s *Server) checkSession(c *gin.Context) {
	cred, ok := requestCredential(c)
	if !ok {
		if c.GetHeader(authHeader) != "" {
			logger.Warnf("checkSession: malformed Authorization header")
		}
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	if cred.isAPIToken {
		s.checkAPIToken(c, cred.token)
		return
	}
	token := cred.token

	session, valid, err := db.IsValidSession(token)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if !valid {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}

	// A disabled account is refused here too, so its existing sessions stop
	// working on their next request.
	user, err := db.GetUserByID(session.UserId)
	if err != nil || !user.CanLogin {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}

	window := sessionWindow(session.ClientType)
	session.ExpiresAt = time.Now().Add(window).Unix()

	if err = db.UpdateSession(session); err != nil {
		respond(c, http.StatusInternalServerError, "", errors.New("could not update session"))
		return
	}

	// keep the cookies' Max-Age in sync with the rolling session window,
	// otherwise the browser drops them well before the session expires
	setSessionCookies(c, fmt.Sprint(session.UserId), token, int(window.Seconds()))

	rc := c.Request.Context()

	newCtx := context.WithValue(rc, shared.USERCOOKIENAME, session.UserId)
	newCtx = context.WithValue(newCtx, shared.SESSIONCOOKIENAME, token)

	c.Request = c.Request.WithContext(newCtx)

	c.Next()
}

// checkAPIToken is checkSession for a request made with a personal access
// token. Tokens don't roll or set cookies, and the request context carries no
// session id, so sessionRequired can turn such requests away.
func (s *Server) checkAPIToken(c *gin.Context, token string) {
	tokenID, userID, valid, err := db.LookUpAPIToken(token)
	if err != nil {
		respond(c, http.StatusInternalServerError, "", err)
		return
	}
	if !valid {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}

	user, err := db.GetUserByID(userID)
	if err != nil || !user.CanLogin {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}

	// Last-used is informational, so failing to record it doesn't fail the
	// request.
	if err := db.TouchAPIToken(tokenID, c.ClientIP()); err != nil {
		logger.Warnf("checkAPIToken: %v", err)
	}

	ctx := context.WithValue(c.Request.Context(), shared.USERCOOKIENAME, userID)
	c.Request = c.Request.WithContext(ctx)

	c.Next()
}

// sessionRequired turns away requests authenticated with an API token from
// routes that manage the account's credentials (sessions, password, API
// tokens), so a leaked token can't mint more tokens or lock the owner out.
func (s *Server) sessionRequired(c *gin.Context) {
	if _, err := shared.GetSessionIDFromContext(c.Request.Context()); err != nil {
		respond(c, http.StatusForbidden, "", errors.New("this action needs a signed-in session; API tokens can't be used for it"))
		return
	}
	c.Next()
}

// setSessionCookies writes the user and session cookies, or deletes them when
// maxAge is negative. SameSite=Lax stops browsers from attaching them to
// cross-site POST/PUT/PATCH/DELETE requests, so another site can't act as the
// signed-in user (CSRF). Lax rather than Strict keeps a user signed in when
// they follow a link into the app from elsewhere (e.g. an emailed share link).
func setSessionCookies(c *gin.Context, userID, token string, maxAge int) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(string(shared.USERCOOKIENAME), userID, maxAge, "/", COOKIEDOMAIN, COOKIESECURE, true)
	c.SetCookie(string(shared.SESSIONCOOKIENAME), token, maxAge, "/", COOKIEDOMAIN, COOKIESECURE, true)
}

// useCrossOriginProtection rejects cross-origin state-changing requests from
// browsers (CSRF), on top of the SameSite cookie attribute. It relies on the
// browser-set Sec-Fetch-Site and Origin headers, so same-origin requests and
// non-browser clients (CLI, mobile, the sdk), which send neither, pass
// unchanged. Origins in ALLOWED_ORIGINS (e.g. the Vite dev server) are trusted.
// Safe methods (GET, HEAD, OPTIONS) are never blocked, so CORS preflights and
// downloads are unaffected.
func (s *Server) useCrossOriginProtection() {
	cop := http.NewCrossOriginProtection()
	for _, origin := range shared.GetEnvList(shared.ENVALLOWEDORIGINS) {
		if err := cop.AddTrustedOrigin(origin); err != nil {
			logger.Errorf("ALLOWED_ORIGINS entry '%s' is not a valid origin, not trusting it for cross-origin requests: %v", origin, err)
		}
	}

	s.router.Use(func(c *gin.Context) {
		if err := cop.Check(c.Request); err != nil {
			respond(c, http.StatusForbidden, "", err)
			return
		}
		c.Next()
	})
}

func (s *Server) fileSharingRequired(c *gin.Context) {
	if !shared.GetEnvBool(shared.ENVENABLEFILESHARING, false) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Next()
}

func (s *Server) folderSharingRequired(c *gin.Context) {
	if !shared.GetEnvBool(shared.ENVENABLEFOLDERSHARING, false) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Next()
}

// useCORS enables CORS for the origins in ALLOWED_ORIGINS. With none
// configured the UI is served same-origin, so no CORS headers are needed (and
// cors.New would panic on an empty list).
func (s *Server) useCORS() {
	origins := shared.GetEnvList(shared.ENVALLOWEDORIGINS)
	if len(origins) == 0 {
		logger.Warnf("ALLOWED_ORIGINS is empty; CORS is disabled")
		return
	}

	s.router.Use(cors.New(cors.Config{
		AllowOrigins: origins,
		AllowMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders: []string{"Origin", "Content-Type", "content-type", "Accept", "Authorization", "authorization", sdk.ShareLinkHeaderPassword},
		// The SPA now authenticates via its HttpOnly session cookie rather
		// than a JS-attached Authorization header, so cross-origin requests
		// (e.g. the Vite dev server on a different port) need the browser to
		// send that cookie, which requires AllowCredentials plus an explicit
		// origin allowlist (never "*") in ALLOWED_ORIGINS.
		AllowCredentials: true,
		ExposeHeaders:    []string{"Content-Length"},
		MaxAge:           corsMaxAge,
	}))
}

func (s *Server) SetupRoutes() {
	// CORS first so preflights are answered before the origin check runs.
	s.useCORS()
	s.useCrossOriginProtection()

	unsecuredRouter := s.router.Group("")

	unsecuredRouter.GET("/ping", s.pingHandler)
	unsecuredRouter.POST("/login", s.Login)
	unsecuredRouter.GET("/loginMeta", s.LoginMeta)
	unsecuredRouter.POST("/register", s.Register)
	unsecuredRouter.POST("/forgot-password", s.ForgotPassword)
	unsecuredRouter.POST("/reset-password", s.ResetPassword)
	publicFileShare := unsecuredRouter.Group("/api/share")
	publicFileShare.Use(s.fileSharingRequired)
	publicFileShare.GET("/:token", s.GetShareLinkMeta)
	publicFileShare.GET("/:token/download", s.DownloadSharedFile)
	publicFolderShare := unsecuredRouter.Group("/api/share/folder")
	publicFolderShare.Use(s.folderSharingRequired)
	publicFolderShare.GET("/:token", s.GetSharedFolderContents)
	publicFolderShare.GET("/:token/browse/:subFolderUUID", s.BrowseSharedSubFolder)
	publicFolderShare.GET("/:token/file/:fileUUID", s.DownloadSharedFolderFile)
	publicFolderShare.GET("/:token/zip", s.DownloadSharedFolderZip)
	publicFolderShare.POST("/:token/upload", s.UploadToSharedFolder)
	unsecuredRouter.GET("/api/download/:token", s.DownloadWithLink)

	securedRouterV1 := s.router.Group("/v1")
	securedRouterV1.Use(s.checkSession)

	securedRouterV1.GET("/ping", s.pingHandler)

	// -- meta routes -- //
	securedRouterV1.GET("/dashboard", s.DashboardInfo)
	securedRouterV1.GET("/storage", s.GetStorage)

	// -- file routes -- //
	securedRouterV1.POST("/file", s.Upload)
	securedRouterV1.POST("/upload", s.InitUpload)
	securedRouterV1.GET("/upload/:uploadID", s.UploadStatus)
	securedRouterV1.PUT("/upload/:uploadID/chunk", s.UploadChunk)
	securedRouterV1.POST("/upload/:uploadID/complete", s.CompleteUpload)
	securedRouterV1.DELETE("/upload/:uploadID", s.CancelUpload)
	secureFileShare := securedRouterV1.Group("")
	secureFileShare.Use(s.fileSharingRequired)
	secureFileShare.POST("/file/:fileID/share", s.CreateShareLink)
	secureFileShare.GET("/file/:fileID/shares", s.ListFileShares)
	secureFileShare.GET("/shares", s.ListUserShares)
	secureFileShare.GET("/shares/expired", s.ListExpiredUserShares)
	secureFileShare.PATCH("/share/:token", s.UpdateShareLink)
	secureFileShare.DELETE("/share/:token", s.RevokeShareLink)

	secureFolderShare := securedRouterV1.Group("")
	secureFolderShare.Use(s.folderSharingRequired)
	secureFolderShare.POST("/folder/:folderID/share", s.CreateFolderShareLink)
	secureFolderShare.GET("/folder/:folderID/shares", s.ListFolderShares)
	secureFolderShare.GET("/folder-shares", s.ListUserFolderShares)
	secureFolderShare.GET("/folder-shares/expired", s.ListExpiredUserFolderShares)
	secureFolderShare.PATCH("/share/folder/:token", s.UpdateFolderShareLink)
	secureFolderShare.DELETE("/share/folder/:token", s.RevokeShareFolderLink)

	// Sharing with other users of this server (as opposed to public links).
	securedRouterV1.POST("/file/:fileID/user-shares", s.CreateFileUserShare)
	securedRouterV1.GET("/file/:fileID/user-shares", s.ListFileUserShares)
	securedRouterV1.POST("/folder/:folderID/user-shares", s.CreateFolderUserShare)
	securedRouterV1.GET("/folder/:folderID/user-shares", s.ListFolderUserShares)
	securedRouterV1.PATCH("/user-shares/:shareID", s.UpdateUserShare)
	securedRouterV1.DELETE("/user-shares/:shareID", s.DeleteUserShare)
	securedRouterV1.GET("/shared-with-me", s.ListSharedWithMe)

	securedRouterV1.GET("/file/list", s.ListFiles)
	securedRouterV1.GET("/files", s.SearchFiles)
	// Deprecated: kept for clients that predate GET /v1/files.
	securedRouterV1.GET("/folder/files/:fileName", s.SearchFilesByName)
	securedRouterV1.GET("/folder/:folderID/files/:fileName", s.SearchFilesByName)

	// The SPA reaches these by navigating (img src, <a> download links), so it
	// authenticates with the session cookie. See CreateFileDownloadLink for
	// clients without one.
	securedRouterV1.GET("/file/:fileID", s.GetFile)
	securedRouterV1.GET("/files/zip", s.DownloadFilesZip)
	securedRouterV1.POST("/file/:fileID/download-link", s.CreateFileDownloadLink)

	securedRouterV1.PATCH("/file/:fileID/move", s.MoveFile)
	securedRouterV1.PATCH("/file/:fileID/:fileName", s.UpdateFileName)
	securedRouterV1.DELETE("/file/:fileID", s.DeleteFile)
	securedRouterV1.PATCH("/file/:fileID/restore", s.RestoreFile)
	securedRouterV1.DELETE("/file/:fileID/purge", s.PurgeFile)
	securedRouterV1.DELETE("/files/bulk-delete", s.BulkDelete)
	securedRouterV1.PATCH("/files/bulk-restore", s.BulkRestore)
	securedRouterV1.PATCH("/files/bulk-move", s.BulkMove)

	// -- folder routes -- //
	securedRouterV1.POST("/folder", s.CreateFolder)
	securedRouterV1.DELETE("/folder/:folderID", s.DeleteFolder)
	securedRouterV1.PATCH("/folder/:folderID/:folderName", s.UpdateFolderName)
	securedRouterV1.GET("/folder/list/", s.ListFolderContents) // for use for getting the root folder
	securedRouterV1.GET("/folder/list/:folderID", s.ListFolderContents)
	securedRouterV1.PATCH("/folder/:folderID/restore", s.RestoreFolder)
	securedRouterV1.DELETE("/folder/:folderID/purge", s.PurgeFolder)

	// -- audit routes (admins only) -- //
	auditRoutes := securedRouterV1.Group("/audit", s.adminRequired)
	auditRoutes.GET("/events", s.ListAuditEvents)
	auditRoutes.GET("/event-types", s.ListAuditEventTypes)

	// -- trash routes -- //
	securedRouterV1.GET("/trash", s.ListTrash)
	securedRouterV1.POST("/trash/empty", s.EmptyTrash)

	// --- users routes --- //
	securedRouterV1.POST("/logout", s.sessionRequired, s.Logout)
	securedRouterV1.GET("/user/profile", s.GetProfile)
	securedRouterV1.GET("/users", s.adminRequired, s.GetUsers)
	securedRouterV1.GET("/users/deleted", s.adminRequired, s.GetDeletedUsers)
	securedRouterV1.DELETE("/users/:userID", s.adminRequired, s.DeleteUser)
	securedRouterV1.DELETE("/users/:userID/purge", s.adminRequired, s.PurgeUser)
	securedRouterV1.POST("/user", s.adminRequired, s.CreateUser)
	securedRouterV1.PUT("/user/profile", s.UpdateProfile)
	securedRouterV1.PATCH("/user/:userID", s.UpdateProfile)
	securedRouterV1.PATCH("/user/password", s.sessionRequired, s.UpdatePassword)
	securedRouterV1.POST("/user/:userID/send-reset-email", s.adminRequired, s.AdminSendPasswordReset)
	securedRouterV1.POST("/user/:userID/restore", s.adminRequired, s.RestoreUser)

	// Managing credentials needs a signed-in session (see sessionRequired).
	credentialRoutes := securedRouterV1.Group("/user", s.sessionRequired)
	credentialRoutes.GET("/sessions", s.ListSessions)
	credentialRoutes.DELETE("/sessions/:sessionID", s.RevokeSession)
	credentialRoutes.DELETE("/sessions", s.RevokeOtherSessions)
	credentialRoutes.GET("/tokens", s.ListAPITokens)
	credentialRoutes.POST("/tokens", s.CreateAPIToken)
	credentialRoutes.DELETE("/tokens/:tokenID", s.RevokeAPIToken)
}

func (s *Server) Run(address string) error {
	srv := &http.Server{
		Addr:              address,
		Handler:           s.router,
		ReadHeaderTimeout: readHeaderTimeout,
	}
	return srv.ListenAndServe()
}

// pingHandler is a simple handler to check if the server is running.
func (s *Server) pingHandler(c *gin.Context) {
	respond(c, http.StatusOK, "pong", nil)
}
