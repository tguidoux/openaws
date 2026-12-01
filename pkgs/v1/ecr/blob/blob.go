// Package blob stores image blobs (layers, configs) content-addressed by
// digest. Blobs are shared across repositories (cross-repo mount), so the
// store has no reference counting: reachability is computed from the
// manifests in the kv store and unreferenced blobs are removed by the
// registry's garbage collector (pkgs/v1/ecr gc.go).
//
// Three implementations ship: memory (tests, storageType=memory default),
// filesystem (the default for persistent deployments) and S3 (any
// S3-compatible endpoint: AWS S3, MinIO, ...). They share a conformance
// suite in tests.
package blob

import (
	"errors"
	"io"
)

// ErrNotFound is returned when a blob does not exist.
var ErrNotFound = errors.New("blob: not found")

// ErrInvalidDigest is returned when a digest is not a well-formed
// "sha256:<64 lowercase hex>". Stores reject such digests before touching
// the backend, so a digest can never address anything outside the store.
var ErrInvalidDigest = errors.New("blob: invalid digest")

// Store stores blobs content-addressed by digest. Implementations must be
// safe for concurrent use.
type Store interface {
	// Put streams data into the store and returns the digest it computed
	// (sha256:<hex>). The caller supplies the expected digest when it knows
	// it (uploads verify against it); implementations may ignore it and
	// always compute the digest themselves.
	Put(expected string, r io.Reader) (digest string, size int64, err error)
	// Get returns a ReadCloser over the blob's content.
	Get(digest string) (io.ReadCloser, error)
	// Has reports whether the blob exists.
	Has(digest string) (bool, error)
	// Size returns the size of the blob in bytes.
	Size(digest string) (int64, error)
	// Delete removes the blob. Deleting a missing blob is not an error.
	Delete(digest string) error
	// List returns every stored digest.
	List() ([]string, error)
	// Close releases resources held by the store.
	Close() error
}
