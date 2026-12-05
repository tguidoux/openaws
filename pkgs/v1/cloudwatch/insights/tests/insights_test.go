package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/insights"
)

func TestParseFullQuery(t *testing.T) {
	q, err := insights.Parse(`SELECT SUM(RequestCount) FROM SCHEMA("AWS/ApplicationELB", LoadBalancer, AvailabilityZone)
		WHERE LoadBalancer = 'app/lb-1' AND AWS.AccountId = CURRENT_ACCOUNT_ID() GROUP BY AvailabilityZone ORDER BY MAX() DESC LIMIT 5`)
	require.NoError(t, err)
	assert.Equal(t, &insights.Query{
		Function: "SUM", MetricName: "RequestCount", Namespace: "AWS/ApplicationELB", Schema: true,
		SchemaKeys: []string{"LoadBalancer", "AvailabilityZone"},
		Where: []insights.Condition{
			{Key: "LoadBalancer", Op: "=", Value: "app/lb-1"},
			{Key: "AWS.AccountId", Op: "=", CurrentAccount: true},
		},
		GroupBy: []string{"AvailabilityZone"}, OrderBy: "MAX", OrderDesc: true, Limit: 5,
	}, q)
}

func TestParseQuotingAndKeywords(t *testing.T) {
	q, err := insights.Parse(`select avg("LIMIT") from "My.Namespace" where "a b" != 'it\'s'`)
	require.NoError(t, err)
	assert.Equal(t, "LIMIT", q.MetricName)
	assert.Equal(t, "My.Namespace", q.Namespace)
	assert.Equal(t, insights.Condition{Key: "a b", Op: "!=", Value: "it's"}, q.Where[0])
	assert.False(t, q.Schema)
}

func TestParseErrors(t *testing.T) {
	for _, src := range []string{
		`SELECT AVG(CPU)`,
		`SELECT MEDIAN(CPU) FROM App`,
		`SELECT AVG(CPU) FROM App WHERE host = web`,
		`SELECT AVG(CPU) FROM App LIMIT 501`,
		`SELECT AVG(CPU) FROM App ORDER BY MAX DESC`,
		`SELECT AVG(CPU) FROM App extra`,
		`SELECT AVG(CPU) FROM App WHERE host = 'x`,
	} {
		_, err := insights.Parse(src)
		assert.Error(t, err, src)
	}
}

func TestIsQueryAndMatch(t *testing.T) {
	assert.True(t, insights.IsQuery("  select AVG(x) FROM y"))
	assert.False(t, insights.IsQuery("SELECTED + 1"))
	assert.False(t, insights.IsQuery("m1 * 2"))
	like := insights.Condition{Op: "LIKE", Value: "web-%"}
	assert.True(t, like.Match("web-1", true))
	assert.False(t, like.Match("db-1", true))
	ne := insights.Condition{Op: "!=", Value: "a"}
	assert.True(t, ne.Match("", false))
}
