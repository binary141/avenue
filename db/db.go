package db

import (
	"errors"
	"fmt"

	"avenue/backend/logger"
	"avenue/backend/shared"

	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
)

var DB *sqlx.DB

// devAppEnv is the APP_ENV value under which insecure default credentials are
// tolerated.
const devAppEnv = "dev"

// defaultSSLMode keeps the pre-existing behavior; set DB_SSLMODE (e.g.
// "require", "verify-full") for databases that are not on a trusted network.
const defaultSSLMode = "disable"

func isDevEnv() bool {
	return shared.GetEnv("APP_ENV", "") == devAppEnv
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
	return "", fmt.Errorf("%s must be set unless APP_ENV=%s", key, devAppEnv)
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

	dsn := fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		host, port, user, password, dbname, sslMode,
	)

	var err error
	DB, err = sqlx.Open("postgres", dsn)
	if err != nil {
		return fmt.Errorf("db: open: %w", err)
	}

	if err = DB.Ping(); err != nil {
		return fmt.Errorf("db: ping: %w", err)
	}

	logger.Infof("connected to postgres at %s:%s/%s", host, port, dbname)
	return nil
}
