// Package postgres provides a PostgreSQL-backed kv.Store using a single table.
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// Store is a kv.Store persisted in a PostgreSQL "kv" table.
// Write transactions are serialized with a mutex so Update behaves like the
// SQLite backend; reads run concurrently through the pgx connection pool.
type Store struct {
	db      *sql.DB
	writeMu sync.Mutex
}

// Open opens (or creates) a PostgreSQL database at dsn, verifies the
// connection, and returns both the kv store and the underlying *sql.DB so
// other components (e.g. credentials) can share the connection.
func Open(dsn string) (*Store, *sql.DB, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("opening postgres database: %w", err)
	}
	s, err := New(db)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	return s, db, nil
}

// New wraps an existing *sql.DB and creates the kv table if needed.
//
// Keys are stored as BYTEA, not TEXT: domain packages use NUL bytes as key
// separators, which PostgreSQL TEXT cannot hold, and BYTEA comparisons are
// memcmp-based, matching the SQLite backend's BINARY semantics without
// depending on the database collation.
func New(db *sql.DB) (*Store, error) {
	const schema = `CREATE TABLE IF NOT EXISTS kv (
		bucket TEXT NOT NULL,
		key    BYTEA NOT NULL,
		value  BYTEA NOT NULL,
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
	ctx := context.Background()
	sqlTx, err := s.db.BeginTx(ctx, nil)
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
	err := r.q.QueryRow(`SELECT value FROM kv WHERE bucket = $1 AND key = $2`, bucket, []byte(key)).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, kv.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s/%s: %w", bucket, key, err)
	}
	return v, nil
}

// List uses a byte-range scan (key >= prefix AND key < prefixEnd); BYTEA
// comparison is memcmp-based, so keys containing NUL bytes — used as
// separators by domain packages — behave exactly like the SQLite backend.
func (r *reader) List(bucket, prefix string) ([]kv.Entry, error) {
	var out []kv.Entry
	err := r.Scan(bucket, prefix, func(e kv.Entry, _ func(string)) error {
		out = append(out, e)
		return nil
	})
	return out, err
}

// Scan implements kv.Reader. Rows are streamed from a server-side cursor.
func (r *reader) Scan(bucket, prefix string, fn func(e kv.Entry, skip func(string)) error) error {
	return r.scan(bucket, prefix, fn, false)
}

// ScanReverse implements kv.Reader.
func (r *reader) ScanReverse(bucket, prefix string, fn func(e kv.Entry, skip func(string)) error) error {
	return r.scan(bucket, prefix, fn, true)
}

// scan lists the entries of bucket whose key starts with prefix. The key
// bounds are passed as bytes: the kv.key column is BYTEA because domain
// packages use NUL bytes as key separators, and a string argument would be
// sent as text, which PostgreSQL rejects when it holds a NUL byte.
//
// When fn skips, the current cursor is closed and a new one is opened at
// the requested key, so the keys in between are never read.
func (r *reader) scan(bucket, prefix string, fn func(e kv.Entry, skip func(string)) error, reverse bool) error {
	// bound restricts the range to one side of a key: "" is no restriction.
	// A forward scan resumes at or after the key it skipped to; a reverse
	// scan walks downwards, so it resumes strictly before it.
	bound := ""
	for {
		resume := ""
		skipped := false
		skip := func(key string) { resume, skipped = key, true }
		if err := r.scanFrom(bucket, prefix, bound, reverse, fn, skip, func() bool { return skipped }); err != nil {
			return err
		}
		if !skipped {
			return nil
		}
		bound = resume
	}
}

// scanFrom reads the entries of prefix on the side of bound (the whole range
// when bound is "") and calls fn until the range ends or fn skips.
func (r *reader) scanFrom(bucket, prefix, bound string, reverse bool, fn func(e kv.Entry, skip func(string)) error, skip func(string), skipped func() bool) error {
	// Every cursor reads inside [prefix, prefixEnd). A forward scan that
	// skipped resumes at "bound": the lower bound is the tighter of the two,
	// never both (two lower bounds make the database seek to the looser one
	// and walk forward).
	order := "ASC"
	lower, upper := prefix, ""
	if end, ok := prefixEnd(prefix); ok {
		upper = end
	}
	if bound != "" {
		if reverse {
			// Walking downwards: resume strictly before the key.
			upper = bound
			order = "DESC"
		} else if bound > lower {
			lower = bound
		}
	} else if reverse {
		order = "DESC"
	}
	cond, args := "key >= $2", []any{[]byte(lower)}
	if upper != "" {
		cond += fmt.Sprintf(" AND key < $%d", len(args)+2)
		args = append(args, []byte(upper))
	}
	query := fmt.Sprintf("SELECT key, value FROM kv WHERE bucket = $1 AND %s ORDER BY key %s", cond, order)
	rows, err := r.q.Query(query, append([]any{bucket}, args...)...)
	if err != nil {
		return fmt.Errorf("listing %s/%s: %w", bucket, prefix, err)
	}
	defer rows.Close()
	for rows.Next() {
		var e kv.Entry
		var key []byte
		if err := rows.Scan(&key, &e.Value); err != nil {
			return fmt.Errorf("scanning %s: %w", bucket, err)
		}
		e.Key = string(key)
		if !strings.HasPrefix(e.Key, prefix) {
			continue
		}
		if err := fn(e, skip); err != nil {
			return err
		}
		// fn skipped: stop reading this cursor; the caller opens a new one
		// at the requested key.
		if skipped() {
			return nil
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
		`INSERT INTO kv (bucket, key, value) VALUES ($1, $2, $3)
		 ON CONFLICT(bucket, key) DO UPDATE SET value = excluded.value`,
		bucket, []byte(key), value)
	if err != nil {
		return fmt.Errorf("writing %s/%s: %w", bucket, key, err)
	}
	return nil
}

func (t *tx) Delete(bucket, key string) error {
	if _, err := t.tx.Exec(`DELETE FROM kv WHERE bucket = $1 AND key = $2`, bucket, []byte(key)); err != nil {
		return fmt.Errorf("deleting %s/%s: %w", bucket, key, err)
	}
	return nil
}

// prefixEnd returns the smallest string greater than every string with the
// given prefix, or false when no such bound exists (empty or all 0xff).
func prefixEnd(prefix string) (string, bool) {
	b := []byte(prefix)
	i := len(b) - 1
	for i >= 0 && b[i] == 0xff {
		i--
	}
	if i < 0 {
		return "", false
	}
	b[i]++
	return string(b[:i+1]), true
}
