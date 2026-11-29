package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/flags/eval"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

func TestFlagOps_PutToggleDelete(t *testing.T) {
	f := newFixture(t)
	_, err := f.e.PutFlag(f.ctx, f.app.Id, f.profile.Id, "dark_mode", schema.FlagDefinition{Name: "Dark mode"}, nil)
	require.NoError(t, err)
	_, err = f.e.SetFlagEnabled(f.ctx, f.app.Id, f.profile.Id, "dark_mode", "prod", true)
	require.NoError(t, err)

	doc, err := f.e.GetFlagDocument(f.app.Id, f.profile.Id)
	require.NoError(t, err)
	assert.Equal(t, 2, doc.Version.VersionNumber)
	assert.Equal(t, false, doc.Document.Values["dark_mode"]["enabled"])
	assert.Equal(t, true, doc.Document.DefaultValue("dark_mode", schema.Environment{Name: "prod"})["enabled"])
	assert.Equal(t, false, doc.Document.DefaultValue("dark_mode", schema.Environment{Name: "dev"})["enabled"])

	_, err = f.e.SetFlagEnabled(f.ctx, f.app.Id, f.profile.Id, "missing", "", true)
	assert.Equal(t, flags.CodeNotFound, codeOf(err))

	_, err = f.e.DeleteFlag(f.ctx, f.app.Id, f.profile.Id, "dark_mode")
	require.NoError(t, err)
	doc, _ = f.e.GetFlagDocument(f.app.Id, f.profile.Id)
	assert.Empty(t, doc.Document.Flags)
}

func TestEvaluate_TargetingRulesAndUseLatest(t *testing.T) {
	f := newFixture(t)
	f.createVersion(t, checkoutDoc)
	_, err := f.e.Publish(f.ctx, f.app.Id, f.env.Id, f.profile.Id, 0, "", "")
	require.NoError(t, err)

	res, err := f.e.Evaluate(flags.EvaluationRequest{Application: "shop", Environment: "prod", Profile: "flags",
		Attributes: eval.Attributes{"id": "u1", "plan": "beta"}})
	require.NoError(t, err)
	assert.Equal(t, 1, res.ConfigurationVersion)
	checkout := res.Flags["checkout"]
	assert.True(t, checkout.Enabled)
	assert.Equal(t, "blue", checkout.Value["color"])
	assert.Equal(t, eval.SourceForce, checkout.Source)
	assert.Equal(t, "beta", checkout.RuleID)

	res, err = f.e.Evaluate(flags.EvaluationRequest{Application: "shop", Environment: "prod", Profile: "flags",
		Attributes: eval.Attributes{"id": "u1", "plan": "free"}, Flags: []string{"checkout"}})
	require.NoError(t, err)
	require.Len(t, res.Flags, 1)
	assert.False(t, res.Flags["checkout"].Enabled)
	assert.Equal(t, eval.SourceDefaultValue, res.Flags["checkout"].Source)

	_, err = f.e.SetFlagEnabled(f.ctx, f.app.Id, f.profile.Id, "checkout", "", true)
	require.NoError(t, err)
	res, err = f.e.Evaluate(flags.EvaluationRequest{Application: "shop", Environment: "prod", Profile: "flags",
		Attributes: eval.Attributes{"id": "u1"}, UseLatest: true})
	require.NoError(t, err)
	assert.Equal(t, 2, res.ConfigurationVersion)
	assert.True(t, res.Flags["checkout"].Enabled, "latest (undeployed) version")
}

func TestEvaluate_ExperimentAssignmentIsSticky(t *testing.T) {
	f := newFixture(t)
	f.createVersion(t, `{"version":"1","flags":{"cta":{"attributes":{"label":{"constraints":{"type":"string"}}},
	  "_openflags":{"rules":[{"id":"exp","type":"experiment","variations":[
	    {"key":"control","weight":0.5,"value":{"label":"Buy"}},
	    {"key":"treatment","weight":0.5,"value":{"label":"Buy now"}}]}]}}},
	  "values":{"cta":{"enabled":true,"label":"Buy"}}}`)
	_, err := f.e.Publish(f.ctx, f.app.Id, f.env.Id, f.profile.Id, 0, "", "")
	require.NoError(t, err)

	counts := map[string]int{}
	for i := range 200 {
		attrs := eval.Attributes{"id": i + 1}
		a, err := f.e.Evaluate(flags.EvaluationRequest{Application: f.app.Id, Environment: f.env.Id, Profile: f.profile.Id, Attributes: attrs})
		require.NoError(t, err)
		b, err := f.e.Evaluate(flags.EvaluationRequest{Application: f.app.Id, Environment: f.env.Id, Profile: f.profile.Id, Attributes: attrs})
		require.NoError(t, err)
		require.NotNil(t, a.Flags["cta"].Experiment)
		assert.Equal(t, a.Flags["cta"].Experiment.VariationKey, b.Flags["cta"].Experiment.VariationKey)
		counts[a.Flags["cta"].Experiment.VariationKey]++
	}
	assert.InDelta(t, 100, counts["control"], 25)
	assert.InDelta(t, 100, counts["treatment"], 25)
}

func TestSDKKeys_LifecycleAndPayload(t *testing.T) {
	f := newFixture(t)
	f.createVersion(t, checkoutDoc)
	_, err := f.e.Publish(f.ctx, f.app.Id, f.env.Id, f.profile.Id, 0, "", "")
	require.NoError(t, err)

	rec, plain, err := f.e.CreateSDKKey(f.ctx, f.app.Id, f.env.Id, f.profile.Id, "web")
	require.NoError(t, err)
	assert.NotContains(t, rec.Hash, plain)
	got, err := f.e.LookupSDKKey(plain)
	require.NoError(t, err)
	assert.Equal(t, rec.ID, got.ID)

	payload, err := f.e.BuildSDKPayload(f.app.Id, f.env.Id, f.profile.Id, true)
	require.NoError(t, err)
	assert.Equal(t, false, payload.Features["checkout"].DefaultValue)
	assert.Equal(t, true, payload.Features["banner"].DefaultValue)
	require.Len(t, payload.Features["checkout"].Rules, 1)
	assert.Equal(t, map[string]any{"enabled": true, "color": "blue"}, payload.Features["checkout"].Rules[0].Force)

	require.NoError(t, f.e.DeleteSDKKey(f.ctx, f.app.Id, rec.ID))
	_, err = f.e.LookupSDKKey(plain)
	assert.Equal(t, flags.CodeNotFound, codeOf(err))
	_, err = f.e.LookupSDKKey("not-a-key")
	assert.Equal(t, flags.CodeNotFound, codeOf(err))
}
