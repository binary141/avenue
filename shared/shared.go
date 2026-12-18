package shared

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/binary141/avenue/logger"
)

type cookieStr string

const (
	SESSIONCOOKIENAME      cookieStr = "session_id"
	USERCOOKIENAME         cookieStr = "user_id"
	ROOTFOLDERID                     = "c32af1cc-aba9-4878-a305-5006dc7a5b76"
	DEFAULTMAXFILESIZE     int64     = 209715200
	DEFAULTUPLOADCHUNKSIZE int64     = 16 * 1024 * 1024

	DEFAULTUPLOADDIR = "./avenuectl/temp/"

	// Environment variable names read in more than one place.
	ENVUPLOADDIR           = "UPLOAD_DIR"
	ENVENABLEFILESHARING   = "ENABLE_FILE_SHARING"
	ENVENABLEFOLDERSHARING = "ENABLE_FOLDER_SHARING"
	ENVUPLOADCHUNKSIZE     = "UPLOAD_CHUNK_SIZE"
	ENVMAXFILEBYTESIZE     = "MAX_FILE_BYTE_SIZE"
	ENVREGISTRATIONENABLED = "REGISTRATION_ENABLED"
	ENVAPPENV              = "APP_ENV"
	ENVALLOWEDORIGINS      = "ALLOWED_ORIGINS"
	ENVTRUSTEDPROXIES      = "TRUSTED_PROXIES"

	// APP_ENV values. An unset APP_ENV means production.
	APPENVDEV        = "dev"
	APPENVPRODUCTION = "production"

	// CONTENTSNIFFLEN is how many leading bytes http.DetectContentType
	// considers; reading more is wasted work.
	CONTENTSNIFFLEN = 512

	DEFAULTPAGE      = 1
	DEFAULTPAGELIMIT = 50
	MAXPAGELIMIT     = 200
)

func GetEnvBool(key string, defaultVal bool) bool {
	envKey := os.Getenv(key)
	if envKey == "" {
		return defaultVal
	}
	val, err := strconv.ParseBool(envKey)
	if err != nil {
		logger.Warnf("unable to parse env %s=%q as bool, using default %t: %v", key, envKey, defaultVal, err)
		return defaultVal
	}
	return val
}

func GetEnvInt64(key string, defaultVal int64) int64 {
	envKey := os.Getenv(key)

	if envKey == "" {
		return defaultVal
	}

	castedKey, err := strconv.ParseInt(envKey, 10, 64)
	if err != nil {
		logger.Warnf("unable to parse env %s=%q as int, using default %d: %v", key, envKey, defaultVal, err)
		return defaultVal
	}
	return castedKey
}

// GetEnvDuration parses key as a Go duration string (e.g. "5m", "720h"),
// falling back to defaultVal if key is unset or invalid.
func GetEnvDuration(key string, defaultVal time.Duration) time.Duration {
	envKey := os.Getenv(key)
	if envKey == "" {
		return defaultVal
	}

	dur, err := time.ParseDuration(envKey)
	if err != nil {
		logger.Warnf("unable to parse env %s=%q as duration, using default %s: %v", key, envKey, defaultVal, err)
		return defaultVal
	}
	return dur
}

// GetEnvList splits the comma separated value of key, trimming whitespace and
// dropping blank entries. It returns a non-nil empty slice when key is unset.
func GetEnvList(key string) []string {
	raw := strings.Split(os.Getenv(key), ",")
	items := make([]string, 0, len(raw))
	for _, item := range raw {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// IsProduction reports whether the app runs in production mode, which is the
// default when APP_ENV is unset.
func IsProduction() bool {
	return GetEnv(ENVAPPENV, APPENVPRODUCTION) == APPENVPRODUCTION
}

func GetEnv(key string, defaultVal string) string {
	envKey := os.Getenv(key)

	if envKey == "" {
		return defaultVal
	}

	return envKey
}

// stringFromContext returns the value stored under key, which the auth
// middleware sets; name only labels the error.
func stringFromContext(ctx context.Context, key cookieStr, name string) (string, error) {
	val := ctx.Value(key)
	if val == nil {
		return "", fmt.Errorf("no %s in context", name)
	}
	return fmt.Sprint(val), nil
}

func GetUserIDFromContext(ctx context.Context) (string, error) {
	return stringFromContext(ctx, USERCOOKIENAME, "user id")
}

func GetSessionIDFromContext(ctx context.Context) (string, error) {
	return stringFromContext(ctx, SESSIONCOOKIENAME, "session id")
}

// ParsePagination validates page/limit query params, defaulting and
// clamping them to sane values, and returns the corresponding SQL
// LIMIT/OFFSET pair.
func ParsePagination(pageStr, limitStr string) (int, int, int) {
	page, err := strconv.Atoi(pageStr)
	if err != nil || page < 1 {
		page = DEFAULTPAGE
	}

	limit, err := strconv.Atoi(limitStr)
	if err != nil || limit < 1 {
		limit = DEFAULTPAGELIMIT
	}
	limit = min(limit, MAXPAGELIMIT)

	offset := (page - 1) * limit

	return page, limit, offset
}
