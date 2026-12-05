// Package memory provides an in-memory Store implementation for OpenSQS queues,
// using time.AfterFunc for visibility timeout management.
package memory

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/store"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/types"
)

// MemoryStore is an in-memory implementation of the Store interface.
type MemoryStore struct {
	mu                        sync.Mutex
	messages                  []*memoryMessage
	byID                      map[string]*memoryMessage
	byHandle                  map[string]*memoryMessage
	removed                   int // removed entries still in messages, compacted lazily
	lastMaintenance           time.Time
	queueName                 string
	visibilityTimeout         int
	notifier                  store.Notifier
	serverSecret              []byte
	closed                    bool
	isFifo                    bool
	contentBasedDeduplication bool
	dedupCache                map[string]time.Time
	messageGroups             map[string][]*memoryMessage
	inFlightGroups            map[string]bool
	sequenceCounter           int64
	maxReceiveCount           int
	redriveFunc               store.RedriveFunc
	messageRetentionPeriod    int
}

type memoryMessage struct {
	msg             *types.Message
	visibleAt       time.Time
	receiptHandle   string
	receiveCount    int
	firstReceived   time.Time
	visibilityTimer *time.Timer
	removed         bool
}

// NewMemoryStore creates a new in-memory message store.
func NewMemoryStore(queueName string, visibilityTimeout int, serverSecret []byte, cfg store.StoreConfig) *MemoryStore {
	return &MemoryStore{
		messages:                  []*memoryMessage{},
		byID:                      make(map[string]*memoryMessage),
		byHandle:                  make(map[string]*memoryMessage),
		queueName:                 queueName,
		visibilityTimeout:         visibilityTimeout,
		serverSecret:              serverSecret,
		isFifo:                    cfg.IsFifo,
		contentBasedDeduplication: cfg.ContentBasedDeduplication,
		dedupCache:                make(map[string]time.Time),
		messageGroups:             make(map[string][]*memoryMessage),
		inFlightGroups:            make(map[string]bool),
		maxReceiveCount:           cfg.MaxReceiveCount,
		redriveFunc:               cfg.RedriveFunc,
		messageRetentionPeriod:    cfg.MessageRetentionPeriod,
	}
}

// retentionCutoff returns the send time before which messages are expired.
func (s *MemoryStore) retentionCutoff(now time.Time) time.Time {
	retention := s.messageRetentionPeriod
	if retention <= 0 {
		retention = types.DefaultMessageRetentionPeriod
	}
	return now.Add(-time.Duration(retention) * time.Second)
}

// deleteExpiredMessagesLocked removes messages older than the retention
// period, at most once per store.MaintenanceInterval (expired messages are
// skipped by receives, peeks and counts in between), and compacts removed
// entries. Must be called with s.mu held. Called lazily during ReceiveMessages.
func (s *MemoryStore) deleteExpiredMessagesLocked(now time.Time) {
	if now.Sub(s.lastMaintenance) < store.MaintenanceInterval {
		return
	}
	s.lastMaintenance = now
	cutoff := s.retentionCutoff(now)
	for _, mm := range s.messages {
		if !mm.removed && mm.msg.SentTimestamp.Before(cutoff) {
			s.removeMessage(mm)
		}
	}
	s.compactLocked()
}

// compactLocked drops removed entries from the messages slice.
func (s *MemoryStore) compactLocked() {
	if s.removed == 0 {
		return
	}
	kept := make([]*memoryMessage, 0, len(s.messages)-s.removed)
	for _, mm := range s.messages {
		if !mm.removed {
			kept = append(kept, mm)
		}
	}
	s.messages = kept
	s.removed = 0
}

// live reports whether mm is still stored and within its retention period.
func (s *MemoryStore) live(mm *memoryMessage, cutoff time.Time) bool {
	return !mm.removed && !mm.msg.SentTimestamp.Before(cutoff)
}

// SendMessage adds a message to the queue with an optional delay.
func (s *MemoryStore) SendMessage(ctx context.Context, msg *types.Message, delaySeconds int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return fmt.Errorf("store is closed")
	}

	// FIFO queue: deduplication and sequence number assignment
	if s.isFifo {
		// Clean expired dedup entries
		s.cleanExpiredDedupEntries()

		// Determine deduplication ID
		dedupID := msg.MessageDeduplicationID
		if dedupID == "" && s.contentBasedDeduplication {
			dedupID = store.ComputeContentBasedDedupID(msg.Body)
		}

		// Check dedup cache — if seen within 5 minutes, return the existing message ID
		if dedupID != "" {
			if _, exists := s.dedupCache[dedupID]; exists {
				// Duplicate message within dedup window — silently accept but don't enqueue
				// AWS returns the same MessageId and SequenceNumber
				return nil
			}
			// Add to dedup cache with 5-minute expiry
			s.dedupCache[dedupID] = store.Now().Add(5 * time.Minute)
		}

		// Assign sequence number
		s.sequenceCounter++
		msg.SequenceNumber = fmt.Sprintf("%d", s.sequenceCounter)
	}

	visibleAt := store.Now()
	if delaySeconds > 0 {
		visibleAt = visibleAt.Add(time.Duration(delaySeconds) * time.Second)
	}

	msg.SentTimestamp = store.Now()
	msg.IsVisible = delaySeconds == 0

	mm := &memoryMessage{
		// Own a copy: the caller keeps reading msg after SendMessage returns.
		msg:          copyMessage(msg),
		visibleAt:    visibleAt,
		receiveCount: 0,
	}

	s.messages = append(s.messages, mm)
	s.byID[msg.MessageID] = mm

	// Track message group for FIFO
	if s.isFifo && msg.MessageGroupID != "" {
		s.messageGroups[msg.MessageGroupID] = append(s.messageGroups[msg.MessageGroupID], mm)
	}

	// Delayed sends too: waiters re-compute when the next message becomes visible.
	s.notifyWaiters()

	return nil
}

// ReceiveMessages retrieves up to maxMessages visible messages.
func (s *MemoryStore) ReceiveMessages(ctx context.Context, maxMessages int, visibilityTimeout int, waitTimeSeconds int) ([]*types.Message, error) {
	if visibilityTimeout <= 0 {
		visibilityTimeout = s.visibilityTimeout
	}

	deadline := time.Time{}
	if waitTimeSeconds > 0 {
		deadline = store.Now().Add(time.Duration(waitTimeSeconds) * time.Second)
	}

	for {
		s.mu.Lock()

		if s.closed {
			s.mu.Unlock()
			return nil, fmt.Errorf("store is closed")
		}

		now := store.Now()

		// Lazily delete messages that have exceeded their retention period
		s.deleteExpiredMessagesLocked(now)

		var result []*types.Message
		cutoff := s.retentionCutoff(now)
		// Earliest time a delayed or in-flight message becomes visible.
		var nextVisible time.Time

		for _, mm := range s.messages {
			if !s.live(mm, cutoff) {
				continue
			}
			if mm.visibleAt.After(now) {
				if nextVisible.IsZero() || mm.visibleAt.Before(nextVisible) {
					nextVisible = mm.visibleAt
				}
				continue
			}

			// FIFO: only one message per message group can be in-flight at a time
			if s.isFifo && mm.msg.MessageGroupID != "" {
				if s.inFlightGroups[mm.msg.MessageGroupID] {
					continue
				}
			}

			result = append(result, s.receiveMessage(mm, visibilityTimeout, now))
			if len(result) >= maxMessages {
				break
			}
		}

		if len(result) > 0 {
			s.mu.Unlock()
			return result, nil
		}

		// No messages available
		if waitTimeSeconds <= 0 {
			s.mu.Unlock()
			return []*types.Message{}, nil
		}

		// Wait for new messages or timeout. Subscribe while still holding
		// the lock so a send right after the unlock is not missed.
		wake := s.notifier.Wait()
		s.mu.Unlock()

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return []*types.Message{}, nil
		}
		// Delayed messages become visible without a notify: wake up for them.
		if !nextVisible.IsZero() {
			if untilVisible := nextVisible.Sub(now); untilVisible < remaining {
				remaining = max(untilVisible, 10*time.Millisecond)
			}
		}

		timer := time.NewTimer(remaining)
		select {
		case <-wake:
			timer.Stop()
			continue
		case <-timer.C:
			continue
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		}
	}
}

func (s *MemoryStore) receiveMessage(mm *memoryMessage, visibilityTimeout int, now time.Time) *types.Message {
	mm.receiveCount++
	if mm.firstReceived.IsZero() {
		mm.firstReceived = now
	}

	mm.visibleAt = now.Add(time.Duration(visibilityTimeout) * time.Second)
	if mm.receiptHandle != "" {
		delete(s.byHandle, mm.receiptHandle)
	}
	mm.receiptHandle = s.generateReceiptHandle(mm.msg.MessageID, now)
	s.byHandle[mm.receiptHandle] = mm

	// Mark message group as in-flight for FIFO queues
	if s.isFifo && mm.msg.MessageGroupID != "" {
		s.inFlightGroups[mm.msg.MessageGroupID] = true
	}

	// Cancel any existing visibility timer
	if mm.visibilityTimer != nil {
		mm.visibilityTimer.Stop()
	}

	// Set up a timer to make the message visible again (or redrive if DLQ threshold reached)
	currentReceiptHandle := mm.receiptHandle
	mm.visibilityTimer = time.AfterFunc(time.Duration(visibilityTimeout)*time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()

		// Skip if store was closed after timer fired
		if s.closed {
			return
		}

		// Skip if the receipt handle has changed (message was received again or deleted)
		if mm.receiptHandle != currentReceiptHandle {
			return
		}

		// Check if message should be redrived to a dead-letter queue
		if s.maxReceiveCount > 0 && mm.receiveCount >= s.maxReceiveCount && s.redriveFunc != nil {
			// Redrive the message — remove from store and send to DLQ
			s.removeMessage(mm)
			store.PrepareForRedrive(mm.msg)
			s.redriveFunc(mm.msg)
			s.notifyWaiters()
			return
		}

		// Normal visibility timeout expiry — make message visible again
		mm.msg.IsVisible = true
		delete(s.byHandle, mm.receiptHandle)
		mm.receiptHandle = ""
		mm.visibilityTimer = nil
		// Clear in-flight group for FIFO queues
		if s.isFifo && mm.msg.MessageGroupID != "" {
			delete(s.inFlightGroups, mm.msg.MessageGroupID)
		}
		s.notifyWaiters()
	})

	mm.msg.IsVisible = false
	mm.msg.ReceiptHandle = mm.receiptHandle
	mm.msg.ApproximateReceiveCount = mm.receiveCount
	mm.msg.ReceivedTimestamp = now
	mm.msg.ApproximateFirstReceiveTimestamp = mm.firstReceived

	// Return a copy to prevent callers from mutating internal state
	return copyMessage(mm.msg)
}

// PeekMessages returns copies of up to maxMessages visible messages without
// changing their state.
func (s *MemoryStore) PeekMessages(_ context.Context, maxMessages int) ([]*types.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("store is closed")
	}
	now := store.Now()
	cutoff := s.retentionCutoff(now)
	result := []*types.Message{}
	for _, mm := range s.messages {
		if mm.visibleAt.After(now) || !s.live(mm, cutoff) {
			continue
		}
		m := copyMessage(mm.msg)
		m.ReceiptHandle = ""
		m.IsVisible = true
		m.ApproximateReceiveCount = mm.receiveCount
		m.ApproximateFirstReceiveTimestamp = mm.firstReceived
		result = append(result, m)
		if len(result) >= maxMessages {
			break
		}
	}
	return result, nil
}

// DeleteMessageByID removes a message by its message ID.
func (s *MemoryStore) DeleteMessageByID(_ context.Context, messageID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("store is closed")
	}
	if mm, ok := s.byID[messageID]; ok {
		s.removeMessage(mm)
		s.notifyWaiters()
		return nil
	}
	return fmt.Errorf("message %s not found", messageID)
}

// DeleteMessage removes a message by receipt handle.
func (s *MemoryStore) DeleteMessage(ctx context.Context, receiptHandle string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if mm, ok := s.byHandle[receiptHandle]; ok && receiptHandle != "" {
		s.removeMessage(mm)
		s.notifyWaiters()
		return nil
	}

	return types.NewReceiptHandleIsInvalid(fmt.Sprintf("Receipt handle %s is invalid.", receiptHandle))
}

// ChangeMessageVisibility updates the visibility timeout of a message.
func (s *MemoryStore) ChangeMessageVisibility(ctx context.Context, receiptHandle string, visibilityTimeout int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if mm, ok := s.byHandle[receiptHandle]; ok && receiptHandle != "" {
		if mm.visibilityTimer != nil {
			mm.visibilityTimer.Stop()
		}

		if visibilityTimeout == 0 {
			// Immediately make visible
			mm.visibleAt = store.Now()
			delete(s.byHandle, mm.receiptHandle)
			mm.receiptHandle = ""
			mm.msg.IsVisible = true
			mm.visibilityTimer = nil
			// Clear in-flight group for FIFO queues
			if s.isFifo && mm.msg.MessageGroupID != "" {
				delete(s.inFlightGroups, mm.msg.MessageGroupID)
			}
			s.notifyWaiters()
		} else {
			mm.visibleAt = store.Now().Add(time.Duration(visibilityTimeout) * time.Second)
			currentReceiptHandle := mm.receiptHandle
			mm.visibilityTimer = time.AfterFunc(time.Duration(visibilityTimeout)*time.Second, func() {
				s.mu.Lock()
				defer s.mu.Unlock()

				// Skip if the receipt handle has changed (message was received again or deleted)
				if mm.receiptHandle != currentReceiptHandle {
					return
				}

				// Check if message should be redrived to a dead-letter queue
				if s.maxReceiveCount > 0 && mm.receiveCount >= s.maxReceiveCount && s.redriveFunc != nil {
					s.removeMessage(mm)
					store.PrepareForRedrive(mm.msg)
					s.redriveFunc(mm.msg)
				} else {
					mm.msg.IsVisible = true
				}

				delete(s.byHandle, mm.receiptHandle)
				mm.receiptHandle = ""
				mm.visibilityTimer = nil
				// Clear in-flight group for FIFO queues
				if s.isFifo && mm.msg.MessageGroupID != "" {
					delete(s.inFlightGroups, mm.msg.MessageGroupID)
				}
				s.notifyWaiters()
			})
		}
		return nil
	}

	return types.NewReceiptHandleIsInvalid(fmt.Sprintf("Receipt handle %s is invalid.", receiptHandle))
}

// ApproximateNumberOfMessages returns the count of visible messages.
func (s *MemoryStore) ApproximateNumberOfMessages() int {
	return s.MessageCounts().Available
}

// ApproximateNumberOfMessagesNotVisible returns the count of in-flight messages.
func (s *MemoryStore) ApproximateNumberOfMessagesNotVisible() int {
	return s.MessageCounts().InFlight
}

// ApproximateNumberOfMessagesDelayed returns the count of delayed messages.
func (s *MemoryStore) ApproximateNumberOfMessagesDelayed() int {
	return s.MessageCounts().Delayed
}

// MessageCounts returns the three counts in a single pass.
func (s *MemoryStore) MessageCounts() store.MessageCounts {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := store.Now()
	cutoff := s.retentionCutoff(now)
	var c store.MessageCounts
	for _, mm := range s.messages {
		switch {
		case !s.live(mm, cutoff):
		case !mm.visibleAt.After(now):
			c.Available++
		case mm.receiptHandle != "":
			c.InFlight++
		default:
			c.Delayed++
		}
	}
	return c
}

// Purge removes all messages from the store.
func (s *MemoryStore) Purge(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, mm := range s.messages {
		if mm.visibilityTimer != nil {
			mm.visibilityTimer.Stop()
		}
	}

	s.messages = []*memoryMessage{}
	s.byID = make(map[string]*memoryMessage)
	s.byHandle = make(map[string]*memoryMessage)
	s.removed = 0
	s.dedupCache = make(map[string]time.Time)
	s.messageGroups = make(map[string][]*memoryMessage)
	s.inFlightGroups = make(map[string]bool)
	s.sequenceCounter = 0
	s.notifyWaiters()
	return nil
}

// Close releases resources.
func (s *MemoryStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.closed = true
	for _, mm := range s.messages {
		if mm.visibilityTimer != nil {
			mm.visibilityTimer.Stop()
		}
	}

	return nil
}

func (s *MemoryStore) notifyWaiters() {
	s.notifier.Notify()
}

// generateReceiptHandle creates a signed, base64-encoded receipt handle.
func (s *MemoryStore) generateReceiptHandle(messageID string, now time.Time) string {
	handle, err := store.GenerateReceiptHandle(s.queueName, messageID, now, s.serverSecret)
	if err != nil {
		// This should never happen under normal operation.
		// If it does, the receipt handle will be empty and the message
		// becomes undeletable until it expires.
		return ""
	}
	return handle
}

// cleanExpiredDedupEntries removes dedup cache entries that have exceeded the 5-minute window.
func (s *MemoryStore) cleanExpiredDedupEntries() {
	store.CleanExpiredDedupEntries(s.dedupCache, store.Now())
}

// copyMessage creates a deep copy of a Message to prevent callers from
// mutating the store's internal state. Maps and slices are copied
// so that modifications to the returned message do not affect the
// store's internal copy.
func copyMessage(src *types.Message) *types.Message {
	if src == nil {
		return nil
	}
	dst := *src
	// Deep copy Attributes map
	if src.Attributes != nil {
		dst.Attributes = make(map[string]string, len(src.Attributes))
		for k, v := range src.Attributes {
			dst.Attributes[k] = v
		}
	}
	// Deep copy MessageAttributes map
	if src.MessageAttributes != nil {
		dst.MessageAttributes = make(map[string]types.MessageAttribute, len(src.MessageAttributes))
		for k, v := range src.MessageAttributes {
			// Copy binary value slice
			if v.BinaryValue != nil {
				copied := make([]byte, len(v.BinaryValue))
				copy(copied, v.BinaryValue)
				v.BinaryValue = copied
			}
			dst.MessageAttributes[k] = v
		}
	}
	// Deep copy SystemAttributes map
	if src.SystemAttributes != nil {
		dst.SystemAttributes = make(map[string]types.MessageSystemAttribute, len(src.SystemAttributes))
		for k, v := range src.SystemAttributes {
			if v.BinaryValue != nil {
				copied := make([]byte, len(v.BinaryValue))
				copy(copied, v.BinaryValue)
				v.BinaryValue = copied
			}
			dst.SystemAttributes[k] = v
		}
	}
	return &dst
}

// removeFromMessageGroup removes a message from its group tracking slice.
func (s *MemoryStore) removeFromMessageGroup(mm *memoryMessage) {
	groupID := mm.msg.MessageGroupID
	group := s.messageGroups[groupID]
	for i, gmm := range group {
		if gmm == mm {
			s.messageGroups[groupID] = append(group[:i], group[i+1:]...)
			break
		}
	}
	if len(s.messageGroups[groupID]) == 0 {
		delete(s.messageGroups, groupID)
	}
}

// removeMessage removes a message from the store's internal slice and group tracking.
// The caller must hold the mutex.
func (s *MemoryStore) removeMessage(mm *memoryMessage) {
	if mm.visibilityTimer != nil {
		mm.visibilityTimer.Stop()
	}
	// Clear in-flight group for FIFO queues
	if s.isFifo && mm.msg.MessageGroupID != "" {
		delete(s.inFlightGroups, mm.msg.MessageGroupID)
		s.removeFromMessageGroup(mm)
	}
	if mm.removed {
		return
	}
	mm.removed = true
	s.removed++
	if s.byID[mm.msg.MessageID] == mm {
		delete(s.byID, mm.msg.MessageID)
	}
	if mm.receiptHandle != "" {
		delete(s.byHandle, mm.receiptHandle)
	}
	// Compact once removed entries outnumber live ones: amortized O(1).
	if s.removed > 64 && s.removed*2 > len(s.messages) {
		s.compactLocked()
	}
}

// SetRedrive implements store.RedriveConfigurer.
func (s *MemoryStore) SetRedrive(maxReceiveCount int, fn store.RedriveFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maxReceiveCount = maxReceiveCount
	s.redriveFunc = fn
}
