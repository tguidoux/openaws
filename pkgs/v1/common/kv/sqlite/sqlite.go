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
	err := r.Scan(bucket, prefix, func(e kv.Entry, _ func(string)) error {
		out = append(out, e)
		return nil
	})
	return out, err
}

// Scan implements kv.Reader. Rows are streamed: only the entries fn accepts
// are read from the database, so a caller that stops early does not pay for
// the rest of the range.
func (r *reader) Scan(bucket, prefix string, fn func(e kv.Entry, skip func(string)) error) error {
	return r.scan(bucket, prefix, fn, false)
}

// ScanReverse implements kv.Reader.
func (r *reader) ScanReverse(bucket, prefix string, fn func(e kv.Entry, skip func(string)) error) error {
	return r.scan(bucket, prefix, fn, true)
}

// scan streams the entries of bucket under prefix. When fn skips, the
// current cursor is closed and a new one is opened at the requested key, so
// the keys in between are never read.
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
		// The next cursor starts clean: a skip that does not move forward
		// would otherwise loop forever.
		if reverse && resume >= bound && bound != "" || !reverse && resume <= bound {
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
	// never both. Two lower bounds make SQLite seek to the looser one and
	// walk forward, which costs a row per step instead of one seek.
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
	cond, args := "key >= ?", []any{lower}
	if upper != "" {
		cond += " AND key < ?"
		args = append(args, upper)
	}
	query := fmt.Sprintf("SELECT key, value FROM kv WHERE bucket = ? AND %s ORDER BY key %s", cond, order)
	rows, err := r.q.Query(query, append([]any{bucket}, args...)...)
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
