package main

import (
	"embed"

	"avenue/backend/db"
	"avenue/backend/email"
	"avenue/backend/handlers"
	"avenue/backend/logger"
	"avenue/backend/shared"
	"avenue/backend/sweeper"
)

const listenAddr = ":8080"

var frontendFS embed.FS

func configureEmail() {
	sender, err := email.NewSESSender()
	if err != nil {
		logger.Warnf("email sender not configured: %v", err)
		return
	}
	email.Default = sender
}

func main() {
	if err := db.Connect(); err != nil {
		logger.Errorf("db connect: %v", err)
		return
	}

	if err := db.RunMigrations(); err != nil {
		logger.Errorf("db migrations: %v", err)
		return
	}

	if err := db.UpsertRootUser(); err != nil {
		logger.Warnf("upsert root user: %v", err)
	}

	configureEmail()

	server := handlers.SetupServer()

	if err := shared.CheckBlobRootWritable(server.FS()); err != nil {
		logger.Errorf("uploads directory is not writable (UPLOAD_DIR=%s): %v", shared.GetEnv("UPLOAD_DIR", shared.DEFAULTUPLOADDIR), err)
		return
	}

	sweeper.Start(server.FS())
	sweeper.StartSessionSweeper()
	sweeper.StartUploadSessionSweeper(server.FS())

	server.SetupRoutes()

	if shared.GetEnv("APP_ENV", "production") == "production" {
		server.ServeUI(frontendFS)
	}

	if err := server.Run(listenAddr); err != nil {
		logger.Errorf("server exited: %v", err)
	}
}
