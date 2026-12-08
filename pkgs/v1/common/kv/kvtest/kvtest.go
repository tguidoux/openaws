// Package kvtest provides a conformance suite that every kv.Store
// implementation must pass, plus helpers to build stores for domain tests.
package kvtest

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// Run executes the conformance suite against stores built by newStore.
func Run(t *testing.T, newStore func(t *testing.T) kv.Store) {
	t.Run("GetMissing", func(t *testing.T) {
		s := newStore(t)
		err := s.View(func(r kv.Reader) error {
			_, err := r.Get("b", "missing")
			return err
		})
		assert.ErrorIs(t, err, kv.ErrNotFound)
	})

	t.Run("PutGetDelete", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error { return tx.Put("b", "k", []byte("v")) }))
		var got []byte
		require.NoError(t, s.View(func(r kv.Reader) error {
			var err error
			got, err = r.Get("b", "k")
			return err
		}))
		assert.Equal(t, "v", string(got))

		require.NoError(t, s.Update(func(tx kv.Tx) error { return tx.Delete("b", "k") }))
		err := s.View(func(r kv.Reader) error { _, err := r.Get("b", "k"); return err })
		assert.ErrorIs(t, err, kv.ErrNotFound)
	})

	t.Run("BucketsAreIsolated", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error { return tx.Put("a", "k", []byte("1")) }))
		err := s.View(func(r kv.Reader) error { _, err := r.Get("b", "k"); return err })
		assert.ErrorIs(t, err, kv.ErrNotFound)
	})

	t.Run("ListPrefixSorted", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			for _, k := range []string{"/app/c", "/app/a", "/other", "/app/b/x"} {
				if err := tx.Put("p", k, []byte(k)); err != nil {
					return err
				}
			}
			return tx.Put("q", "/app/z", []byte("z"))
		}))
		var entries []kv.Entry
		require.NoError(t, s.View(func(r kv.Reader) error {
			var err error
			entries, err = r.List("p", "/app/")
			return err
		}))
		keys := make([]string, len(entries))
		for i, e := range entries {
			keys[i] = e.Key
			assert.Equal(t, e.Key, string(e.Value))
		}
		assert.Equal(t, []string{"/app/a", "/app/b/x", "/app/c"}, keys)
	})

	t.Run("ListPrefixWithNULSeparator", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			for _, k := range []string{"a\x00one", "a\x00two", "ab\x00x", "a", "b\x00y"} {
				if err := tx.Put("n", k, []byte(k)); err != nil {
					return err
				}
			}
			return nil
		}))
		require.NoError(t, s.View(func(r kv.Reader) error {
			entries, err := r.List("n", "a\x00")
			require.NoError(t, err)
			keys := make([]string, len(entries))
			for i, e := range entries {
				keys[i] = e.Key
			}
			assert.Equal(t, []string{"a\x00one", "a\x00two"}, keys)
			v, err := r.Get("n", "a\x00two")
			require.NoError(t, err)
			assert.Equal(t, "a\x00two", string(v))
			return nil
		}))
	})

	// The same keys through Scan and ScanReverse: the key bounds are sent to
	// the store the same way for every method, and a backend that encodes
	// them as text (PostgreSQL rejects NUL bytes in text) fails here.
	t.Run("ScanPrefixWithNULSeparator", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			for _, k := range []string{"a\x00one", "a\x00two", "ab\x00x", "a", "b\x00y"} {
				if err := tx.Put("n", k, []byte(k)); err != nil {
					return err
				}
			}
			return nil
		}))
		require.NoError(t, s.View(func(r kv.Reader) error {
			var keys []string
			require.NoError(t, r.Scan("n", "a\x00", func(e kv.Entry, _ func(string)) error {
				keys = append(keys, e.Key)
				return nil
			}))
			assert.Equal(t, []string{"a\x00one", "a\x00two"}, keys)

			keys = nil
			require.NoError(t, r.ScanReverse("n", "a\x00", func(e kv.Entry, _ func(string)) error {
				keys = append(keys, e.Key)
				return nil
			}))
			assert.Equal(t, []string{"a\x00two", "a\x00one"}, keys)

			// An empty prefix over keys that start with a NUL-bearing one.
			keys = nil
			require.NoError(t, r.Scan("n", "", func(e kv.Entry, _ func(string)) error {
				keys = append(keys, e.Key)
				return nil
			}))
			assert.Equal(t, []string{"a", "a\x00one", "a\x00two", "ab\x00x", "b\x00y"}, keys)
			return nil
		}))
	})

	t.Run("ListPrefixHighBytes", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			for _, k := range []string{"é/1", "é/2", "f"} {
				if err := tx.Put("u", k, []byte(k)); err != nil {
					return err
				}
			}
			return nil
		}))
		require.NoError(t, s.View(func(r kv.Reader) error {
			entries, err := r.List("u", "é/")
			assert.Len(t, entries, 2)
			return err
		}))
	})

	t.Run("RollbackOnError", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error { return tx.Put("b", "keep", []byte("1")) }))
		boom := errors.New("boom")
		err := s.Update(func(tx kv.Tx) error {
			if err := tx.Put("b", "new", []byte("2")); err != nil {
				return err
			}
			if err := tx.Delete("b", "keep"); err != nil {
				return err
			}
			return boom
		})
		assert.ErrorIs(t, err, boom)
		require.NoError(t, s.View(func(r kv.Reader) error {
			_, err := r.Get("b", "keep")
			assert.NoError(t, err)
			_, err = r.Get("b", "new")
			assert.ErrorIs(t, err, kv.ErrNotFound)
			return nil
		}))
	})

	t.Run("ReadYourWritesInTx", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			require.NoError(t, tx.Put("b", "x/1", []byte("1")))
			v, err := tx.Get("b", "x/1")
			require.NoError(t, err)
			assert.Equal(t, "1", string(v))
			entries, err := tx.List("b", "x/")
			require.NoError(t, err)
			assert.Len(t, entries, 1)
			require.NoError(t, tx.Delete("b", "x/1"))
			_, err = tx.Get("b", "x/1")
			assert.ErrorIs(t, err, kv.ErrNotFound)
			return nil
		}))
	})

	t.Run("ScanStopsEarly", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			for i := range 50 {
				if err := tx.Put("s", fmt.Sprintf("k%03d", i), []byte{byte(i)}); err != nil {
					return err
				}
			}
			return nil
		}))
		require.NoError(t, s.View(func(r kv.Reader) error {
			var seen []string
			err := r.Scan("s", "", func(e kv.Entry, _ func(string)) error {
				seen = append(seen, e.Key)
				if len(seen) == 5 {
					return kv.ErrStopScan
				}
				return nil
			})
			assert.ErrorIs(t, err, kv.ErrStopScan)
			assert.Equal(t, []string{"k000", "k001", "k002", "k003", "k004"}, seen)
			return nil
		}))
	})

	t.Run("ScanPrefixAndOrder", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			for _, k := range []string{"/app/c", "/app/a", "/other", "/app/b/x", "/app/a\x00z"} {
				if err := tx.Put("p", k, []byte(k)); err != nil {
					return err
				}
			}
			return tx.Put("q", "/app/z", []byte("z"))
		}))
		require.NoError(t, s.View(func(r kv.Reader) error {
			var keys []string
			require.NoError(t, r.Scan("p", "/app/", func(e kv.Entry, _ func(string)) error {
				keys = append(keys, e.Key)
				assert.Equal(t, e.Key, string(e.Value))
				return nil
			}))
			assert.Equal(t, []string{"/app/a", "/app/a\x00z", "/app/b/x", "/app/c"}, keys)
			return nil
		}))
	})

	// skip jumps the scan over keys the caller does not need. The keys it
	// skips over must not be visited, and the ones after must be, in order.
	t.Run("ScanSkipJumpsForward", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			for _, k := range []string{"a/1", "a/2", "a/3", "b/1", "b/2", "c/1", "c/2", "c/3", "d/1"} {
				if err := tx.Put("k", k, []byte(k)); err != nil {
					return err
				}
			}
			return nil
		}))
		require.NoError(t, s.View(func(r kv.Reader) error {
			var seen []string
			// List the first key of every folder: after "a/1" skip to "b/",
			// after "b/1" skip to "c/", and so on.
			require.NoError(t, r.Scan("k", "", func(e kv.Entry, skip func(string)) error {
				seen = append(seen, e.Key)
				folder := e.Key[:1]
				if folder < "d" {
					skip(string(folder[0]+1) + "/")
				}
				return nil
			}))
			assert.Equal(t, []string{"a/1", "b/1", "c/1", "d/1"}, seen)
			return nil
		}))
	})

	t.Run("ScanReverseSkipJumpsBackward", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			for _, k := range []string{"a/1", "a/2", "a/3", "b/1", "b/2", "c/1", "c/2", "c/3", "d/1"} {
				if err := tx.Put("k", k, []byte(k)); err != nil {
					return err
				}
			}
			return nil
		}))
		require.NoError(t, s.View(func(r kv.Reader) error {
			var seen []string
			var err error
			// Walking down from "d/1": skip to "c/" lands on "c/3" (the
			// key it skipped from is not repeated), then "b/2", then "a/3";
			// the caller stops once the last folder is listed.
			err = r.ScanReverse("k", "", func(e kv.Entry, skip func(string)) error {
				seen = append(seen, e.Key)
				folder := e.Key[:1]
				if folder == "a" {
					return kv.ErrStopScan
				}
				skip(folder + "/")
				return nil
			})
			assert.ErrorIs(t, err, kv.ErrStopScan)
			assert.Equal(t, []string{"d/1", "c/3", "b/2", "a/3"}, seen)
			return nil
		}))
	})

	// A skip past the end of the range ends the scan.
	t.Run("ScanSkipPastRangeEnds", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			for _, k := range []string{"p/1", "p/2", "q/1"} {
				if err := tx.Put("k", k, []byte(k)); err != nil {
					return err
				}
			}
			return nil
		}))
		require.NoError(t, s.View(func(r kv.Reader) error {
			var seen []string
			require.NoError(t, r.Scan("k", "p/", func(e kv.Entry, skip func(string)) error {
				seen = append(seen, e.Key)
				skip("z")
				return nil
			}))
			assert.Equal(t, []string{"p/1"}, seen, "a skip outside the prefix ends the scan")
			return nil
		}))
	})

	t.Run("ScanReverseNewestFirst", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			for _, k := range []string{"n/0001", "n/0002", "n/0003", "n/0004", "o/0009"} {
				if err := tx.Put("r", k, []byte(k)); err != nil {
					return err
				}
			}
			return nil
		}))
		require.NoError(t, s.View(func(r kv.Reader) error {
			var keys []string
			err := r.ScanReverse("r", "n/", func(e kv.Entry, _ func(string)) error {
				keys = append(keys, e.Key)
				if len(keys) == 2 {
					return kv.ErrStopScan
				}
				return nil
			})
			assert.ErrorIs(t, err, kv.ErrStopScan)
			assert.Equal(t, []string{"n/0004", "n/0003"}, keys)
			return nil
		}))
	})

	t.Run("ScanSeesTxWrites", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Update(func(tx kv.Tx) error {
			if err := tx.Put("b", "x/1", []byte("1")); err != nil {
				return err
			}
			if err := tx.Put("b", "x/2", []byte("2")); err != nil {
				return err
			}
			return tx.Delete("b", "x/1")
		}))
		require.NoError(t, s.View(func(r kv.Reader) error {
			var keys []string
			require.NoError(t, r.Scan("b", "x/", func(e kv.Entry, _ func(string)) error { keys = append(keys, e.Key); return nil }))
			assert.Equal(t, []string{"x/2"}, keys)
			return nil
		}))
	})

	t.Run("ConcurrentUpdates", func(t *testing.T) {
		s := newStore(t)
		const n = 20
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				assert.NoError(t, s.Update(func(tx kv.Tx) error {
					return tx.Put("c", fmt.Sprintf("k%02d", i), []byte("v"))
				}))
			}(i)
		}
		wg.Wait()
		require.NoError(t, s.View(func(r kv.Reader) error {
			entries, err := r.List("c", "")
			assert.Len(t, entries, n)
			return err
		}))
	})
}
