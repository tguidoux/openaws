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
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
	_ "modernc.org/sqlite"
)

// storage bundles the kv store, credential store and blob store for the
// configured backend. Close releases the underlying database.
type storage struct {
	kv          kv.Store
	credentials credentials.CredentialStore
	blobs        blob.Store
	close       func() error
}

// openStorage opens the backend selected by cfg.StorageType. OpenECR data and
// credentials live in the same database (same layout as ssm-server); image
// blobs live in the blob store selected by cfg.BlobStorage (memory when
// storageType is memory and no type is set, filesystem otherwise).
func openStorage(cfg EcrConfig) (*storage, error) {
	var s *storage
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
		s = &storage{kv: store, credentials: creds, close: db.Close}

	case "badger":
		store, err := kvbadger.Open(cfg.BadgerPath)
		if err != nil {
			return nil, err
		}
		s = &storage{kv: store, credentials: credentials.NewBadgerCredentialStore(store.DB()), close: store.Close}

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
		s = &storage{kv: store, credentials: creds, close: db.Close}

	default:
		s = &storage{kv: memory.New(), credentials: credentials.NewMemoryCredentialStore(), close: func() error { return nil }}
	}

	blobs, err := openBlobStore(cfg)
	if err != nil {
		_ = s.close()
		return nil, err
	}
	s.blobs = blobs
	return s, nil
}

// openBlobStore opens the blob backend selected by cfg.BlobStorage.
func openBlobStore(cfg EcrConfig) (blob.Store, error) {
	switch cfg.BlobStorage.Type {
	case "memory":
		return blob.NewMemory(), nil
	case "s3":
		return blob.NewS3(context.Background(), blob.S3Config{
			Endpoint: cfg.BlobStorage.S3.Endpoint, Bucket: cfg.BlobStorage.S3.Bucket,
			Region: cfg.BlobStorage.S3.Region, Prefix: cfg.BlobStorage.S3.Prefix,
			AccessKeyID: cfg.BlobStorage.S3.AccessKeyID, SecretAccessKey: cfg.BlobStorage.S3.SecretAccessKey,
			UsePathStyle: cfg.BlobStorage.S3.UsePathStyle,
		})
	case "filesystem":
		return blob.NewFilesystem(cfg.BlobStorage.Path)
	default:
		// Default: memory with memory storage, filesystem otherwise.
		if cfg.StorageType == "" || cfg.StorageType == "memory" {
			return blob.NewMemory(), nil
		}
		path := cfg.BlobStorage.Path
		if path == "" {
			path = "/data/ecr-blobs"
		}
		return blob.NewFilesystem(path)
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
