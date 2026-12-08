// Package sqlite provides a SQLite-backed kv.Store using a single table.
package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// Store is a kv.Store persisted in a SQLite "kv" table.
// Write transactions are serialized with a mutex to avoid SQLITE_BUSY under
// concurrent writers; reads run concurrently thanks to WAL mode.
type Store struct {
	db      *sql.DB
	writeMu sync.Mutex
}

// Open opens (or creates) a SQLite database at path, enables WAL mode, and
// returns both the kv store and the underlying *sql.DB so other components
// (e.g. credentials) can share the connection.
func Open(path string) (*Store, *sql.DB, error) {
	db, err := OpenDB(path)
	if err != nil {
		return nil, nil, err
	}
	s, err := New(db)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	return s, db, nil
}

// connectionPragmas are applied by the driver to every pooled connection (a
// plain db.Exec("PRAGMA ...") only reaches one of them):
//   - busy_timeout: wait for a lock instead of failing with SQLITE_BUSY;
//   - journal_mode WAL: readers do not block the writer;
//   - synchronous NORMAL: in WAL mode a commit no longer waits for an fsync
//     (only checkpoints do). Still crash-safe for the database; a power loss
//     can only drop the last commits. On slow disks this turns each write from
//     an fsync (hundreds of ms) into a memory write.
//   - _txlock=immediate: transactions take the write lock when they begin,
//     so two read-then-write transactions cannot deadlock into SQLITE_BUSY.
const connectionPragmas = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate"

// OpenDB opens (or creates) the SQLite database at path with the pragmas
// every openaws service needs, applied on every connection of the pool.
func OpenDB(path string) (*sql.DB, error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	db, err := sql.Open("sqlite", path+sep+connectionPragmas)
	if err != nil {
		return nil, fmt.Errorf("opening sqlite database %s: %w", path, err)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("opening sqlite database %s: %w", path, err)
	}
	return db, nil
}

// New wraps an existing *sql.DB and creates the kv table if needed.
func New(db *sql.DB) (*Store, error) {
	const schema = `CREATE TABLE IF NOT EXISTS kv (
		bucket TEXT NOT NULL,
		key    TEXT NOT NULL,
		value  BLOB NOT NULL,
		PRIMARY KEY (bucket, key)
	)`
	if _, err := db.Exec(schema); err != nil {
		return nil, fmt.Errorf("creating kv table: %w", err)
	}
	return &Store{db: db}, nil
}

// View implements kv.Store.
func (s *Store) View(fn func(r kv.Reader) error) error {
	return fn(&reader{q: s.db})
}

// Update implements kv.Store.
func (s *Store) Update(fn func(t kv.Tx) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	sqlTx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", err)
	}
	if err := fn(&tx{reader: reader{q: sqlTx}, tx: sqlTx}); err != nil {
		_ = sqlTx.Rollback()
		return err
	}
	if err := sqlTx.Commit(); err != nil {
		return fmt.Errorf("committing transaction: %w", err)
	}
	return nil
}

// Close is a no-op: the *sql.DB is owned by the caller of Open/New.
func (s *Store) Close() error { return nil }

type querier interface {
	QueryRow(query string, args ...any) *sql.Row
	Query(query string, args ...any) (*sql.Rows, error)
}

type reader struct {
	q querier
}

func (r *reader) Get(bucket, key string) ([]byte, error) {
	var v []byte
	err := r.q.QueryRow(`SELECT value FROM kv WHERE bucket = ? AND key = ?`, bucket, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, kv.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s/%s: %w", bucket, key, err)
	}
	return v, nil
}

// List uses a byte-range scan rather than substr()/LIKE: SQLite string
// functions are undefined for text containing NUL bytes, which domain
// packages use as key separators, while BINARY comparisons are memcmp-based.
func (r *reader) List(bucket, prefix string) ([]kv.Entry, error) {
	var out []kv.Entry
	err := r.Scan(bucket, prefix, func(e kv.Entry) error {
		out = append(out, e)
		return nil
	})
	return out, err
}

// Scan implements kv.Reader. Rows are streamed: only the entries fn accepts
// are read from the database, so a caller that stops early does not pay for
// the rest of the range.
func (r *reader) Scan(bucket, prefix string, fn func(kv.Entry) error) error {
	return r.scan(bucket, prefix, fn, false)
}

// ScanReverse implements kv.Reader.
func (r *reader) ScanReverse(bucket, prefix string, fn func(kv.Entry) error) error {
	return r.scan(bucket, prefix, fn, true)
}

func (r *reader) scan(bucket, prefix string, fn func(kv.Entry) error, reverse bool) error {
	order := "ASC"
	if reverse {
		order = "DESC"
	}
	query := fmt.Sprintf(`SELECT key, value FROM kv WHERE bucket = ?1 AND key >= ?2 ORDER BY key %s`, order)
	args := []any{bucket, prefix}
	if end, ok := prefixEnd(prefix); ok {
		query = fmt.Sprintf(`SELECT key, value FROM kv WHERE bucket = ?1 AND key >= ?2 AND key < ?3 ORDER BY key %s`, order)
		args = append(args, end)
	}
	rows, err := r.q.Query(query, args...)
	if err != nil {
		return fmt.Errorf("listing %s/%s: %w", bucket, prefix, err)
	}
	defer rows.Close()
	for rows.Next() {
		var e kv.Entry
		if err := rows.Scan(&e.Key, &e.Value); err != nil {
			return fmt.Errorf("scanning %s: %w", bucket, err)
		}
		if !strings.HasPrefix(e.Key, prefix) {
			continue
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

type tx struct {
	reader
	tx *sql.Tx
}

func (t *tx) Put(bucket, key string, value []byte) error {
	if value == nil {
		value = []byte{}
	}
	_, err := t.tx.Exec(
		`INSERT INTO kv (bucket, key, value) VALUES (?, ?, ?)
		 ON CONFLICT(bucket, key) DO UPDATE SET value = excluded.value`,
		bucket, key, value)
	if err != nil {
		return fmt.Errorf("writing %s/%s: %w", bucket, key, err)
	}
	return nil
}

func (t *tx) Delete(bucket, key string) error {
	if _, err := t.tx.Exec(`DELETE FROM kv WHERE bucket = ? AND key = ?`, bucket, key); err != nil {
		return fmt.Errorf("deleting %s/%s: %w", bucket, key, err)
	}
	return nil
}

// prefixEnd returns the smallest string greater than every string with the
// given prefix, or false when no such bound exists (empty or all 0xff).
func prefixEnd(prefix string) (string, bool) {
	b := []byte(prefix)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xff {
			b[i]++
			return string(b[:i+1]), true
		}
	}
	return "", false
}
