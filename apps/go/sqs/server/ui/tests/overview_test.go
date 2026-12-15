package ui_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/sqs/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/types"
)

func TestOverviewFlagsDeadLetterQueuesWithMessages(t *testing.T) {
	manager := newTestManager()
	ctx := context.Background()
	dlq, err := manager.CreateQueue("orders-dlq", nil)
	require.NoError(t, err)
	attrs := queue.NewDefaultQueueAttributes()
	attrs.RedrivePolicy = `{"deadLetterTargetArn":"` + dlq.ARN("us-east-1", "000000000000") + `","maxReceiveCount":"3"}`
	src, err := manager.CreateQueue("orders", attrs)
	require.NoError(t, err)
	require.NoError(t, src.Store().SendMessage(ctx, &types.Message{MessageID: "a", Body: "x"}, 0))

	ov, err := ui.Overview(manager)(ctx)
	require.NoError(t, err)
	assert.Empty(t, ov.Attention, "an empty DLQ needs no attention; a message in a normal queue neither")
	assert.Equal(t, 2, ov.Stats[0].Value)
	assert.Equal(t, 1, ov.Stats[1].Value)

	require.NoError(t, dlq.Store().SendMessage(ctx, &types.Message{MessageID: "b", Body: "y"}, 0))
	ov, err = ui.Overview(manager)(ctx)
	require.NoError(t, err)
	require.Len(t, ov.Attention, 1)
	assert.Equal(t, "orders-dlq holds 1 message", ov.Attention[0].Title)
	assert.Equal(t, "/queues/orders-dlq", ov.Attention[0].Href)
	assert.Equal(t, "danger", ov.Attention[0].Tone)
	assert.Nil(t, ov.Recent, "OpenSQS keeps no change history")
}
