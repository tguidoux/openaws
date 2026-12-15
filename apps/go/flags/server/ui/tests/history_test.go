package tests

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/flags/server/ui"
)

func TestDetailPagesShowTheAuditHistory(t *testing.T) {
	f := newFixture(t)
	for path, want := range map[string]string{
		"/apps/" + f.app:                            "Created application &#34;shop&#34;",
		"/apps/" + f.app + "/profiles/" + f.pr:      "Created version 1 of profile",
		"/apps/" + f.app + "/environments/" + f.env: "Created environment &#34;prod&#34;",
	} {
		rec := f.get(t, path)
		require.Equal(t, http.StatusOK, rec.Code, path)
		body := rec.Body.String()
		assert.Contains(t, body, "<h2>History</h2>", path)
		assert.Contains(t, body, want, path)
		assert.Contains(t, body, `href="/audit?application=`+f.app+`"`, path)
	}
	// The environment page shows the environment's events only.
	assert.NotContains(t, f.get(t, "/apps/"+f.app+"/environments/"+f.env).Body.String(), "Created application")
}

func TestOverviewHasTheLatestAuditEvents(t *testing.T) {
	f := newFixture(t)
	ov, err := ui.Overview(f.engine)(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, ov.Stats[0].Value)
	assert.Equal(t, 1, ov.Stats[1].Value)
	require.NotEmpty(t, ov.Recent)
	assert.Equal(t, "/apps/"+f.app, ov.Recent[0].Href)
	assert.Empty(t, ov.Attention)
}
