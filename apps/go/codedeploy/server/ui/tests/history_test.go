package tests

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/ui"
)

func TestDeploymentPageShowsItsHistory(t *testing.T) {
	srv, engine := newUIServerWithEngine(t)
	d := newGatedDeployment(t, engine)

	rec := get(t, srv.Handler(), "/apps/shop/groups/prod/deployments/"+d.DeploymentId)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "<h2>History</h2>")
	assert.Contains(t, body, `<ol class="oa-history">`)
	assert.Contains(t, body, "release 1.2.3", "the creation entry carries the description")
	assert.Contains(t, body, "arn:aws:iam::123456789012:role/ci", "and who created it")

	entries := ui.DeploymentHistory(d)
	require.NotEmpty(t, entries)
	assert.Equal(t, "Created", entries[len(entries)-1].Title, "oldest last")
}

func TestOverviewListsDeploymentsWaitingForApproval(t *testing.T) {
	_, engine := newUIServerWithEngine(t)
	d := newGatedDeployment(t, engine)

	ov, err := ui.Overview(engine)(context.Background())
	require.NoError(t, err)
	require.Len(t, ov.Attention, 1)
	assert.Equal(t, "shop / prod waits for approval", ov.Attention[0].Title)
	assert.Equal(t, "/apps/shop/groups/prod/deployments/"+d.DeploymentId, ov.Attention[0].Href)
	assert.Equal(t, 1, ov.Stats[1].Value, "waiting for approval")
	require.Len(t, ov.Recent, 1)
}
