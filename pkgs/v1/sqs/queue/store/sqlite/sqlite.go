// Package sqlite provides a SQLite-backed Store implementation for OpenSQS queues,
// using modernc.org/sqlite (pure Go) with WAL mode and lazy visibility timeout evaluation.
package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/store"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/types"
	_ "modernc.org/sqlite"
)

// validTableNameRe matches only safe characters for SQL identifiers.
// Queue names must match this pattern to be used as table names.
var validTableNameRe = regexp.MustCompile(`^[a-zA-Z0-9_.\-]+$`)

// SQLiteStore is a SQLite-backed implementation of the Store interface.
// It uses lazy visibility timeout evaluation (no goroutines/timers).
// Messages become visible when their visible_at timestamp is checked
// on the next ReceiveMessages call.
type SQLiteStore struct {
	mu                sync.Mutex
	db                *sql.DB
	queueName         string
	visibilityTimeout int
	serverSecret      []byte
	closed            bool

	// FIFO support
	isFifo                    bool
	contentBasedDeduplication bool
	dedupCache                map[string]time.Time
	sequenceCounter           int64

	// DLQ support
	maxReceiveCount int
	redriveFunc     store.RedriveFunc

	// Logging
	log logger.LoggerInterface

	// Message retention (seconds); 0 means use default
	messageRetentionPeriod int

	// lastMaintenance is when retention expiry last ran (throttled).
	lastMaintenance time.Time
	// notifier wakes long-polling receivers when messages become available.
	notifier store.Notifier
}

// NewSQLiteStore creates a new SQLite-backed message store.
// The db parameter should be an already-open *sql.DB connection.
// Each queue uses its own table namespace based on the queue name.
func NewSQLiteStore(db *sql.DB, queueName string, visibilityTimeout int, serverSecret []byte, cfg store.StoreConfig) (*SQLiteStore, error) {
	// Validate queue name to prevent SQL injection via table name interpolation.
	// Only alphanumeric, underscore, dot, and hyphen are allowed.
	if !validTableNameRe.MatchString(queueName) {
		return nil, fmt.Errorf("invalid queue name for SQLite table: %q", queueName)
	}

	s := &SQLiteStore{
		db:                        db,
		queueName:                 queueName,
		visibilityTimeout:         visibilityTimeout,
		serverSecret:              serverSecret,
		isFifo:                    cfg.IsFifo,
		contentBasedDeduplication: cfg.ContentBasedDeduplication,
		dedupCache:                make(map[string]time.Time),
		maxReceiveCount:           cfg.MaxReceiveCount,
		redriveFunc:               cfg.RedriveFunc,
		log:                       cfg.Log,
		messageRetentionPeriod:    cfg.MessageRetentionPeriod,
	}

	if err := s.initSchema(); err != nil {
		return nil, fmt.Errorf("failed to initialize SQLite schema: %w", err)
	}

	// For FIFO queues, load the last sequence number from the database
	// to ensure sequence numbers continue monotonically across restarts.
	if s.isFifo {
		if err := s.loadSequenceCounter(); err != nil {
			return nil, fmt.Errorf("failed to load sequence counter: %w", err)
		}
	}

	return s, nil
}

// initSchema creates the messages table if it doesn't exist.
func (s *SQLiteStore) initSchema() error {
	tableName := s.tableName()
	_, err := s.db.Exec(fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS %s (
			id TEXT PRIMARY KEY,
			queue_name TEXT NOT NULL,
			body TEXT NOT NULL,
			md5_of_body TEXT NOT NULL,
			md5_of_message_attributes TEXT NOT NULL DEFAULT '',
			message_attributes TEXT NOT NULL DEFAULT '{}',
			system_attributes TEXT NOT NULL DEFAULT '{}',
			sent_timestamp INTEGER NOT NULL,
			visible_at INTEGER NOT NULL,
			receipt_handle TEXT NOT NULL DEFAULT '',
			receive_count INTEGER NOT NULL DEFAULT 0,
			first_received_at INTEGER NOT NULL DEFAULT 0,
			sequence_number TEXT NOT NULL DEFAULT '',
			message_dedup_id TEXT NOT NULL DEFAULT '',
			message_group_id TEXT NOT NULL DEFAULT ''
		);
		CREATE INDEX IF NOT EXISTS idx_%[1]s_receipt_handle ON %[1]s (receipt_handle);
		CREATE INDEX IF NOT EXISTS idx_%[1]s_group_id ON %[1]s (message_group_id);
		-- The legacy (queue_name, visible_at) index cannot serve visible_at
		-- filters (queue_name is never constrained): every query was a full scan.
		DROP INDEX IF EXISTS idx_%[1]s_visible_at;
		-- Covering (visible_at, sent_timestamp): counts and the next-visible
		-- lookup never read the table rows.
		CREATE INDEX IF NOT EXISTS idx_%[1]s_visible ON %[1]s (visible_at, sent_timestamp);
		CREATE INDEX IF NOT EXISTS idx_%[1]s_sent ON %[1]s (sent_timestamp);
		-- Received messages only: in-flight counts, FIFO group locks and redrive.
		CREATE INDEX IF NOT EXISTS idx_%[1]s_received ON %[1]s (visible_at, sent_timestamp) WHERE receipt_handle != '';
	`, tableName))
	return err
}

// messageColumns is the column list read by scanMessage.
const messageColumns = `id, body, md5_of_body, md5_of_message_attributes, message_attributes, system_attributes,
	sent_timestamp, receive_count, first_received_at, sequence_number, message_dedup_id, message_group_id`

type rowScanner interface {
	Scan(dest ...any) error
}

// scanMessage reads one row selected with messageColumns. It returns the
// message, its receive count and its first receive time (zero if never received).
func (s *SQLiteStore) scanMessage(rows rowScanner) (*types.Message, int, time.Time, error) {
	var (
		id, body, md5OfBody, md5OfMsgAttrs, msgAttrsJSON, sysAttrsJSON string
		sentTs, receiveCount, firstReceived                            int64
		sequenceNumber, dedupID, groupID                               string
	)
	if err := rows.Scan(&id, &body, &md5OfBody, &md5OfMsgAttrs, &msgAttrsJSON, &sysAttrsJSON,
		&sentTs, &receiveCount, &firstReceived, &sequenceNumber, &dedupID, &groupID); err != nil {
		return nil, 0, time.Time{}, err
	}
	msg := &types.Message{
		MessageID:              id,
		Body:                   body,
		MD5OfBody:              md5OfBody,
		MD5OfMessageAttributes: md5OfMsgAttrs,
		SentTimestamp:          time.UnixMilli(sentTs),
		SequenceNumber:         sequenceNumber,
		MessageDeduplicationID: dedupID,
		MessageGroupID:         groupID,
	}
	if msgAttrsJSON != "" && msgAttrsJSON != "{}" {
		var attrs map[string]types.MessageAttribute
		if err := json.Unmarshal([]byte(msgAttrsJSON), &attrs); err != nil {
			s.logErrorf("sqlite: failed to unmarshal message attributes for message %s: %v", id, err)
		} else {
			msg.MessageAttributes = attrs
		}
	}
	if sysAttrsJSON != "" && sysAttrsJSON != "{}" {
		var sysAttrs map[string]types.MessageSystemAttribute
		if err := json.Unmarshal([]byte(sysAttrsJSON), &sysAttrs); err != nil {
			s.logErrorf("sqlite: failed to unmarshal system attributes for message %s: %v", id, err)
		} else {
			msg.SystemAttributes = sysAttrs
		}
	}
	var first time.Time
	if firstReceived > 0 {
		first = time.UnixMilli(firstReceived)
	}
	return msg, int(receiveCount), first, nil
}

func (s *SQLiteStore) logErrorf(format string, args ...any) {
	if s.log != nil {
		s.log.Errorf(format, args...)
	}
}

// retentionCutoff returns the send time before which messages are expired.
func (s *SQLiteStore) retentionCutoff(now time.Time) int64 {
	retention := s.messageRetentionPeriod
	if retention <= 0 {
		retention = types.DefaultMessageRetentionPeriod
	}
	return now.Add(-time.Duration(retention) * time.Second).UnixMilli()
}

// loadSequenceCounter queries the database for the highest sequence number
// and sets sequenceCounter so that new messages continue monotonically
// after a restart. Only called for FIFO queues.
func (s *SQLiteStore) loadSequenceCounter() error {
	tableName := s.tableName()
	var maxSeq sql.NullString
	err := s.db.QueryRow(fmt.Sprintf(
		`SELECT MAX(CAST(sequence_number AS INTEGER)) FROM %s WHERE sequence_number != ''`, tableName,
	)).Scan(&maxSeq)
	if err != nil {
		return fmt.Errorf("failed to query max sequence number: %w", err)
	}
	if maxSeq.Valid && maxSeq.String != "" {
		if n, err := strconv.ParseInt(maxSeq.String, 10, 64); err == nil && n > s.sequenceCounter {
			s.sequenceCounter = n
		}
	}
	return nil
}

// tableName returns the sanitized table name for this queue.
// The queue name is validated at construction time (NewSQLiteStore).
// To avoid collisions between names that differ only in non-alphanumeric
// characters (e.g. "my.queue" vs "my_queue"), we append a short hash
// of the original name to the sanitized base.
func (s *SQLiteStore) tableName() string {
	var b strings.Builder
	b.WriteString("queue_")
	for _, r := range s.queueName {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	// Append 8-char hash of the original name to prevent collisions
	h := sha256.Sum256([]byte(s.queueName))
	b.WriteByte('_')
	b.WriteString(hex.EncodeToString(h[:4]))
	return b.String()
}

// SendMessage adds a message to the queue with an optional delay.
func (s *SQLiteStore) SendMessage(ctx context.Context, msg *types.Message, delaySeconds int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return fmt.Errorf("store is closed")
	}

	// FIFO queue: deduplication and sequence number assignment
	if s.isFifo {
		s.cleanExpiredDedupEntries()

		dedupID := msg.MessageDeduplicationID
		if dedupID == "" && s.contentBasedDeduplication {
			dedupID = store.ComputeContentBasedDedupID(msg.Body)
		}

		if dedupID != "" {
			if _, exists := s.dedupCache[dedupID]; exists {
				// Duplicate within dedup window — silently accept
				return nil
			}
			s.dedupCache[dedupID] = store.Now().Add(5 * time.Minute)
		}

		s.sequenceCounter++
		msg.SequenceNumber = fmt.Sprintf("%d", s.sequenceCounter)
	}

	now := store.Now()
	visibleAt := now
	if delaySeconds > 0 {
		visibleAt = now.Add(time.Duration(delaySeconds) * time.Second)
	}

	msg.SentTimestamp = now
	msg.IsVisible = delaySeconds == 0

	// Serialize message attributes to JSON
	attrsJSON, err := json.Marshal(msg.MessageAttributes)
	if err != nil {
		return fmt.Errorf("failed to marshal message attributes: %w", err)
	}
	sysAttrsJSON, err := json.Marshal(msg.SystemAttributes)
	if err != nil {
		return fmt.Errorf("failed to marshal system attributes: %w", err)
	}

	tableName := s.tableName()
	_, err = s.db.ExecContext(ctx, fmt.Sprintf(`
		INSERT INTO %s (id, queue_name, body, md5_of_body, md5_of_message_attributes, message_attributes, system_attributes, sent_timestamp, visible_at, receipt_handle, receive_count, first_received_at, sequence_number, message_dedup_id, message_group_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, tableName),
		msg.MessageID, s.queueName, msg.Body, msg.MD5OfBody, msg.MD5OfMessageAttributes,
		string(attrsJSON), string(sysAttrsJSON),
		now.UnixMilli(), visibleAt.UnixMilli(),
		"", 0, 0,
		msg.SequenceNumber, msg.MessageDeduplicationID, msg.MessageGroupID,
	)
	if err == nil {
		// Delayed sends too: waiters re-read when the next message becomes visible.
		s.notifier.Notify()
	}
	return err
}

// deleteExpiredMessagesLocked removes messages older than the retention
// period. Called lazily from ReceiveMessages, at most once per
// store.MaintenanceInterval: expired messages are already hidden from
// receives, peeks and counts in between. The caller must hold the mutex.
func (s *SQLiteStore) deleteExpiredMessagesLocked(ctx context.Context, now time.Time) {
	if now.Sub(s.lastMaintenance) < store.MaintenanceInterval {
		return
	}
	s.lastMaintenance = now
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf(
		`DELETE FROM %s WHERE sent_timestamp < ?`, s.tableName(),
	), s.retentionCutoff(now)); err != nil {
		s.logErrorf("sqlite: failed to delete expired messages: %v", err)
	}
}

// ReceiveMessages retrieves up to maxMessages visible messages.
// Long polling waits for a send (or visibility change) on this store, or for
// the next delayed/in-flight message to become visible, whichever is first.
func (s *SQLiteStore) ReceiveMessages(ctx context.Context, maxMessages int, visibilityTimeout int, waitTimeSeconds int) ([]*types.Message, error) {
	if visibilityTimeout <= 0 {
		visibilityTimeout = s.visibilityTimeout
	}

	deadline := time.Time{}
	if waitTimeSeconds > 0 {
		deadline = store.Now().Add(time.Duration(waitTimeSeconds) * time.Second)
	}

	for {
		// Subscribe before looking so a send between the query and the wait
		// is not missed.
		wake := s.notifier.Wait()

		result, nextVisibleAt, err := s.receiveOnce(ctx, maxMessages, visibilityTimeout)
		if err != nil {
			return nil, err
		}
		if len(result) > 0 || waitTimeSeconds <= 0 {
			return result, nil
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return []*types.Message{}, nil
		}
		if nextVisibleAt > 0 {
			if untilVisible := time.Until(time.UnixMilli(nextVisibleAt)); untilVisible < remaining {
				remaining = max(untilVisible, 10*time.Millisecond)
			}
		}
		timer := time.NewTimer(remaining)
		select {
		case <-wake:
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		}
		timer.Stop()
	}
}

// receiveOnce claims up to maxMessages visible messages in one transaction.
// When none is available it returns the next time (Unix ms) a message becomes
// visible, or 0 when no message is pending.
func (s *SQLiteStore) receiveOnce(ctx context.Context, maxMessages, visibilityTimeout int) ([]*types.Message, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, 0, fmt.Errorf("store is closed")
	}

	now := store.Now()
	s.redriveIfNeededLocked(ctx)
	s.deleteExpiredMessagesLocked(ctx, now)

	tableName := s.tableName()
	nowMilli := now.UnixMilli()
	cutoff := s.retentionCutoff(now)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to begin receive transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	// Messages whose visibility timeout expired keep their old receipt_handle,
	// so only visible_at decides visibility.
	var rows *sql.Rows
	if s.isFifo {
		// Exclude groups that have an in-flight message.
		rows, err = tx.QueryContext(ctx, fmt.Sprintf(`
			SELECT %s FROM %s
			WHERE visible_at <= ? AND sent_timestamp >= ?
			  AND message_group_id NOT IN (
			      SELECT message_group_id FROM %s
			      WHERE receipt_handle != '' AND visible_at > ?
			  )
			ORDER BY sent_timestamp ASC
			LIMIT ?
		`, messageColumns, tableName, tableName), nowMilli, cutoff, nowMilli, maxMessages)
	} else {
		rows, err = tx.QueryContext(ctx, fmt.Sprintf(`
			SELECT %s FROM %s
			WHERE visible_at <= ? AND sent_timestamp >= ?
			ORDER BY sent_timestamp ASC
			LIMIT ?
		`, messageColumns, tableName), nowMilli, cutoff, maxMessages)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query messages: %w", err)
	}

	type candidate struct {
		msg           *types.Message
		receiveCount  int
		firstReceived time.Time
	}
	var candidates []candidate
	// FIFO: a single message per group in a batch.
	selectedGroups := make(map[string]bool)
	for rows.Next() {
		msg, receiveCount, firstReceived, err := s.scanMessage(rows)
		if err != nil {
			rows.Close()
			return nil, 0, fmt.Errorf("failed to scan message: %w", err)
		}
		if s.isFifo && msg.MessageGroupID != "" {
			if selectedGroups[msg.MessageGroupID] {
				continue
			}
			selectedGroups[msg.MessageGroupID] = true
		}
		candidates = append(candidates, candidate{msg: msg, receiveCount: receiveCount, firstReceived: firstReceived})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to read messages: %w", err)
	}

	if len(candidates) == 0 {
		var next sql.NullInt64
		if err := tx.QueryRowContext(ctx, fmt.Sprintf(
			`SELECT MIN(visible_at) FROM %s WHERE visible_at > ?`, tableName,
		), nowMilli).Scan(&next); err != nil {
			return nil, 0, fmt.Errorf("failed to query next visible message: %w", err)
		}
		return []*types.Message{}, next.Int64, nil
	}

	update, err := tx.PrepareContext(ctx, fmt.Sprintf(`
		UPDATE %s SET receipt_handle = ?, visible_at = ?, receive_count = ?, first_received_at = ?
		WHERE id = ?
	`, tableName))
	if err != nil {
		return nil, 0, fmt.Errorf("failed to prepare receive update: %w", err)
	}
	defer update.Close()

	newVisibleAt := now.Add(time.Duration(visibilityTimeout) * time.Second)
	result := make([]*types.Message, 0, len(candidates))
	for _, c := range candidates {
		newReceiveCount := c.receiveCount + 1
		firstReceived := c.firstReceived
		if firstReceived.IsZero() {
			firstReceived = now
		}
		receiptHandle := s.generateReceiptHandle(c.msg.MessageID, now)
		if _, err := update.ExecContext(ctx, receiptHandle, newVisibleAt.UnixMilli(), newReceiveCount,
			firstReceived.UnixMilli(), c.msg.MessageID); err != nil {
			return nil, 0, fmt.Errorf("failed to update received message: %w", err)
		}
		c.msg.ReceiptHandle = receiptHandle
		c.msg.IsVisible = false
		c.msg.ApproximateReceiveCount = newReceiveCount
		c.msg.ReceivedTimestamp = now
		c.msg.ApproximateFirstReceiveTimestamp = firstReceived
		result = append(result, c.msg)
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, fmt.Errorf("failed to commit receive: %w", err)
	}
	return result, 0, nil
}

// PeekMessages returns up to maxMessages visible messages without changing
// their state. It only reads, so it does not wait for in-progress writes.
func (s *SQLiteStore) PeekMessages(ctx context.Context, maxMessages int) ([]*types.Message, error) {
	if s.isClosed() {
		return nil, fmt.Errorf("store is closed")
	}
	now := store.Now()
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`
		SELECT %s FROM %s
		WHERE visible_at <= ? AND sent_timestamp >= ?
		ORDER BY sent_timestamp ASC
		LIMIT ?
	`, messageColumns, s.tableName()), now.UnixMilli(), s.retentionCutoff(now), maxMessages)
	if err != nil {
		return nil, fmt.Errorf("failed to query messages: %w", err)
	}
	defer rows.Close()
	result := []*types.Message{}
	for rows.Next() {
		msg, receiveCount, firstReceived, err := s.scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan message: %w", err)
		}
		msg.IsVisible = true
		msg.ApproximateReceiveCount = receiveCount
		msg.ApproximateFirstReceiveTimestamp = firstReceived
		result = append(result, msg)
	}
	return result, rows.Err()
}

func (s *SQLiteStore) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// DeleteMessageByID removes a message by its message ID.
func (s *SQLiteStore) DeleteMessageByID(ctx context.Context, messageID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("store is closed")
	}
	result, err := s.db.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id = ?`, s.tableName()), messageID)
	if err != nil {
		return fmt.Errorf("failed to delete message: %w", err)
	}
	if n, err := result.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("message %s not found", messageID)
	}
	return nil
}

// DeleteMessage removes a message by receipt handle.
func (s *SQLiteStore) DeleteMessage(ctx context.Context, receiptHandle string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return fmt.Errorf("store is closed")
	}

	tableName := s.tableName()
	result, err := s.db.ExecContext(ctx, fmt.Sprintf(
		`DELETE FROM %s WHERE receipt_handle = ?`, tableName,
	), receiptHandle)
	if err != nil {
		return fmt.Errorf("failed to delete message: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		s.logErrorf("sqlite: failed to get rows affected for delete: %v", err)
		return nil
	}
	if rows == 0 {
		return types.NewReceiptHandleIsInvalid(fmt.Sprintf("Receipt handle %s is invalid.", receiptHandle))
	}
	// Deleting an in-flight message unblocks the rest of its FIFO group.
	s.notifier.Notify()
	return nil
}

// ChangeMessageVisibility updates the visibility timeout of a message.
func (s *SQLiteStore) ChangeMessageVisibility(ctx context.Context, receiptHandle string, visibilityTimeout int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return fmt.Errorf("store is closed")
	}

	now := store.Now()
	tableName := s.tableName()

	if visibilityTimeout == 0 {
		// Immediately make visible
		result, err := s.db.ExecContext(ctx, fmt.Sprintf(`
			UPDATE %s SET visible_at = ?, receipt_handle = ''
			WHERE receipt_handle = ?
		`, tableName), now.UnixMilli(), receiptHandle)
		if err != nil {
			return fmt.Errorf("failed to change message visibility: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			s.logErrorf("sqlite: failed to get rows affected for visibility change: %v", err)
			return nil
		}
		if rows == 0 {
			return types.NewReceiptHandleIsInvalid(fmt.Sprintf("Receipt handle %s is invalid.", receiptHandle))
		}
		s.notifier.Notify()
		return nil
	}

	newVisibleAt := now.Add(time.Duration(visibilityTimeout) * time.Second)
	result, err := s.db.ExecContext(ctx, fmt.Sprintf(`
		UPDATE %s SET visible_at = ?
		WHERE receipt_handle = ?
	`, tableName), newVisibleAt.UnixMilli(), receiptHandle)
	if err != nil {
		return fmt.Errorf("failed to change message visibility: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		s.logErrorf("sqlite: failed to get rows affected for visibility change: %v", err)
		return nil
	}
	if rows == 0 {
		return types.NewReceiptHandleIsInvalid(fmt.Sprintf("Receipt handle %s is invalid.", receiptHandle))
	}
	// A shorter timeout moves the next visibility earlier than waiters expect.
	s.notifier.Notify()
	return nil
}

// ApproximateNumberOfMessages returns the count of visible messages.
func (s *SQLiteStore) ApproximateNumberOfMessages() int {
	return s.MessageCounts().Available
}

// ApproximateNumberOfMessagesNotVisible returns the count of in-flight messages.
func (s *SQLiteStore) ApproximateNumberOfMessagesNotVisible() int {
	return s.MessageCounts().InFlight
}

// ApproximateNumberOfMessagesDelayed returns the count of delayed messages.
func (s *SQLiteStore) ApproximateNumberOfMessagesDelayed() int {
	return s.MessageCounts().Delayed
}

// MessageCounts returns the three counts from one read, without taking the
// store mutex (WAL readers never wait for the writer). Messages past their
// retention period are not counted, even before they are deleted.
func (s *SQLiteStore) MessageCounts() store.MessageCounts {
	now := store.Now()
	nowMilli := now.UnixMilli()
	var available, pending, inFlight sql.NullInt64
	// available: index range on visible_at; pending (in-flight + delayed):
	// rows with visible_at > now only; in-flight: the partial index of
	// received messages.
	err := s.db.QueryRow(fmt.Sprintf(`
		SELECT
			(SELECT COUNT(*) FROM %[1]s WHERE visible_at <= ?1 AND sent_timestamp >= ?2),
			(SELECT COUNT(*) FROM %[1]s WHERE visible_at > ?1 AND sent_timestamp >= ?2),
			(SELECT COUNT(*) FROM %[1]s WHERE visible_at > ?1 AND receipt_handle != '' AND sent_timestamp >= ?2)
	`, s.tableName()), nowMilli, s.retentionCutoff(now)).Scan(&available, &pending, &inFlight)
	if err != nil {
		s.logErrorf("sqlite: failed to count messages: %v", err)
		return store.MessageCounts{}
	}
	return store.MessageCounts{
		Available: int(available.Int64),
		InFlight:  int(inFlight.Int64),
		Delayed:   int(pending.Int64 - inFlight.Int64),
	}
}

// Purge removes all messages from the store.
func (s *SQLiteStore) Purge(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return fmt.Errorf("store is closed")
	}

	tableName := s.tableName()
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s`, tableName))
	if err != nil {
		return fmt.Errorf("failed to purge queue: %w", err)
	}

	s.dedupCache = make(map[string]time.Time)
	return nil
}

// Close releases resources.
func (s *SQLiteStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.closed = true
	// Note: the *sql.DB is shared across queues, so we don't close it here.
	// The caller (factory) is responsible for closing the DB connection.
	return nil
}

// generateReceiptHandle creates a signed, base64-encoded receipt handle.
func (s *SQLiteStore) generateReceiptHandle(messageID string, now time.Time) string {
	handle, err := store.GenerateReceiptHandle(s.queueName, messageID, now, s.serverSecret)
	if err != nil {
		return ""
	}
	return handle
}

// cleanExpiredDedupEntries removes dedup cache entries that have exceeded the 5-minute window.
func (s *SQLiteStore) cleanExpiredDedupEntries() {
	store.CleanExpiredDedupEntries(s.dedupCache, store.Now())
}

// redriveIfNeededLocked checks if any messages should be redrived to a DLQ.
// This is called lazily during ReceiveMessages when a message's receive count
// exceeds maxReceiveCount. In the SQLite store, redrive happens when a message
// that has exceeded maxReceiveCount becomes visible again (visibility expired).
// The caller must hold the mutex.
func (s *SQLiteStore) redriveIfNeededLocked(ctx context.Context) {
	if s.maxReceiveCount <= 0 || s.redriveFunc == nil {
		return
	}

	now := store.Now()
	tableName := s.tableName()

	// Find messages that have become visible again (visibility expired) and
	// whose receive count exceeds maxReceiveCount (partial index of received messages).
	query := fmt.Sprintf(`
		SELECT %s FROM %s
		WHERE receipt_handle != '' AND visible_at <= ? AND receive_count >= ?
	`, messageColumns, tableName)

	rows, err := s.db.QueryContext(ctx, query, now.UnixMilli(), s.maxReceiveCount)
	if err != nil {
		s.logErrorf("sqlite: failed to query messages for redrive: %v", err)
		return
	}

	var toRedrive []*types.Message
	var idsToDelete []string
	for rows.Next() {
		msg, _, _, err := s.scanMessage(rows)
		if err != nil {
			s.logErrorf("sqlite: failed to scan redrive row: %v", err)
			continue
		}
		toRedrive = append(toRedrive, msg)
		idsToDelete = append(idsToDelete, msg.MessageID)
	}
	rows.Close()
	if len(toRedrive) == 0 {
		return
	}

	// Redrive messages and delete from this queue atomically
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.logErrorf("sqlite: failed to begin redrive transaction: %v", err)
		return
	}
	defer tx.Rollback() //nolint:errcheck

	deleteStmt, err := tx.PrepareContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id = ?`, tableName))
	if err != nil {
		s.logErrorf("sqlite: failed to prepare redrive delete statement: %v", err)
		return
	}
	defer deleteStmt.Close()

	// Delete messages first, then call redriveFunc outside the transaction
	// to avoid deadlock if redriveFunc accesses the same DB connection.
	for i, msg := range toRedrive {
		if _, err := deleteStmt.ExecContext(ctx, idsToDelete[i]); err != nil {
			s.logErrorf("sqlite: failed to delete redrived message %s: %v", idsToDelete[i], err)
			return
		}
		store.PrepareForRedrive(msg)
	}

	if err := tx.Commit(); err != nil {
		s.logErrorf("sqlite: failed to commit redrive transaction: %v", err)
		return
	}

	// Call redriveFunc after the transaction is committed to avoid deadlock.
	for _, msg := range toRedrive {
		s.redriveFunc(msg)
	}
}

// SetRedrive implements store.RedriveConfigurer.
func (s *SQLiteStore) SetRedrive(maxReceiveCount int, fn store.RedriveFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maxReceiveCount = maxReceiveCount
	s.redriveFunc = fn
}
