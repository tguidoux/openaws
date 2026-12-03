package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/flags"
)

func TestVersions_FeatureFlagValidation(t *testing.T) {
	f := newFixture(t)
	_, err := f.e.CreateHostedConfigurationVersion(f.ctx, f.app.Id, f.profile.Id, flags.CreateVersionInput{
		Content: []byte(`{"version":"1","flags":{"a":{}},"values":{"a":{"enabled":"yes"}}}`), ContentType: "application/json",
	})
	require.Error(t, err)
	assert.Equal(t, "InvalidConfiguration", flags.AsError(err).Reason)

	_, err = f.e.CreateHostedConfigurationVersion(f.ctx, f.app.Id, f.profile.Id, flags.CreateVersionInput{
		Content: []byte(checkoutDoc), ContentType: "text/plain",
	})
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))
}

func TestVersions_NumberingLockingAndLabels(t *testing.T) {
	f := newFixture(t)
	v1 := f.createVersion(t, checkoutDoc)
	assert.Equal(t, 1, v1.VersionNumber)
	assert.Equal(t, "AKIATEST", v1.CreatedBy)

	stale := 0
	_, err := f.e.CreateHostedConfigurationVersion(f.ctx, f.app.Id, f.profile.Id, flags.CreateVersionInput{
		Content: []byte(checkoutDoc), ContentType: "application/json", LatestVersionNumber: &stale,
	})
	assert.Equal(t, flags.CodeConflict, codeOf(err))

	v2, err := f.e.CreateHostedConfigurationVersion(f.ctx, f.app.Id, f.profile.Id, flags.CreateVersionInput{
		Content: []byte(checkoutDoc), ContentType: "application/json", VersionLabel: "v2.0",
	})
	require.NoError(t, err)
	assert.Equal(t, 2, v2.VersionNumber)

	page, err := f.e.ListHostedConfigurationVersions(f.app.Id, f.profile.Id, "v2*", 0, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Nil(t, page.Items[0].Content, "list omits content")

	_, err = f.e.CreateHostedConfigurationVersion(f.ctx, f.app.Id, f.profile.Id, flags.CreateVersionInput{
		Content: []byte(checkoutDoc), ContentType: "application/json", VersionLabel: "42",
	})
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))
}

func TestVersions_JSONSchemaValidator(t *testing.T) {
	f := newFixture(t)
	p, err := f.e.CreateConfigurationProfile(f.ctx, f.app.Id, flags.CreateProfileInput{
		Name: "cfg", LocationUri: "hosted",
		Validators: []flags.Validator{{Type: "JSON_SCHEMA", Content: `{"type":"object","required":["timeout"],"properties":{"timeout":{"type":"integer","minimum":1}}}`}},
	})
	require.NoError(t, err)
	_, err = f.e.CreateHostedConfigurationVersion(f.ctx, f.app.Id, p.Id, flags.CreateVersionInput{Content: []byte(`{"timeout":0}`), ContentType: "application/json"})
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))
	_, err = f.e.CreateHostedConfigurationVersion(f.ctx, f.app.Id, p.Id, flags.CreateVersionInput{Content: []byte(`{"timeout":5}`), ContentType: "application/json"})
	require.NoError(t, err)
	require.NoError(t, f.e.ValidateConfiguration(f.app.Id, p.Id, "1"))
}

func TestVersions_DeleteDeployed(t *testing.T) {
	f := newFixture(t)
	f.createVersion(t, checkoutDoc)
	_, err := f.e.Publish(f.ctx, f.app.Id, f.env.Id, f.profile.Id, 0, "", "")
	require.NoError(t, err)
	assert.Equal(t, flags.CodeConflict, codeOf(f.e.DeleteConfigurationProfile(f.ctx, f.app.Id, f.profile.Id)))

	// Like AppConfig, a deployed version can be deleted (Terraform deletes it
	// while the deployment still exists); environments keep serving it.
	require.NoError(t, f.e.DeleteHostedConfigurationVersion(f.ctx, f.app.Id, f.profile.Id, 1))
	_, err = f.e.GetHostedConfigurationVersion(f.app.Id, f.profile.Id, 1)
	assert.True(t, flags.IsNotFound(err))
	served, err := f.e.GetConfiguration(f.app.Id, f.env.Id, f.profile.Id, "client-1", "")
	require.NoError(t, err)
	assert.Equal(t, "1", served.ConfigurationVersion)
	assert.NotEmpty(t, served.Content)

	require.NoError(t, f.e.DeleteConfigurationProfile(f.ctx, f.app.Id, f.profile.Id))
}

func TestDiffVersions(t *testing.T) {
	f := newFixture(t)
	f.createVersion(t, checkoutDoc)
	_, err := f.e.SetFlagEnabled(f.ctx, f.app.Id, f.profile.Id, "checkout", "", true)
	require.NoError(t, err)
	diff, err := f.e.DiffVersions(f.app.Id, f.profile.Id, 1, 2)
	require.NoError(t, err)
	require.Len(t, diff.Flags, 1)
	assert.Equal(t, "checkout", diff.Flags[0].Key)
	assert.Equal(t, "modified", diff.Flags[0].Change)
}
