package s3

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ErrDataNotFound is returned by a DataStore for a missing object body.
var ErrDataNotFound = errors.New("s3: object data not found")

// DataStore stores object bodies (and multipart upload parts) by opaque ID.
// Only metadata lives in the kv store. Implementations must be safe for
// concurrent use.
type DataStore interface {
	// Put streams r into a new body stored under id and returns its size.
	Put(id string, r io.Reader) (int64, error)
	// Open returns a seekable reader over the body (range requests).
	Open(id string) (io.ReadSeekCloser, error)
	// Delete removes the body. Deleting a missing body is not an error.
	Delete(id string) error
	// List returns every stored ID (garbage collection).
	List() ([]string, error)
	// Close releases resources held by the store.
	Close() error
}

// MemoryData is an in-memory DataStore (tests, storageType=memory).
type MemoryData struct {
	mu   sync.RWMutex
	data map[string][]byte
}

// NewMemoryData creates an in-memory data store.
func NewMemoryData() *MemoryData { return &MemoryData{data: map[string][]byte{}} }

// Put implements DataStore.
func (m *MemoryData) Put(id string, r io.Reader) (int64, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	m.data[id] = b
	m.mu.Unlock()
	return int64(len(b)), nil
}

// Open implements DataStore.
func (m *MemoryData) Open(id string) (io.ReadSeekCloser, error) {
	m.mu.RLock()
	b, ok := m.data[id]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrDataNotFound
	}
	return nopSeekCloser{bytes.NewReader(b)}, nil
}

// Delete implements DataStore.
func (m *MemoryData) Delete(id string) error {
	m.mu.Lock()
	delete(m.data, id)
	m.mu.Unlock()
	return nil
}

// List implements DataStore.
func (m *MemoryData) List() ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.data))
	for id := range m.data {
		out = append(out, id)
	}
	return out, nil
}

// Close implements DataStore.
func (m *MemoryData) Close() error { return nil }

type nopSeekCloser struct{ *bytes.Reader }

func (nopSeekCloser) Close() error { return nil }

// FilesystemData is a DataStore backed by a directory: one file per ID under
// <root>/<id[:2]>/<id>. Bodies are written to a temporary file and renamed
// into place, so readers never see a partial body.
type FilesystemData struct {
	root string
}

// NewFilesystemData creates a filesystem data store rooted at dir (created
// when missing).
func NewFilesystemData(dir string) (*FilesystemData, error) {
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0o755); err != nil {
		return nil, fmt.Errorf("s3: creating data directory %s: %w", dir, err)
	}
	return &FilesystemData{root: dir}, nil
}

func (f *FilesystemData) path(id string) (string, error) {
	if len(id) < 3 || strings.ContainsAny(id, `/\.`) {
		return "", fmt.Errorf("s3: invalid data id %q", id)
	}
	return filepath.Join(f.root, id[:2], id), nil
}

// Put implements DataStore.
func (f *FilesystemData) Put(id string, r io.Reader) (int64, error) {
	dst, err := f.path(id)
	if err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(filepath.Join(f.root, "tmp"), ".put-*")
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, r)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return 0, err
	}
	return n, os.Rename(tmp.Name(), dst)
}

// Open implements DataStore.
func (f *FilesystemData) Open(id string) (io.ReadSeekCloser, error) {
	p, err := f.path(id)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(p)
	if os.IsNotExist(err) {
		return nil, ErrDataNotFound
	}
	return file, err
}

// Delete implements DataStore.
func (f *FilesystemData) Delete(id string) error {
	p, err := f.path(id)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// List implements DataStore.
func (f *FilesystemData) List() ([]string, error) {
	var out []string
	dirs, err := os.ReadDir(f.root)
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		if !d.IsDir() || d.Name() == "tmp" {
			continue
		}
		files, err := os.ReadDir(filepath.Join(f.root, d.Name()))
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			if !file.IsDir() {
				out = append(out, file.Name())
			}
		}
	}
	return out, nil
}

// Close implements DataStore.
func (f *FilesystemData) Close() error { return nil }
