package db

import (
	"embed"
	"fmt"
	"path"
	"strings"

	"github.com/binary141/avenue/logger"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

func RunMigrations() error {
	if err := ensureMigrationsTable(); err != nil {
		return fmt.Errorf("migrations: ensure table: %w", err)
	}

	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("migrations: read dir: %w", err)
	}

	// ReadDir returns entries sorted by name, which is the order to apply them.
	for _, entry := range entries {
		if entry.IsDir() || path.Ext(entry.Name()) != ".sql" {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".sql")

		var applied bool
		err := DB.QueryRow("SELECT EXISTS(SELECT 1 FROM migrations WHERE name = $1)", name).Scan(&applied)
		if err != nil {
			return fmt.Errorf("migrations: check %s: %w", name, err)
		}
		if applied {
			continue
		}

		file := path.Join("migrations", entry.Name())
		sql, err := migrationFS.ReadFile(file)
		if err != nil {
			return fmt.Errorf("migrations: read %s: %w", file, err)
		}

		if err := applyMigration(name, string(sql)); err != nil {
			return fmt.Errorf("migrations: apply %s: %w", name, err)
		}

		logger.Infof("migration applied: %s", name)
	}

	return nil
}

func ensureMigrationsTable() error {
	_, err := DB.Exec(`CREATE TABLE IF NOT EXISTS migrations (
		name       VARCHAR(255) PRIMARY KEY,
		applied_at TIMESTAMP NOT NULL DEFAULT now()
	)`)
	return err
}

// applyMigration runs a migration and records it in one transaction, so a
// failure between the two can't leave a half-applied, unrecorded migration
// that fails again on the next boot.
func applyMigration(name, body string) error {
	tx, err := DB.Begin()
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(body); err != nil {
		return fmt.Errorf("exec: %w", err)
	}

	if _, err := tx.Exec("INSERT INTO migrations (name) VALUES ($1)", name); err != nil {
		return fmt.Errorf("record: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
