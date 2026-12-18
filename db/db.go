package db

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"

	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/shared"

	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
)

var DB *sqlx.DB

// defaultSSLMode keeps the pre-existing behavior; set DB_SSLMODE (e.g.
// "require", "verify-full") for databases that are not on a trusted network.
const defaultSSLMode = "disable"

func isDevEnv() bool {
	// Insecure default credentials are tolerated only under APP_ENV=dev.
	return shared.GetEnv(shared.ENVAPPENV, "") == shared.APPENVDEV
}

// requireEnvUnlessDev returns the value of key. When unset it returns
// devDefault under APP_ENV=dev and an error everywhere else, so a production
// deployment can never silently run with a well-known credential.
func requireEnvUnlessDev(key, devDefault string) (string, error) {
	if v := shared.GetEnv(key, ""); v != "" {
		return v, nil
	}
	if isDevEnv() {
		return devDefault, nil
	}
	return "", fmt.Errorf("%s must be set unless %s=%s", key, shared.ENVAPPENV, shared.APPENVDEV)
}

func Connect() error {
	host := shared.GetEnv("DB_HOST", "localhost")
	port := shared.GetEnv("DB_PORT", "5432")
	dbname := shared.GetEnv("DB_DATABASE", "avenue")
	sslMode := shared.GetEnv("DB_SSLMODE", defaultSSLMode)

	user, userErr := requireEnvUnlessDev("DB_USER", "user")
	password, passwordErr := requireEnvUnlessDev("DB_PASSWORD", "secret")
	if err := errors.Join(userErr, passwordErr); err != nil {
		return fmt.Errorf("db: %w", err)
	}

	// A URL escapes the credentials, so passwords containing spaces or quotes
	// don't corrupt a key=value DSN.
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, password),
		Host:     net.JoinHostPort(host, port),
		Path:     "/" + dbname,
		RawQuery: url.Values{"sslmode": {sslMode}}.Encode(),
	}

	var err error
	DB, err = sqlx.Open("postgres", dsn.String())
	if err != nil {
		return fmt.Errorf("db: open: %w", err)
	}

	if err = DB.Ping(); err != nil {
		return fmt.Errorf("db: ping: %w", err)
	}

	logger.Infof("connected to postgres at %s:%s/%s", host, port, dbname)
	return nil
}

// requireRowsAffected turns an Exec result into sql.ErrNoRows when the
// statement matched nothing, so callers can map it to a 404.
func requireRowsAffected(res sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("unable to run statement: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("unable to check rows affected: %w", err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
