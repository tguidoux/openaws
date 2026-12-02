package handlers

import (
	"context"
	"fmt"

	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/types"
)

// handleTagQueue handles the TagQueue action.
func (h *Handler) handleTagQueue(ctx context.Context, req Request) (*Response, error) {
	q, err := h.resolveQueue(req.GetQueueURL())
	if err != nil {
		return nil, err
	}

	tags := req.GetTags()
	if err := validateTags(q.Tags(), tags); err != nil {
		return nil, err
	}

	// Atomically merge new tags into existing tags to avoid get-modify-set race.
	q.UpdateTags(func(existing map[string]string) map[string]string {
		for key, value := range tags {
			existing[key] = value
		}
		return existing
	})

	return &Response{
		Action:    types.ActionTagQueue,
		RequestID: newRequestID(),
	}, nil
}

// handleUntagQueue handles the UntagQueue action.
func (h *Handler) handleUntagQueue(ctx context.Context, req Request) (*Response, error) {
	q, err := h.resolveQueue(req.GetQueueURL())
	if err != nil {
		return nil, err
	}

	tagKeys := req.GetTagKeys()

	// Atomically remove tags to avoid get-modify-set race.
	q.UpdateTags(func(existing map[string]string) map[string]string {
		for _, key := range tagKeys {
			delete(existing, key)
		}
		return existing
	})

	return &Response{
		Action:    types.ActionUntagQueue,
		RequestID: newRequestID(),
	}, nil
}

// handleListQueueTags handles the ListQueueTags action.
func (h *Handler) handleListQueueTags(ctx context.Context, req Request) (*Response, error) {
	q, err := h.resolveQueue(req.GetQueueURL())
	if err != nil {
		return nil, err
	}

	return &Response{
		Action:    types.ActionListQueueTags,
		Tags:      q.Tags(),
		RequestID: newRequestID(),
	}, nil
}

// validateTags checks the AWS tag limits for adding tags to a queue that already has current.
func validateTags(current, tags map[string]string) error {
	if len(current)+len(tags) > types.MaxQueueTags {
		return queue.NewInvalidParameterValue(fmt.Sprintf("Maximum number of tags per queue is %d.", types.MaxQueueTags))
	}
	for key, value := range tags {
		if len(key) > types.MaxTagKeyLength {
			return queue.NewInvalidParameterValue(fmt.Sprintf("Tag key too long (max %d): %s.", types.MaxTagKeyLength, key))
		}
		if len(value) > types.MaxTagValueLength {
			return queue.NewInvalidParameterValue(fmt.Sprintf("Tag value too long (max %d): %s.", types.MaxTagValueLength, value))
		}
	}
	return nil
}
