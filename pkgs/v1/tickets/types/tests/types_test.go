package tests

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

func TestARNRoundTrip(t *testing.T) {
	acct := types.Account{Region: "eu-west-1", AccountID: "111122223333"}
	arn := acct.ARN(types.ResourceIssue, "iss-1")
	assert.Equal(t, "arn:aws:tickets:eu-west-1:111122223333:issue/iss-1", arn)
	rt, id, err := acct.ParseARN(arn)
	require.NoError(t, err)
	assert.Equal(t, types.ResourceIssue, rt)
	assert.Equal(t, "iss-1", id)

	_, _, err = acct.ParseARN("arn:aws:sqs:eu-west-1:111122223333:queue/x")
	assert.True(t, types.IsCode(err, types.ErrValidation))
	_, _, err = acct.ParseARN("arn:aws:tickets:us-east-1:111122223333:issue/iss-1")
	assert.True(t, types.IsCode(err, types.ErrResourceNotFound))
}

func TestTimestampEncoding(t *testing.T) {
	ts := types.NewTimestamp(time.UnixMilli(1700000000123))
	data, err := json.Marshal(ts)
	require.NoError(t, err)
	assert.Equal(t, "1700000000.123", string(data))
	var back types.Timestamp
	require.NoError(t, json.Unmarshal(data, &back))
	assert.True(t, back.Equal(ts.Time))
	require.NoError(t, json.Unmarshal([]byte(`"2026-01-02T03:04:05Z"`), &back))
	assert.Equal(t, 2026, back.Year())
	assert.Nil(t, types.NewTimestamp(time.Time{}))
}

func TestPaginate(t *testing.T) {
	items := []int{1, 2, 3, 4, 5}
	page, next, err := types.Paginate(items, "", 2)
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2}, page)
	page, next, err = types.Paginate(items, next, 2)
	require.NoError(t, err)
	assert.Equal(t, []int{3, 4}, page)
	page, next, err = types.Paginate(items, next, 2)
	require.NoError(t, err)
	assert.Equal(t, []int{5}, page)
	assert.Empty(t, next)
	_, _, err = types.Paginate(items, "", 1000)
	assert.True(t, types.IsCode(err, types.ErrValidation))
}
