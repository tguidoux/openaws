// Package memory provides an in-memory kv.Store. Data is lost on exit.
package memory

import (
	"bytes"
	"sort"
	"strings"
	"sync"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// Store is an in-memory kv.Store guarded by a single RWMutex.
type Store struct {
	mu      sync.RWMutex
	buckets map[string]map[string][]byte
}

// New creates an empty in-memory store.
func New() *Store {
	return &Store{buckets: make(map[string]map[string][]byte)}
}

// View implements kv.Store.
func (s *Store) View(fn func(r kv.Reader) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return fn(&tx{store: s})
}

// Update implements kv.Store. Writes are buffered and applied only if fn
// succeeds, which gives rollback semantics without copying the whole map.
func (s *Store) Update(fn func(t kv.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := &tx{store: s, writes: make(map[string]map[string][]byte)}
	if err := fn(t); err != nil {
		return err
	}
	for bucket, keys := range t.writes {
		b := s.buckets[bucket]
		if b == nil {
			b = make(map[string][]byte)
			s.buckets[bucket] = b
		}
		for k, v := range keys {
			if v == nil {
				delete(b, k)
			} else {
				b[k] = v
			}
		}
	}
	return nil
}

// Close implements kv.Store.
func (s *Store) Close() error { return nil }

// tx overlays buffered writes (nil value = tombstone) on top of the store.
type tx struct {
	store  *Store
	writes map[string]map[string][]byte
}

func (t *tx) Get(bucket, key string) ([]byte, error) {
	if w, ok := t.writes[bucket]; ok {
		if v, ok := w[key]; ok {
			if v == nil {
				return nil, kv.ErrNotFound
			}
			return bytes.Clone(v), nil
		}
	}
	v, ok := t.store.buckets[bucket][key]
	if !ok {
		return nil, kv.ErrNotFound
	}
	return bytes.Clone(v), nil
}

func (t *tx) List(bucket, prefix string) ([]kv.Entry, error) {
	var out []kv.Entry
	err := t.Scan(bucket, prefix, func(e kv.Entry, _ func(string)) error {
		out = append(out, e)
		return nil
	})
	return out, err
}

// Scan implements kv.Reader. Matching keys are sorted before fn is called
// so entries are always visited in key order.
func (t *tx) Scan(bucket, prefix string, fn func(e kv.Entry, skip func(string)) error) error {
	return t.scan(bucket, prefix, fn, false)
}

// ScanReverse implements kv.Reader.
func (t *tx) ScanReverse(bucket, prefix string, fn func(e kv.Entry, skip func(string)) error) error {
	return t.scan(bucket, prefix, fn, true)
}

func (t *tx) scan(bucket, prefix string, fn func(e kv.Entry, skip func(string)) error, reverse bool) error {
	merged := make(map[string][]byte)
	for k, v := range t.store.buckets[bucket] {
		if strings.HasPrefix(k, prefix) {
			merged[k] = v
		}
	}
	for k, v := range t.writes[bucket] {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		if v == nil {
			delete(merged, k)
		} else {
			merged[k] = v
		}
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// skip jumps over the keys the caller does not need: the next key is
	// found by binary search instead of walking the list.
	i := 0
	step := 1
	if reverse {
		i, step = len(keys)-1, -1
	}
	skipped := false
	skip := func(key string) {
		skipped = true
		if reverse {
			i = sort.SearchStrings(keys, key) - 1
		} else {
			i = sort.SearchStrings(keys, key)
		}
	}
	for i >= 0 && i < len(keys) {
		if err := fn(kv.Entry{Key: keys[i], Value: bytes.Clone(merged[keys[i]])}, skip); err != nil {
			return err
		}
		if skipped {
			skipped = false
			continue
		}
		i += step
	}
	return nil
}

func (t *tx) Put(bucket, key string, value []byte) error {
	w := t.writes[bucket]
	if w == nil {
		w = make(map[string][]byte)
		t.writes[bucket] = w
	}
	if value == nil {
		value = []byte{}
	}
	w[key] = bytes.Clone(value)
	return nil
}

func (t *tx) Delete(bucket, key string) error {
	w := t.writes[bucket]
	if w == nil {
		w = make(map[string][]byte)
		t.writes[bucket] = w
	}
	w[key] = nil
	return nil
}
