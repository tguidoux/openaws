package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/flags/eval"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

const doc = `{
  "version": "1",
  "flags": {
    "checkout": {
      "attributes": {"limit": {"constraints": {"type": "number", "minimum": 1, "maximum": 10}}},
      "_openflags": {
        "defaults": {"prod": {"enabled": false}},
        "rules": [
          {"id": "staff", "type": "force", "condition": {"email": {"$regex": "@corp\\.com$"}}, "value": {"enabled": true, "limit": 10}},
          {"id": "dev-only", "type": "force", "environments": ["dev"], "value": {"enabled": true}},
          {"id": "off", "type": "force", "disabled": true, "value": {"enabled": true}},
          {"id": "ramp", "type": "rollout", "coverage": 0.25, "value": {"enabled": true}}
        ]
      }
    }
  },
  "values": {"checkout": {"enabled": true, "limit": 3}}
}`

func TestParse_Valid(t *testing.T) {
	d, err := schema.Parse([]byte(doc))
	require.NoError(t, err)
	assert.Equal(t, []string{"checkout"}, d.SortedFlagKeys())
}

func TestParse_Problems(t *testing.T) {
	cases := map[string]string{
		"bad version":         `{"version":"2","flags":{}}`,
		"bad key":             `{"version":"1","flags":{"1bad":{}},"values":{}}`,
		"undefined value":     `{"version":"1","flags":{},"values":{"x":{"enabled":true}}}`,
		"missing enabled":     `{"version":"1","flags":{"a":{}},"values":{"a":{}}}`,
		"constraint":          `{"version":"1","flags":{"a":{"attributes":{"n":{"constraints":{"type":"number","maximum":2}}}}},"values":{"a":{"enabled":true,"n":5}}}`,
		"unknown attribute":   `{"version":"1","flags":{"a":{}},"values":{"a":{"enabled":true,"x":1}}}`,
		"rollout no coverage": `{"version":"1","flags":{"a":{"_openflags":{"rules":[{"type":"rollout","value":{"enabled":true}}]}}},"values":{}}`,
		"weights":             `{"version":"1","flags":{"a":{"_openflags":{"rules":[{"type":"experiment","variations":[{"weight":0.2},{"weight":0.2}]}]}}},"values":{}}`,
		"rule type":           `{"version":"1","flags":{"a":{"_openflags":{"rules":[{"type":"nope"}]}}},"values":{}}`,
		"not json":            `{`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := schema.Parse([]byte(content))
			var verr *schema.ValidationError
			require.ErrorAs(t, err, &verr)
			assert.NotEmpty(t, verr.Problems)
		})
	}
}

func TestStaticValues_PerEnvironmentDefaults(t *testing.T) {
	d, err := schema.Parse([]byte(doc))
	require.NoError(t, err)
	assert.Equal(t, schema.FlagValue{"enabled": false}, d.StaticValues(schema.Environment{Name: "prod"})["checkout"])
	assert.Equal(t, schema.FlagValue{"enabled": true, "limit": 3.0}, d.StaticValues(schema.Environment{Name: "dev"})["checkout"])
}

func TestCompile_RulesPerEnvironment(t *testing.T) {
	d, err := schema.Parse([]byte(doc))
	require.NoError(t, err)

	prod := d.Compile(schema.Environment{ID: "e1", Name: "prod"})["checkout"]
	ids := []string{}
	for _, r := range prod.Rules {
		ids = append(ids, r.ID)
	}
	assert.Equal(t, []string{"staff", "ramp"}, ids, "env-restricted and disabled rules are dropped")

	ctx := &eval.Context{Features: d.Compile(schema.Environment{Name: "prod"})}
	ctx.Attributes = eval.Attributes{"id": "x", "email": "a@corp.com"}
	res := ctx.EvalFeature("checkout")
	assert.Equal(t, schema.FlagValue{"enabled": true, "limit": 10.0}, res.Value)

	included := 0
	for i := range 1000 {
		ctx.Attributes = eval.Attributes{"id": string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676))}
		if ctx.EvalFeature("checkout").On && ctx.EvalFeature("checkout").Value.(schema.FlagValue)["enabled"] == true {
			included++
		}
	}
	assert.InDelta(t, 250, included, 60, "25%% rollout")
}

func TestCompileGrowthBook_TruthyValues(t *testing.T) {
	d, err := schema.Parse([]byte(`{"version":"1","flags":{"a":{},"b":{}},"values":{"a":{"enabled":true},"b":{"enabled":false}}}`))
	require.NoError(t, err)
	f := d.CompileGrowthBook(schema.Environment{})
	assert.Equal(t, true, f["a"].DefaultValue)
	assert.Equal(t, false, f["b"].DefaultValue)
}

func TestValidateJSONSchema(t *testing.T) {
	s := `{"type":"object","required":["name"],"additionalProperties":false,
	  "properties":{"name":{"type":"string","minLength":2},"tags":{"type":"array","items":{"enum":["a","b"]}}}}`
	assert.NoError(t, schema.ValidateJSONSchema(s, []byte(`{"name":"ok","tags":["a"]}`)))
	assert.Error(t, schema.ValidateJSONSchema(s, []byte(`{"name":"x"}`)))
	assert.Error(t, schema.ValidateJSONSchema(s, []byte(`{"name":"ok","extra":1}`)))
	assert.Error(t, schema.ValidateJSONSchema(s, []byte(`{"name":"ok","tags":["c"]}`)))
	assert.Error(t, schema.ValidateJSONSchema(`{`, []byte(`{}`)))
}

func TestDiffText(t *testing.T) {
	lines := schema.DiffText("a\nb\nc", "a\nc\nd")
	ops := ""
	for _, l := range lines {
		ops += l.Op
	}
	assert.Equal(t, " - +", ops)
}
