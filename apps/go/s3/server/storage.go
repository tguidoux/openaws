package main

import (
	"context"
	"fmt"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	kvbadger "github.com/tguidoux/openaws/pkgs/v1/common/kv/badger"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	kvpostgres "github.com/tguidoux/openaws/pkgs/v1/common/kv/postgres"
	kvsqlite "github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
	_ "modernc.org/sqlite"
)

// storage bundles the kv store and credential store for the configured
// backend. Close releases the underlying database.
type storage struct {
	kv          kv.Store
	credentials credentials.CredentialStore
	data        s3.DataStore
	close       func() error
}

// openStorage opens the backend selected by cfg.StorageType. OpenS3 data and
// credentials live in the same database (same layout as ssm-server).
func openStorage(cfg S3Config) (*storage, error) {
	s, err := openMetadata(cfg)
	if err != nil {
		return nil, err
	}
	data, err := openDataStore(cfg)
	if err != nil {
		_ = s.close()
		return nil, err
	}
	s.data = data
	return s, nil
}

// openDataStore opens the object body backend selected by cfg.DataStorage.
func openDataStore(cfg S3Config) (s3.DataStore, error) {
	typ := cfg.DataStorage.Type
	if typ == "" {
		typ = "filesystem"
		if cfg.StorageType == "" || cfg.StorageType == "memory" {
			typ = "memory"
		}
	}
	if typ == "memory" {
		return s3.NewMemoryData(), nil
	}
	path := cfg.DataStorage.Path
	if path == "" {
		path = "/data/s3-objects"
	}
	return s3.NewFilesystemData(path)
}

// openMetadata opens the kv and credential stores.
func openMetadata(cfg S3Config) (*storage, error) {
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

// seedInitialBuckets creates s3.initialBuckets that do not exist yet.
func seedInitialBuckets(engine *s3.Engine, buckets []InitialBucket, log logger.LoggerInterface) {
	ctx := context.Background()
	for _, b := range buckets {
		if _, err := engine.CreateBucket(ctx, b.Name, ""); err != nil && !s3.IsCode(err, s3.CodeBucketAlreadyOwnedByYou) {
			log.Fatalf("failed to create initial bucket %q: %v", b.Name, err)
		}
		if b.Versioning != "" {
			if err := engine.PutBucketVersioning(ctx, b.Name, b.Versioning); err != nil {
				log.Fatalf("failed to set versioning on initial bucket %q: %v", b.Name, err)
			}
		}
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
		if _, err := store.Import(label, ic.AccessKeyID, ic.SecretAccessKey, region, accountID); err != nil {
			log.Fatalf("failed to import initial credential %q: %v", label, err)
		}
		log.Infof("imported initial credential %q (accessKeyId: %s)", label, ic.AccessKeyID)
	}
}
