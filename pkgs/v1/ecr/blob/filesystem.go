package blob

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Memory is an in-memory Store (tests, and the default when the server runs
// with storageType=memory).
type Memory struct {
	mu    sync.RWMutex
	blobs map[string][]byte
}

// NewMemory creates an in-memory blob store.
func NewMemory() *Memory { return &Memory{blobs: map[string][]byte{}} }

// Put implements Store.
func (m *Memory) Put(expected string, r io.Reader) (string, int64, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", 0, err
	}
	digest := Digest(data)
	if expected != "" && expected != digest {
		return "", 0, fmt.Errorf("blob: digest mismatch: got %s, want %s", digest, expected)
	}
	m.mu.Lock()
	m.blobs[digest] = data
	m.mu.Unlock()
	return digest, int64(len(data)), nil
}

// Get implements Store.
func (m *Memory) Get(digest string) (io.ReadCloser, error) {
	m.mu.RLock()
	data, ok := m.blobs[digest]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrNotFound
	}
	return io.NopCloser(strings.NewReader(string(data))), nil
}

// Has implements Store.
func (m *Memory) Has(digest string) (bool, error) {
	m.mu.RLock()
	_, ok := m.blobs[digest]
	m.mu.RUnlock()
	return ok, nil
}

// Size implements Store.
func (m *Memory) Size(digest string) (int64, error) {
	m.mu.RLock()
	data, ok := m.blobs[digest]
	m.mu.RUnlock()
	if !ok {
		return 0, ErrNotFound
	}
	return int64(len(data)), nil
}

// Delete implements Store.
func (m *Memory) Delete(digest string) error {
	m.mu.Lock()
	delete(m.blobs, digest)
	m.mu.Unlock()
	return nil
}

// List implements Store.
func (m *Memory) List() ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.blobs))
	for d := range m.blobs {
		out = append(out, d)
	}
	return out, nil
}

// Close implements Store.
func (m *Memory) Close() error { return nil }

// Filesystem is a Store backed by a directory: one file per digest under
// <root>/sha256/<first2>/<rest>.
type Filesystem struct {
	root string
	mu   sync.Mutex
}

// NewFilesystem creates a filesystem blob store rooted at dir (created when
// missing).
func NewFilesystem(dir string) (*Filesystem, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("blob: creating %s: %w", dir, err)
	}
	return &Filesystem{root: dir}, nil
}

// path returns the file path of a digest.
func (f *Filesystem) path(digest string) string {
	algo, hex := SplitDigest(digest)
	if len(hex) < 3 {
		// Not a valid digest: keep it out of the sharded tree so it can
		// never collide with real content.
		return filepath.Join(f.root, "invalid", digest)
	}
	return filepath.Join(f.root, algo, hex[:2], hex[2:])
}

// Put implements Store. The data is streamed to a temporary file and renamed
// into place, so readers never see a partial blob.
func (f *Filesystem) Put(expected string, r io.Reader) (string, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tmpDir := filepath.Join(f.root, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return "", 0, err
	}
	tmp, err := os.CreateTemp(tmpDir, ".upload-*")
	if err != nil {
		return "", 0, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), r)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", 0, err
	}
	digest := "sha256:" + hex.EncodeToString(h.Sum(nil))
	if expected != "" && expected != digest {
		return "", 0, fmt.Errorf("blob: digest mismatch: got %s, want %s", digest, expected)
	}
	dst := f.path(digest)
	if _, err := os.Stat(dst); err == nil {
		// Already present: the content is content-addressed, so an existing
		// blob with the same digest is the same content.
		return digest, n, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return "", 0, err
	}
	return digest, n, nil
}

// Get implements Store.
func (f *Filesystem) Get(digest string) (io.ReadCloser, error) {
	file, err := os.Open(f.path(digest))
	if os.IsNotExist(err) {
		return nil, ErrNotFound
	}
	return file, err
}

// Has implements Store.
func (f *Filesystem) Has(digest string) (bool, error) {
	_, err := os.Stat(f.path(digest))
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

// Size implements Store.
func (f *Filesystem) Size(digest string) (int64, error) {
	info, err := os.Stat(f.path(digest))
	if os.IsNotExist(err) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// Delete implements Store.
func (f *Filesystem) Delete(digest string) error {
	err := os.Remove(f.path(digest))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// List implements Store.
func (f *Filesystem) List() ([]string, error) {
	var out []string
	algoDir := filepath.Join(f.root, "sha256")
	entries, err := os.ReadDir(algoDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, prefix := range entries {
		if !prefix.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(algoDir, prefix.Name()))
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			if file.IsDir() || strings.HasPrefix(file.Name(), ".") {
				continue
			}
			out = append(out, "sha256:"+prefix.Name()+file.Name())
		}
	}
	return out, nil
}

// Close implements Store.
func (f *Filesystem) Close() error { return nil }

// Digest returns the sha256 digest of data ("sha256:<hex>").
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// SplitDigest splits "algo:hex" into its parts.
func SplitDigest(digest string) (algo, hex string) {
	algo, hex, _ = strings.Cut(digest, ":")
	return algo, hex
}

// ValidDigest reports whether digest is a well-formed "<algo>:<64 hex>".
func ValidDigest(digest string) bool {
	algo, hex := SplitDigest(digest)
	if algo != "sha256" || len(hex) != 64 {
		return false
	}
	for _, c := range hex {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}
