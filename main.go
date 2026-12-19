package main

import (
	"embed"
	"fmt"
	"io/fs"
	"os"

	"github.com/binary141/avenue/db"
	"github.com/binary141/avenue/email"
	"github.com/binary141/avenue/handlers"
	"github.com/binary141/avenue/logger"
	"github.com/binary141/avenue/shared"
	"github.com/binary141/avenue/sweeper"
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
	sweeper.StartAuditSweeper()
	sweeper.StartUserPurgeSweeper(server.FS())

	server.SetupRoutes()

	// Only a build with the "prod" tag embeds the frontend. Without it the API
	// runs alone (dev uses the Vite server), so skip ServeUI rather than
	// answering "/" with a 500.
	if _, err := fs.Stat(frontendFS, "dist/index.html"); err == nil {
		if err := server.ServeUI(frontendFS); err != nil {
			return fmt.Errorf("serve ui: %w", err)
		}
	} else {
		logger.Infof("no embedded frontend in this build; serving the API only")
	}

	if err := server.Run(listenAddr); err != nil {
		return fmt.Errorf("server exited: %w", err)
	}
	return nil
}
