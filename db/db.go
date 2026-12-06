package db

import (
	"fmt"
	"os"

	"avenue/backend/logger"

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
	return os.Getenv("APP_ENV") == devAppEnv
}

// requireEnvUnlessDev returns the value of key. When unset it returns
// devDefault under APP_ENV=dev and an error everywhere else, so a production
// deployment can never silently run with a well-known credential.
func requireEnvUnlessDev(key, devDefault string) (string, error) {
	if v := os.Getenv(key); v != "" {
		return v, nil
	}
	if isDevEnv() {
		return devDefault, nil
	}
	return "", fmt.Errorf("%s must be set unless APP_ENV=%s", key, devAppEnv)
}

func Connect() error {
	host := getenv("DB_HOST", "localhost")
	port := getenv("DB_PORT", "5432")
	dbname := getenv("DB_DATABASE", "avenue")
	sslMode := getenv("DB_SSLMODE", defaultSSLMode)

	user, err := requireEnvUnlessDev("DB_USER", "user")
	if err != nil {
		return fmt.Errorf("db: %w", err)
	}
	password, err := requireEnvUnlessDev("DB_PASSWORD", "secret")
	if err != nil {
		return fmt.Errorf("db: %w", err)
	}

	dsn := fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		host, port, user, password, dbname, sslMode,
	)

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

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
