package db

import (
	"fmt"

	"avenue/backend/logger"
	"avenue/backend/shared"

	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
)

var DB *sqlx.DB

func Connect() error {
	host := shared.GetEnv("DB_HOST", "localhost")
	port := shared.GetEnv("DB_PORT", "5432")
	user := shared.GetEnv("DB_USER", "user")
	password := shared.GetEnv("DB_PASSWORD", "secret")
	dbname := shared.GetEnv("DB_DATABASE", "avenue")

	dsn := fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
		host, port, user, password, dbname,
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
