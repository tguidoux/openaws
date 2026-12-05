package store_test

import (
	"context"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	kvsqlite "github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/store"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/store/badger"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/store/memory"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/store/sqlite"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/types"
)

var secret = []byte("test-secret")

// backends returns a constructor per store implementation.
func backends() map[string]func(t *testing.T, cfg store.StoreConfig) store.Store {
	return map[string]func(t *testing.T, cfg store.StoreConfig) store.Store{
		"memory": func(t *testing.T, cfg store.StoreConfig) store.Store {
			s := memory.NewMemoryStore("q", 30, secret, cfg)
			t.Cleanup(func() { s.Close() })
			return s
		},
		"sqlite": func(t *testing.T, cfg store.StoreConfig) store.Store {
			db, err := kvsqlite.OpenDB(filepath.Join(t.TempDir(), "sqs.db"))
			require.NoError(t, err)
			s, err := sqlite.NewSQLiteStore(db, "q", 30, secret, cfg)
			require.NoError(t, err)
			t.Cleanup(func() { s.Close(); db.Close() })
			return s
		},
		"badger": func(t *testing.T, cfg store.StoreConfig) store.Store {
			db, err := badger.Open(t.TempDir())
			require.NoError(t, err)
			s, err := badger.NewBadgerStore(db, "q", 30, secret, cfg)
			require.NoError(t, err)
			t.Cleanup(func() { s.Close(); db.Close() })
			return s
		},
	}
}

func send(t *testing.T, s store.Store, id string, delay int) {
	t.Helper()
	require.NoError(t, s.SendMessage(context.Background(), &types.Message{MessageID: id, Body: "body-" + id}, delay))
}

func TestMessageCounts(t *testing.T) {
	for name, newStore := range backends() {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, store.StoreConfig{})
			for i := range 5 {
				send(t, s, "visible-"+strconv.Itoa(i), 0)
			}
			send(t, s, "delayed-1", 60)
			send(t, s, "delayed-2", 60)

			msgs, err := s.ReceiveMessages(context.Background(), 2, 60, 0)
			require.NoError(t, err)
			require.Len(t, msgs, 2)

			assert.Equal(t, store.MessageCounts{Available: 3, InFlight: 2, Delayed: 2}, s.MessageCounts())
			assert.Equal(t, 3, s.ApproximateNumberOfMessages())
			assert.Equal(t, 2, s.ApproximateNumberOfMessagesNotVisible())
			assert.Equal(t, 2, s.ApproximateNumberOfMessagesDelayed())

			require.NoError(t, s.DeleteMessage(context.Background(), msgs[0].ReceiptHandle))
			require.NoError(t, s.ChangeMessageVisibility(context.Background(), msgs[1].ReceiptHandle, 0))
			assert.Equal(t, store.MessageCounts{Available: 4, Delayed: 2}, s.MessageCounts())
		})
	}
}

// Messages past their retention period must disappear from counts, receives
// and peeks right away, even though stores only delete them periodically.
func TestExpiredMessagesAreHiddenBeforeDeletion(t *testing.T) {
	for name, newStore := range backends() {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, store.StoreConfig{MessageRetentionPeriod: 60})
			start := time.Now().UTC()
			store.SetNowFunc(func() time.Time { return start })
			t.Cleanup(func() { store.SetNowFunc(func() time.Time { return time.Now().UTC() }) })

			send(t, s, "old", 0)
			// This receive runs the throttled maintenance, so the next one skips it.
			_, err := s.ReceiveMessages(context.Background(), 1, 1, 0)
			require.NoError(t, err)

			store.SetNowFunc(func() time.Time { return start.Add(50 * time.Second) })
			send(t, s, "new", 0)

			store.SetNowFunc(func() time.Time { return start.Add(70 * time.Second) })
			assert.Equal(t, store.MessageCounts{Available: 1}, s.MessageCounts())

			peeked, err := s.PeekMessages(context.Background(), 10)
			require.NoError(t, err)
			require.Len(t, peeked, 1)
			assert.Equal(t, "new", peeked[0].MessageID)

			msgs, err := s.ReceiveMessages(context.Background(), 10, 30, 0)
			require.NoError(t, err)
			require.Len(t, msgs, 1)
			assert.Equal(t, "new", msgs[0].MessageID)
		})
	}
}

// A send must wake every long-polling receiver, not only one of them.
func TestLongPollWakesAllReceivers(t *testing.T) {
	for name, newStore := range backends() {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, store.StoreConfig{})
			const receivers = 3
			var wg sync.WaitGroup
			got := make(chan int, receivers)
			for range receivers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					msgs, err := s.ReceiveMessages(context.Background(), 1, 30, 5)
					if err == nil {
						got <- len(msgs)
					}
				}()
			}
			time.Sleep(100 * time.Millisecond) // let the receivers start waiting

			started := time.Now()
			for i := range receivers {
				send(t, s, "m"+strconv.Itoa(i), 0)
			}
			wg.Wait()
			close(got)

			total := 0
			for n := range got {
				total += n
			}
			assert.Equal(t, receivers, total)
			assert.Less(t, time.Since(started), 2*time.Second)
		})
	}
}

func TestStaleReceiptHandleIsRejected(t *testing.T) {
	for name, newStore := range backends() {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, store.StoreConfig{})
			send(t, s, "a", 0)
			msgs, err := s.ReceiveMessages(context.Background(), 1, 30, 0)
			require.NoError(t, err)
			require.Len(t, msgs, 1)

			// Correctly signed for the right message, but not the current receive.
			stale, err := store.GenerateReceiptHandle("q", "a", time.Now(), secret)
			require.NoError(t, err)
			assert.Error(t, s.DeleteMessage(context.Background(), stale))
			assert.Error(t, s.ChangeMessageVisibility(context.Background(), stale, 0))
			assert.Error(t, s.DeleteMessage(context.Background(), "not-a-handle"))

			require.NoError(t, s.DeleteMessage(context.Background(), msgs[0].ReceiptHandle))
			assert.Equal(t, store.MessageCounts{}, s.MessageCounts())
		})
	}
}

func TestMessageIDFromReceiptHandle(t *testing.T) {
	handle, err := store.GenerateReceiptHandle("q", "msg-1", time.Now(), secret)
	require.NoError(t, err)

	id, ok := store.MessageIDFromReceiptHandle(handle, "q", secret)
	assert.True(t, ok)
	assert.Equal(t, "msg-1", id)

	_, ok = store.MessageIDFromReceiptHandle(handle, "other-queue", secret)
	assert.False(t, ok, "handle of another queue")
	_, ok = store.MessageIDFromReceiptHandle(handle, "q", []byte("other-secret"))
	assert.False(t, ok, "bad signature")
	_, ok = store.MessageIDFromReceiptHandle("%%%", "q", secret)
	assert.False(t, ok, "not base64")
}

// A long poll must return a delayed message as soon as its delay elapses.
func TestLongPollReturnsDelayedMessageWhenVisible(t *testing.T) {
	for name, newStore := range backends() {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, store.StoreConfig{})
			got := make(chan []*types.Message, 1)
			go func() {
				msgs, _ := s.ReceiveMessages(context.Background(), 1, 30, 5)
				got <- msgs
			}()
			time.Sleep(100 * time.Millisecond)

			started := time.Now()
			send(t, s, "delayed", 1)
			msgs := <-got
			require.Len(t, msgs, 1)
			assert.Less(t, time.Since(started), 2500*time.Millisecond)
		})
	}
}

// Deleting the in-flight message of a FIFO group must release the next one
// to a waiting long poll right away.
func TestFIFOLongPollWakesOnDelete(t *testing.T) {
	for name, newStore := range backends() {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, store.StoreConfig{IsFifo: true})
			for _, id := range []string{"m1", "m2"} {
				require.NoError(t, s.SendMessage(context.Background(),
					&types.Message{MessageID: id, Body: id, MessageGroupID: "g", MessageDeduplicationID: id}, 0))
			}
			first, err := s.ReceiveMessages(context.Background(), 1, 30, 0)
			require.NoError(t, err)
			require.Len(t, first, 1)

			got := make(chan []*types.Message, 1)
			go func() {
				msgs, _ := s.ReceiveMessages(context.Background(), 1, 30, 5)
				got <- msgs
			}()
			time.Sleep(100 * time.Millisecond)

			started := time.Now()
			require.NoError(t, s.DeleteMessage(context.Background(), first[0].ReceiptHandle))
			msgs := <-got
			require.Len(t, msgs, 1)
			assert.Equal(t, "m2", msgs[0].MessageID)
			assert.Less(t, time.Since(started), 2*time.Second)
		})
	}
}
