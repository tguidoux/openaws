package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/iam"
)

func TestInstanceProfileLifecycle(t *testing.T) {
	f := newFixture(t)
	_, err := f.engine.CreateRole(iam.CreateRoleInput{RoleName: "web", AssumeRolePolicyDocument: trustRoot})
	require.NoError(t, err)
	_, err = f.engine.CreateRole(iam.CreateRoleInput{RoleName: "other", AssumeRolePolicyDocument: trustRoot})
	require.NoError(t, err)

	p, err := f.engine.CreateInstanceProfile(iam.CreateInstanceProfileInput{InstanceProfileName: "web-profile", Path: "/app/",
		Tags: []iam.Tag{{Key: "env", Value: "dev"}}})
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:iam::123456789012:instance-profile/app/web-profile", p.Arn)
	assert.Regexp(t, `^AIPA[A-Z2-7]{17}$`, p.InstanceProfileID)
	assert.Empty(t, p.Roles)
	assert.Equal(t, "EntityAlreadyExists", code(t, func() error {
		_, err := f.engine.CreateInstanceProfile(iam.CreateInstanceProfileInput{InstanceProfileName: "WEB-PROFILE"})
		return err
	}()))
	assert.Equal(t, "ValidationError", code(t, func() error {
		_, err := f.engine.CreateInstanceProfile(iam.CreateInstanceProfileInput{InstanceProfileName: "bad name"})
		return err
	}()))

	assert.Equal(t, "NoSuchEntity", code(t, f.engine.AddRoleToInstanceProfile("missing", "web")))
	assert.Equal(t, "NoSuchEntity", code(t, f.engine.AddRoleToInstanceProfile("web-profile", "missing")))
	require.NoError(t, f.engine.AddRoleToInstanceProfile("web-profile", "web"))
	assert.Equal(t, "LimitExceeded", code(t, f.engine.AddRoleToInstanceProfile("web-profile", "other")))

	got, err := f.engine.GetInstanceProfile("web-profile")
	require.NoError(t, err)
	require.Len(t, got.Roles, 1)
	assert.Equal(t, "arn:aws:iam::123456789012:role/web", got.Roles[0].Arn)

	forRole, _, err := f.engine.ListInstanceProfilesForRole("web", iam.Page{})
	require.NoError(t, err)
	require.Len(t, forRole, 1)
	assert.Equal(t, "web-profile", forRole[0].InstanceProfileName)
	forRole, _, err = f.engine.ListInstanceProfilesForRole("other", iam.Page{})
	require.NoError(t, err)
	assert.Empty(t, forRole)
	assert.Equal(t, "NoSuchEntity", code(t, func() error { _, _, err := f.engine.ListInstanceProfilesForRole("missing", iam.Page{}); return err }()))

	listed, _, err := f.engine.ListInstanceProfiles("/app/", iam.Page{})
	require.NoError(t, err)
	assert.Len(t, listed, 1)
	listed, _, err = f.engine.ListInstanceProfiles("/other/", iam.Page{})
	require.NoError(t, err)
	assert.Empty(t, listed)

	summary, err := f.engine.AccountSummary()
	require.NoError(t, err)
	assert.Equal(t, 1, summary["InstanceProfiles"])

	assert.Equal(t, "DeleteConflict", code(t, f.engine.DeleteRole("web")))
	assert.Equal(t, "DeleteConflict", code(t, f.engine.DeleteInstanceProfile("web-profile")))

	require.NoError(t, f.engine.TagInstanceProfile("web-profile", []iam.Tag{{Key: "team", Value: "core"}}))
	require.NoError(t, f.engine.UntagInstanceProfile("web-profile", []string{"env"}))
	got, err = f.engine.GetInstanceProfile("web-profile")
	require.NoError(t, err)
	assert.Equal(t, []iam.Tag{{Key: "team", Value: "core"}}, got.Tags)

	assert.Equal(t, "NoSuchEntity", code(t, f.engine.RemoveRoleFromInstanceProfile("web-profile", "other")))
	require.NoError(t, f.engine.RemoveRoleFromInstanceProfile("web-profile", "web"))
	require.NoError(t, f.engine.DeleteRole("web"))
	require.NoError(t, f.engine.DeleteInstanceProfile("web-profile"))
	assert.Equal(t, "NoSuchEntity", code(t, func() error { _, err := f.engine.GetInstanceProfile("web-profile"); return err }()))
}
