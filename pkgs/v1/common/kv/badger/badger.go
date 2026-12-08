// Package badger provides a BadgerDB-backed kv.Store.
package badger

import (
	"errors"
	"fmt"

	"github.com/dgraph-io/badger/v4"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// keyPrefix namespaces kv data so other components (e.g. credentials) can
// share the same Badger database.
const keyPrefix = "kv:"

// Store is a kv.Store persisted in BadgerDB.
type Store struct {
	db   *badger.DB
	owns bool
}

// Open opens (or creates) a Badger database in dir. The returned store owns
// the database and closes it on Close.
func Open(dir string) (*Store, error) {
	opts := badger.DefaultOptions(dir).WithLogger(nil).WithCompression(0)
	db, err := badger.Open(opts)
	if err != nil {
		return nil, fmt.Errorf("opening badger database %s: %w", dir, err)
	}
	return &Store{db: db, owns: true}, nil
}

// New wraps an existing Badger database. Close does not close db.
func New(db *badger.DB) *Store {
	return &Store{db: db}
}

// DB returns the underlying Badger database for sharing.
func (s *Store) DB() *badger.DB { return s.db }

// View implements kv.Store.
func (s *Store) View(fn func(r kv.Reader) error) error {
	return s.db.View(func(txn *badger.Txn) error {
		return fn(&tx{txn: txn})
	})
}

// Update implements kv.Store. Conflicting concurrent transactions are
// retried a few times, matching Badger's optimistic concurrency model.
func (s *Store) Update(fn func(t kv.Tx) error) error {
	var err error
	for range 5 {
		err = s.db.Update(func(txn *badger.Txn) error {
			return fn(&tx{txn: txn})
		})
		if !errors.Is(err, badger.ErrConflict) {
			return err
		}
	}
	return err
}

// Close implements kv.Store.
func (s *Store) Close() error {
	if s.owns {
		return s.db.Close()
	}
	return nil
}

func fullKey(bucket, key string) []byte {
	return []byte(keyPrefix + bucket + "\x00" + key)
}

type tx struct {
	txn *badger.Txn
}

func (t *tx) Get(bucket, key string) ([]byte, error) {
	item, err := t.txn.Get(fullKey(bucket, key))
	if errors.Is(err, badger.ErrKeyNotFound) {
		return nil, kv.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s/%s: %w", bucket, key, err)
	}
	return item.ValueCopy(nil)
}

func (t *tx) List(bucket, prefix string) ([]kv.Entry, error) {
	var out []kv.Entry
	err := t.Scan(bucket, prefix, func(e kv.Entry, _ func(string)) error {
		out = append(out, e)
		return nil
	})
	return out, err
}

// Scan implements kv.Reader.
func (t *tx) Scan(bucket, prefix string, fn func(e kv.Entry, skip func(string)) error) error {
	return t.scan(bucket, prefix, fn, false)
}

// ScanReverse implements kv.Reader.
func (t *tx) ScanReverse(bucket, prefix string, fn func(e kv.Entry, skip func(string)) error) error {
	return t.scan(bucket, prefix, fn, true)
}

func (t *tx) scan(bucket, prefix string, fn func(e kv.Entry, skip func(string)) error, reverse bool) error {
	bucketPrefix := []byte(keyPrefix + bucket + "\x00")
	scan := append(append([]byte{}, bucketPrefix...), prefix...)
	opts := badger.IteratorOptions{Prefix: scan, PrefetchValues: true, PrefetchSize: 100}
	opts.Reverse = reverse
	it := t.txn.NewIterator(opts)
	defer it.Close()
	// A reverse iterator is positioned at the end of the range: seek to the
	// first key after it.
	seek := scan
	if reverse {
		seek = prefixEnd(scan)
	}
	// skip seeks the iterator to the key, so the keys in between are never
	// read. A reverse iterator walks downwards: seeking to the key would
	// read it again, so it seeks to the key after it.
	skipped := false
	skip := func(key string) {
		skipped = true
		if reverse {
			seek = append(append([]byte{}, bucketPrefix...), key+"\x00"...)
		} else {
			seek = append(append([]byte{}, bucketPrefix...), key...)
		}
	}
	// advance moves to the key to read next: the one skip sought to, or
	// the next one in order.
	advance := func() bool {
		if skipped {
			skipped = false
			it.Seek(seek)
		} else {
			it.Next()
		}
		return it.ValidForPrefix(scan)
	}
	for it.Seek(seek); it.ValidForPrefix(scan); {
		item := it.Item()
		v, err := item.ValueCopy(nil)
		if err != nil {
			return fmt.Errorf("reading %s: %w", bucket, err)
		}
		if err := fn(kv.Entry{Key: string(item.Key()[len(bucketPrefix):]), Value: v}, skip); err != nil {
			return err
		}
		if !advance() {
			break
		}
	}
	return nil
}

// prefixEnd returns the smallest key greater than every key with the given
// prefix (the prefix itself when it is all 0xff, which cannot be exceeded).
func prefixEnd(prefix []byte) []byte {
	end := append([]byte{}, prefix...)
	for i := len(end) - 1; i >= 0; i-- {
		if end[i] < 0xff {
			end[i]++
			return end[:i+1]
		}
	}
	return prefix
}

func (t *tx) Put(bucket, key string, value []byte) error {
	if value == nil {
		value = []byte{}
	}
	return t.txn.Set(fullKey(bucket, key), value)
}

func (t *tx) Delete(bucket, key string) error {
	return t.txn.Delete(fullKey(bucket, key))
}
