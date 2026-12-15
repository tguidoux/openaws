package tests

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
)

const token = "s3cr3t-admin-token"

func newServer(t *testing.T, tok string) (*httptest.Server, credentials.CredentialStore) {
	t.Helper()
	store := credentials.NewMemoryCredentialStore()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	h := admin.New(admin.Config{Token: tok}, admin.Info{Service: "sqs", Title: "OpenSQS", Region: "eu-west-1", AccountID: "111122223333", AuthEnabled: true}, store, log)
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	srv := httptest.NewServer(h.Wrap(api))
	t.Cleanup(srv.Close)
	return srv, store
}

func TestDisabledWithoutToken(t *testing.T) {
	srv, _ := newServer(t, "")
	resp, err := http.Get(srv.URL + admin.PathPrefix + "info")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestNonAdminPathsReachTheAPI(t *testing.T) {
	srv, _ := newServer(t, token)
	resp, err := http.Get(srv.URL + "/")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusTeapot, resp.StatusCode)
}

func TestRejectsMissingOrWrongToken(t *testing.T) {
	srv, _ := newServer(t, token)
	for _, tok := range []string{"", "wrong"} {
		_, err := admin.NewClient(srv.URL, tok).Info(context.Background())
		var se *admin.StatusError
		require.ErrorAs(t, err, &se)
		assert.Equal(t, http.StatusUnauthorized, se.Status)
		assert.True(t, errors.Is(err, admin.ErrStatus))
	}
}

func TestInfo(t *testing.T) {
	srv, _ := newServer(t, token)
	info, err := admin.NewClient(srv.URL, token).Info(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "sqs", info.Service)
	assert.Equal(t, "eu-west-1", info.Region)
	assert.True(t, info.AuthEnabled)
}

func TestCredentialLifecycle(t *testing.T) {
	srv, store := newServer(t, token)
	c := admin.NewClient(srv.URL, token)
	ctx := context.Background()

	created, err := c.CreateCredential(ctx, admin.CreateRequest{Label: "ci"})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(created.AccessKeyID, "AKIA"))
	assert.NotEmpty(t, created.SecretAccessKey)
	assert.Equal(t, "eu-west-1", created.Region, "defaults to the service region")
	assert.Equal(t, "111122223333", created.AccountID)

	// The credential is usable for SigV4: it is in the service store.
	stored, err := store.GetByAccessKeyID(created.AccessKeyID)
	require.NoError(t, err)
	assert.Equal(t, created.SecretAccessKey, stored.SecretAccessKey)

	list, err := c.ListCredentials(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Empty(t, list[0].SecretAccessKey, "secrets are never listed")

	require.NoError(t, c.DeleteCredential(ctx, created.ID))
	list, err = c.ListCredentials(ctx)
	require.NoError(t, err)
	assert.Empty(t, list)

	var se *admin.StatusError
	require.ErrorAs(t, c.DeleteCredential(ctx, created.ID), &se)
	assert.Equal(t, http.StatusNotFound, se.Status)
}

func TestImportSharedKey(t *testing.T) {
	srv, _ := newServer(t, token)
	c := admin.NewClient(srv.URL, token)
	ctx := context.Background()
	req := admin.CreateRequest{Label: "shared", AccessKeyID: "AKIASHAREDKEY0000001", SecretAccessKey: "shared-secret"}

	imported, err := c.CreateCredential(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "AKIASHAREDKEY0000001", imported.AccessKeyID)
	assert.Equal(t, "shared-secret", imported.SecretAccessKey)

	_, err = c.CreateCredential(ctx, req)
	var se *admin.StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusConflict, se.Status)

	_, err = c.CreateCredential(ctx, admin.CreateRequest{AccessKeyID: "AKIAONLYID"})
	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusBadRequest, se.Status)
}

func TestNoCredentialStore(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	srv := httptest.NewServer(admin.New(admin.Config{Token: token}, admin.Info{Service: "x"}, nil, log))
	defer srv.Close()
	_, err := admin.NewClient(srv.URL, token).ListCredentials(context.Background())
	var se *admin.StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusNotImplemented, se.Status)
}

func TestOverview(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	items := make([]admin.OverviewItem, 8)
	h := admin.New(admin.Config{Token: token}, admin.Info{Service: "cloudwatch"}, store, log).
		WithOverview(func(context.Context) (*admin.Overview, error) {
			return &admin.Overview{Stats: []admin.OverviewStat{{Label: "Alarms", Value: 8, Href: "/alarms"}}, Attention: items, Recent: items}, nil
		})
	srv := httptest.NewServer(h.Wrap(http.NotFoundHandler()))
	t.Cleanup(srv.Close)

	ov, err := admin.NewClient(srv.URL, token).Overview(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []admin.OverviewStat{{Label: "Alarms", Value: 8, Href: "/alarms"}}, ov.Stats)
	assert.Len(t, ov.Attention, admin.OverviewLimit, "trimmed to the limit")
	assert.Equal(t, 8, ov.AttentionTotal, "the total counts the trimmed items")
	assert.Len(t, ov.Recent, admin.OverviewLimit)

	_, err = admin.NewClient(srv.URL, "wrong").Overview(context.Background())
	var se *admin.StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusUnauthorized, se.Status)
}

func TestOverviewIsNotFoundWithoutAFunction(t *testing.T) {
	srv, _ := newServer(t, token)
	_, err := admin.NewClient(srv.URL, token).Overview(context.Background())
	var se *admin.StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusNotFound, se.Status)
}
