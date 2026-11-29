package main

import (
	"fmt"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	kvbadger "github.com/tguidoux/openaws/pkgs/v1/common/kv/badger"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	kvpostgres "github.com/tguidoux/openaws/pkgs/v1/common/kv/postgres"
	kvsqlite "github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"

	_ "modernc.org/sqlite"
)

// storage bundles the kv store (metrics) and the credential store for the
// configured backend. Close releases the underlying database.
type storage struct {
	kv          kv.Store
	credentials credentials.CredentialStore
	close       func() error
}

// openStorage opens the backend selected by cloudwatch.storageType. Metrics
// and credentials live in the same database (same pattern as ssm).
func openStorage(cfg CloudwatchConfig) (*storage, error) {
	switch cfg.StorageType {
	case "sqlite":
		store, db, err := kvsqlite.Open(cfg.SQLitePath)
		if err != nil {
			return nil, err
		}
		creds, err := credentials.NewSQLiteCredentialStore(db)
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("creating SQLite credential store: %w", err)
		}
		return &storage{kv: store, credentials: creds, close: db.Close}, nil

	case "badger":
		store, err := kvbadger.Open(cfg.BadgerPath)
		if err != nil {
			return nil, err
		}
		return &storage{kv: store, credentials: credentials.NewBadgerCredentialStore(store.DB()), close: store.Close}, nil

	case "postgres":
		store, db, err := kvpostgres.Open(cfg.PostgresDSN)
		if err != nil {
			return nil, err
		}
		creds, err := credentials.NewPostgresCredentialStore(db)
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("creating Postgres credential store: %w", err)
		}
		return &storage{kv: store, credentials: creds, close: db.Close}, nil

	default:
		return &storage{kv: memory.New(), credentials: credentials.NewMemoryCredentialStore(), close: func() error { return nil }}, nil
	}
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
		account := ic.AccountID
		if account == "" {
			account = accountID
		}
		if _, err := store.Import(label, ic.AccessKeyID, ic.SecretAccessKey, region, account); err != nil {
			log.Fatalf("failed to import initial credential %q: %v", label, err)
		}
		log.Infof("imported initial credential %q (accessKeyId: %s, account: %s)", label, ic.AccessKeyID, account)
	}
}
