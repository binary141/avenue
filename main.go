package main

import (
	"embed"
	"fmt"
	"os"

	"avenue/backend/db"
	"avenue/backend/email"
	"avenue/backend/handlers"
	"avenue/backend/logger"
	"avenue/backend/shared"
	"avenue/backend/sweeper"
)

const listenAddr = ":8080"

var frontendFS embed.FS

func main() {
	if err := run(); err != nil {
		logger.Errorf("fatal: %v", err)
		os.Exit(1)
	}
}

// run starts the server and returns the error that stopped it, so main can
// exit non-zero (letting supervisors and orchestrators see the failure).
func run() error {
	if err := db.Connect(); err != nil {
		return fmt.Errorf("db connect: %w", err)
	}

	if err := db.RunMigrations(); err != nil {
		return fmt.Errorf("db migrations: %w", err)
	}

	if err := db.UpsertRootUser(); err != nil {
		logger.Warnf("upsert root user: %v", err)
	}

	sender, err := email.NewSESSender()
	if err != nil {
		logger.Warnf("email sender not configured: %v", err)
	} else {
		email.Default = sender
	}

	server := handlers.SetupServer()

	if err := shared.CheckBlobRootWritable(server.FS()); err != nil {
		return fmt.Errorf("uploads directory is not writable (UPLOAD_DIR=%s): %w", shared.GetEnv(shared.ENVUPLOADDIR, shared.DEFAULTUPLOADDIR), err)
	}

	sweeper.Start(server.FS())
	sweeper.StartSessionSweeper()
	sweeper.StartUploadSessionSweeper(server.FS())

	server.SetupRoutes()

	if shared.GetEnv("APP_ENV", "production") == "production" {
		if err := server.ServeUI(frontendFS); err != nil {
			return fmt.Errorf("serve ui: %w", err)
		}
	}

	if err := server.Run(listenAddr); err != nil {
		return fmt.Errorf("server exited: %w", err)
	}
	return nil
}
