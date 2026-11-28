package queue_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/store"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/store/memory"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/types"
)

func newTestManager(t *testing.T) *queue.QueueManager {
	t.Helper()
	factory := func(queueName string, visibilityTimeout int, serverSecret []byte, cfg store.StoreConfig) (store.Store, error) {
		return memory.NewMemoryStore(queueName, visibilityTimeout, serverSecret, cfg), nil
	}
	qm := queue.NewQueueManager("localhost:9324", "000000000000", "us-east-1", []byte("test-secret"), factory, logger.New("test", logger.UncontextualLoggerType))
	t.Cleanup(func() {
		_ = qm.Shutdown(context.Background())
	})
	return qm
}

func TestCreateQueue(t *testing.T) {
	qm := newTestManager(t)

	q, err := qm.CreateQueue("test-queue", nil)
	require.NoError(t, err)
	assert.Equal(t, "test-queue", q.Name())
	assert.Equal(t, types.DefaultVisibilityTimeout, q.Attributes().VisibilityTimeout)
}

func TestCreateQueueDuplicate(t *testing.T) {
	qm := newTestManager(t)

	_, err := qm.CreateQueue("test-queue", nil)
	require.NoError(t, err)

	// Creating with same (default) attributes should return the existing queue
	q, err := qm.CreateQueue("test-queue", nil)
	require.NoError(t, err)
	assert.Equal(t, "test-queue", q.Name())
}

func TestCreateQueueDuplicateDifferentAttrs(t *testing.T) {
	qm := newTestManager(t)

	_, err := qm.CreateQueue("test-queue", nil)
	require.NoError(t, err)

	// Creating with different attributes should fail
	attrs := queue.NewDefaultQueueAttributes()
	attrs.VisibilityTimeout = 60
	_, err = qm.CreateQueue("test-queue", attrs)
	assert.Error(t, err)
}

func TestDeleteQueue(t *testing.T) {
	qm := newTestManager(t)

	_, err := qm.CreateQueue("test-queue", nil)
	require.NoError(t, err)

	err = qm.DeleteQueue("test-queue")
	require.NoError(t, err)

	_, err = qm.LookupQueue("test-queue")
	assert.Error(t, err)
}

func TestDeleteQueueNotFound(t *testing.T) {
	qm := newTestManager(t)

	err := qm.DeleteQueue("nonexistent")
	assert.Error(t, err)
}

func TestLookupQueue(t *testing.T) {
	qm := newTestManager(t)

	_, err := qm.CreateQueue("test-queue", nil)
	require.NoError(t, err)

	q, err := qm.LookupQueue("test-queue")
	require.NoError(t, err)
	assert.Equal(t, "test-queue", q.Name())
}

func TestLookupQueueNotFound(t *testing.T) {
	qm := newTestManager(t)

	_, err := qm.LookupQueue("nonexistent")
	assert.Error(t, err)
}

func TestLookupQueueByURL(t *testing.T) {
	qm := newTestManager(t)

	_, err := qm.CreateQueue("test-queue", nil)
	require.NoError(t, err)

	url := qm.QueueURL("test-queue")
	q, err := qm.LookupQueueByURL(url)
	require.NoError(t, err)
	assert.Equal(t, "test-queue", q.Name())
}

func TestListQueues(t *testing.T) {
	qm := newTestManager(t)

	_, _ = qm.CreateQueue("queue-a", nil)
	_, _ = qm.CreateQueue("queue-b", nil)
	_, _ = qm.CreateQueue("other-queue", nil)

	queues := qm.ListQueues("")
	assert.Len(t, queues, 3)
}

func TestListQueuesWithPrefix(t *testing.T) {
	qm := newTestManager(t)

	_, _ = qm.CreateQueue("queue-a", nil)
	_, _ = qm.CreateQueue("queue-b", nil)
	_, _ = qm.CreateQueue("other-queue", nil)

	queues := qm.ListQueues("queue-")
	assert.Len(t, queues, 2)
}

func TestListQueueURLs(t *testing.T) {
	qm := newTestManager(t)

	_, _ = qm.CreateQueue("test-queue", nil)

	urls := qm.ListQueueURLs("")
	assert.Len(t, urls, 1)
	assert.Contains(t, urls[0], "test-queue")
	assert.Contains(t, urls[0], "localhost:9324")
}

func TestQueueURL(t *testing.T) {
	qm := newTestManager(t)

	url := qm.QueueURL("my-queue")
	assert.Equal(t, "http://localhost:9324/000000000000/my-queue", url)
}

func TestQueueURLMethod(t *testing.T) {
	qm := newTestManager(t)

	q, err := qm.CreateQueue("my-queue", nil)
	require.NoError(t, err)

	url := q.URL("localhost:9324", "000000000000")
	assert.Equal(t, "http://localhost:9324/000000000000/my-queue", url)
}

func TestQueueARN(t *testing.T) {
	qm := newTestManager(t)

	q, err := qm.CreateQueue("my-queue", nil)
	require.NoError(t, err)

	arn := q.ARN("us-east-1", "000000000000")
	assert.Equal(t, "arn:aws:sqs:us-east-1:000000000000:my-queue", arn)
}

func TestQueueIsFifo(t *testing.T) {
	qm := newTestManager(t)

	attrs := queue.NewDefaultQueueAttributes()
	attrs.FifoQueue = true
	q, err := qm.CreateQueue("my-queue.fifo", attrs)
	require.NoError(t, err)

	assert.True(t, q.IsFifo())
}

func TestQueueGetAttributeComputed(t *testing.T) {
	qm := newTestManager(t)

	q, err := qm.CreateQueue("test-queue", nil)
	require.NoError(t, err)

	v, ok := q.GetAttribute(types.AttributeApproximateNumberOfMessages)
	assert.True(t, ok)
	assert.Equal(t, "0", v)

	v, ok = q.GetAttribute(types.AttributeApproximateNumberOfMessagesNotVisible)
	assert.True(t, ok)
	assert.Equal(t, "0", v)

	v, ok = q.GetAttribute(types.AttributeApproximateNumberOfMessagesDelayed)
	assert.True(t, ok)
	assert.Equal(t, "0", v)
}

func TestQueueGetAttributeRegular(t *testing.T) {
	qm := newTestManager(t)

	q, err := qm.CreateQueue("test-queue", nil)
	require.NoError(t, err)

	v, ok := q.GetAttribute(types.AttributeVisibilityTimeout)
	assert.True(t, ok)
	assert.Equal(t, "30", v)
}

func TestPurgeQueue(t *testing.T) {
	qm := newTestManager(t)

	q, err := qm.CreateQueue("test-queue", nil)
	require.NoError(t, err)
	require.NotNil(t, q)

	// Send some messages before purging
	for i := 0; i < 5; i++ {
		err := q.Store().SendMessage(context.Background(), &types.Message{
			MessageID: "msg-" + strconv.Itoa(i),
			Body:      "body",
			IsVisible: true,
		}, 0)
		require.NoError(t, err)
	}
	assert.Equal(t, 5, q.Store().ApproximateNumberOfMessages())

	// Purge should remove all messages
	err = qm.PurgeQueue(context.Background(), "test-queue")
	require.NoError(t, err)
	assert.Equal(t, 0, q.Store().ApproximateNumberOfMessages())
}

func TestPurgeQueueNotFound(t *testing.T) {
	qm := newTestManager(t)

	err := qm.PurgeQueue(context.Background(), "nonexistent")
	assert.Error(t, err)
}
