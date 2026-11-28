package main

import (
	"database/sql"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"

	_ "modernc.org/sqlite"
)

// newCredentialStore opens the credential store selected by
// tickets.storageType ("memory" or "sqlite") and returns a close function.
func newCredentialStore(cfg TicketsConfig, log logger.LoggerInterface) (credentials.CredentialStore, func()) {
	if cfg.StorageType != "sqlite" {
		return credentials.NewMemoryCredentialStore(), func() {}
	}
	db, err := sql.Open("sqlite", cfg.SQLitePath)
	if err != nil {
		log.Fatalf("failed to open SQLite database: %v", err)
	}
	store, err := credentials.NewSQLiteCredentialStore(db)
	if err != nil {
		db.Close()
		log.Fatalf("failed to create SQLite credential store: %v", err)
	}
	return store, func() { db.Close() }
}

// seedInitialCredentials imports auth.initialCredentials, skipping access keys
// that already exist (e.g. after a restart with persistent storage).
func seedInitialCredentials(store credentials.CredentialStore, cfg AuthConfig, region, accountID string, log logger.LoggerInterface) {
	for _, ic := range cfg.InitialCredentials {
		if existing, err := store.GetByAccessKeyID(ic.AccessKeyID); err == nil && existing != nil {
			continue
		}
		label := ic.Label
		if label == "" {
			label = "imported"
		}
		if _, err := store.Import(label, ic.AccessKeyID, ic.SecretAccessKey, region, accountID); err != nil {
			log.Fatalf("failed to import initial credential %q: %v", label, err)
		}
		log.Infof("imported initial credential %q (accessKeyId: %s)", label, ic.AccessKeyID)
	}
}
