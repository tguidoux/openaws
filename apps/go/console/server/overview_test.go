package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
)

// overviewService is a service whose admin API publishes an overview.
func overviewService(t *testing.T, consoleURL, name string, ov *admin.Overview) {
	t.Helper()
	h := admin.New(admin.Config{Token: testToken}, admin.Info{Service: name}, credentials.NewMemoryCredentialStore(), testLog()).
		WithOverview(func(context.Context) (*admin.Overview, error) { return ov, nil })
	api := httptest.NewServer(h.Wrap(http.NotFoundHandler()))
	t.Cleanup(api.Close)
	r := console.NewRegistrar(console.Config{URL: consoleURL, Token: testToken}, console.Registration{
		Name: name, Title: "Open" + name, APIURL: api.URL, UIURL: "http://ui.invalid", AdminAPI: true,
	}, testLog())
	require.NoError(t, r.Heartbeat(context.Background()))
}

func TestHomeOverviewMergesServicesAndDegradesPerService(t *testing.T) {
	off := false
	h := newHarness(t, func(c *ServerConfig) { c.Console.Login = &off })
	_, err := h.app.onboard(context.Background(), onboardingRequest{})
	require.NoError(t, err)

	now := time.Now()
	overviewService(t, h.srv.URL, "cloudwatch", &admin.Overview{
		Stats:     []admin.OverviewStat{{Label: "Alarms", Value: 3, Href: "/alarms"}},
		Attention: []admin.OverviewItem{{Title: "cpu-high", Href: "/alarm?name=cpu-high", Tone: "danger"}},
		Recent:    []admin.OverviewItem{{Title: "cpu-high: Alarm updated from OK to ALARM", Time: now.Add(-time.Hour)}},
	})
	overviewService(t, h.srv.URL, "codedeploy", &admin.Overview{
		Attention:      []admin.OverviewItem{{Title: "web / prod waits for approval", Tone: "warning"}},
		AttentionTotal: 3,
		Recent:         []admin.OverviewItem{{Title: "web / prod: Succeeded", Time: now}},
	})
	// A service without an overview (older version) is listed as unavailable.
	newFakeService(t, "sqs").register(t, h.srv.URL)

	ov := h.app.overview(context.Background())
	require.Len(t, ov.Attention, 2)
	assert.Equal(t, "cpu-high", ov.Attention[0].OverviewItem.Title, "danger before warning")
	assert.Equal(t, "/services/cloudwatch/alarm?name=cpu-high", ov.Attention[0].Href, "links go through the console proxy")
	assert.Equal(t, 2, ov.Attention[1].More, "the items a service left out are counted")
	assert.Equal(t, 4, ov.AttentionTotal)
	require.Len(t, ov.Recent, 2)
	assert.Equal(t, "web / prod: Succeeded", ov.Recent[0].Title, "newest first across services")
	assert.Equal(t, "Opencodedeploy", ov.Recent[0].Source)
	assert.Equal(t, []unavailableService{{Title: "OpenSQS", Reason: "this version publishes no overview"}}, ov.Unavailable)

	resp, body := h.get(t, "/")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, "Needs attention")
	assert.Contains(t, body, `href="/services/cloudwatch/alarms">3</a>`)
	assert.Contains(t, body, "Not in this overview: OpenSQS (this version publishes no overview).")
	assert.Contains(t, body, "All services")
}
