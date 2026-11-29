package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

func codeOf(err error) string {
	if err == nil {
		return ""
	}
	return flags.AsError(err).Code
}

func TestApplications_CRUDAndPagination(t *testing.T) {
	e, _ := newEngine(t)
	ctx := t.Context()
	for _, name := range []string{"c", "a", "b"} {
		_, err := e.CreateApplication(ctx, name, "", nil)
		require.NoError(t, err)
	}
	page, err := e.ListApplications(2, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	assert.Equal(t, "a", page.Items[0].Name)
	assert.NotEmpty(t, page.NextToken)
	page2, err := e.ListApplications(2, page.NextToken)
	require.NoError(t, err)
	require.Len(t, page2.Items, 1)
	assert.Equal(t, "c", page2.Items[0].Name)
	assert.Empty(t, page2.NextToken)

	_, err = e.ListApplications(2, "garbage!")
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))

	name := "renamed"
	app, err := e.UpdateApplication(ctx, page.Items[0].Id, &name, nil)
	require.NoError(t, err)
	assert.Equal(t, "renamed", app.Name)

	require.NoError(t, e.DeleteApplication(ctx, app.Id))
	_, err = e.GetApplication(app.Id)
	assert.Equal(t, flags.CodeNotFound, codeOf(err))
}

func TestApplications_Validation(t *testing.T) {
	e, _ := newEngine(t)
	_, err := e.CreateApplication(t.Context(), "", "", nil)
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))
}

func TestDeleteApplication_RefusesWithChildren(t *testing.T) {
	f := newFixture(t)
	err := f.e.DeleteApplication(f.ctx, f.app.Id)
	assert.Equal(t, flags.CodeConflict, codeOf(err))
}

func TestEnvironments_NotFound(t *testing.T) {
	f := newFixture(t)
	_, err := f.e.GetEnvironment(f.app.Id, "missing")
	require.Error(t, err)
	assert.Equal(t, "Environment", flags.AsError(err).ResourceName)
	_, err = f.e.GetEnvironment("nope", "missing")
	assert.Equal(t, "Application", flags.AsError(err).ResourceName)
}

func TestProfiles_Validation(t *testing.T) {
	f := newFixture(t)
	_, err := f.e.CreateConfigurationProfile(f.ctx, f.app.Id, flags.CreateProfileInput{Name: "x", LocationUri: "s3://bucket/key"})
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))
	_, err = f.e.CreateConfigurationProfile(f.ctx, f.app.Id, flags.CreateProfileInput{
		Name: "x", LocationUri: "hosted", Validators: []flags.Validator{{Type: "LAMBDA", Content: "arn"}},
	})
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))
	p, err := f.e.CreateConfigurationProfile(f.ctx, f.app.Id, flags.CreateProfileInput{Name: "cfg", LocationUri: "hosted"})
	require.NoError(t, err)
	assert.Equal(t, schema.ProfileTypeFreeform, p.Type)

	page, err := f.e.ListConfigurationProfiles(f.app.Id, schema.ProfileTypeFeatureFlags, 0, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, f.profile.Id, page.Items[0].Id)
}

func TestTags(t *testing.T) {
	f := newFixture(t)
	arn := f.e.ApplicationArn(f.app.Id)
	require.NoError(t, f.e.TagResource(f.ctx, arn, map[string]string{"team": "web", "env": "x"}))
	require.NoError(t, f.e.UntagResource(f.ctx, arn, []string{"env"}))
	tags, err := f.e.ListTagsForResource(arn)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "web"}, tags)

	_, err = f.e.ListTagsForResource(f.e.ApplicationArn("missing"))
	assert.Equal(t, flags.CodeNotFound, codeOf(err))
	_, err = f.e.ListTagsForResource("arn:aws:s3:::bucket")
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))
}

func TestResolveTarget_ByName(t *testing.T) {
	f := newFixture(t)
	target, err := f.e.ResolveTarget("shop", "prod", "flags")
	require.NoError(t, err)
	assert.Equal(t, f.app.Id, target.Application.Id)
	assert.Equal(t, f.env.Id, target.Environment.Id)
	assert.Equal(t, f.profile.Id, target.Profile.Id)
}

func TestAudit_RecordsActorAndFilters(t *testing.T) {
	f := newFixture(t)
	events, err := f.e.ListAudit(flags.AuditFilter{ApplicationId: f.app.Id})
	require.NoError(t, err)
	require.Len(t, events, 3)
	assert.Equal(t, "CreateConfigurationProfile", events[0].Action, "newest first")
	assert.Equal(t, "AKIATEST", events[0].Actor)
}
